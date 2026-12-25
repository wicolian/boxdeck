// The screen reads only its anonymous display endpoints. No owner data,
// external fonts, analytics, or cross-origin requests.
import { activity, drawLimits, timeText, locateRequest } from './mind-readout.js';
const $ = (id) => document.getElementById(id);
const reduced = matchMedia('(prefers-reduced-motion: reduce)');
const maxDots = Number(new URLSearchParams(location.search).get('dots')) || 12000;
const set = (el, text) => {
  if (el.textContent !== text) el.textContent = text;
};
const clock = (t) => new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
let canvas = document.querySelector('canvas');
let scene,
  state,
  challenge,
  catalog,
  revision,
  nextMap = 0,
  previousMachines = '',
  labels = [];
let mode = 'brain',
  manualUntil = 0,
  lastGood = 0,
  timer,
  pending,
  stopped = false;
function view(name) {
  for (const id of ['connection', 'pair', 'display']) $(id).hidden = id !== name;
  canvas.hidden = name !== 'display';
}
function reset() {
  scene?.dispose();
  scene = null;
  catalog = state = null;
  previousMachines = revision = '';
  lastGood = nextMap = manualUntil = 0;
  $('devices').replaceChildren();
  $('limits').replaceChildren();
  $('work').replaceChildren();
  set($('notice'), '');
  $('line').hidden = $('tag').hidden = true;
  labels = [];
}
async function read(path, body) {
  const headers = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (path === 'map' && revision) headers['If-None-Match'] = revision;
  const response = await fetch('/tv/' + path, {
    method: body ? 'POST' : 'GET',
    cache: 'no-store',
    headers,
    signal: AbortSignal.any([pending.signal, AbortSignal.timeout(10000)]),
    body: body ? JSON.stringify(body) : undefined,
  });
  if (response.status === 304) return null;
  if (!response.ok) throw Object.assign(new Error('Display unavailable'), { status: response.status });
  const data = await response.json();
  if (path === 'map') revision = response.headers.get('ETag');
  return data;
}
function node(tag, text, low = false) {
  const el = document.createElement(tag);
  el.textContent = text;
  if (low) el.className = 'low';
  return el;
}
function layout(project) {
  if (mode !== 'galaxy') {
    const id = state?.live.needsYou[0]?.threadId;
    locateRequest(
      $('tag'),
      $('line'),
      id ? project(id) : null,
      canvas.clientWidth,
      canvas.clientHeight,
    );
    return;
  }
  const w = canvas.clientWidth,
    h = canvas.clientHeight;
  for (const [index, entry] of labels.entries()) {
    const p = project('machine:' + entry.machine.name);
    if (!p || p.r < 1) continue;
    let x = p.x - entry.el.offsetWidth / 2,
      y = p.y - p.r * 0.85 - entry.el.offsetHeight / 2;
    if (entry.machine.online === false) y = p.y + 42;
    else if (labels.length <= 3) {
      x += p.r * (index === 0 ? -0.61 : 0.58);
      if (labels.length === 1) y = p.y - p.r * 0.69;
    }
    x = Math.max(w * 0.06, Math.min(w * 0.94 - entry.el.offsetWidth, x));
    y = Math.max(h * 0.06, Math.min(h * 0.94 - entry.el.offsetHeight, y));
    entry.el.style.transform = `translate(${Math.round(x)}px,${Math.round(y)}px)`;
  }
}
function show(shape) {
  mode = shape;
  $('display').dataset.shape = shape;
  $('devices').hidden = shape !== 'galaxy';
  scene?.setShape(shape);
}
function drawMachines(rows) {
  const stamp = JSON.stringify(rows);
  if (previousMachines === stamp) return;
  previousMachines = stamp;
  $('devices').replaceChildren();
  labels = rows.map((machine) => {
    const el = node('div', '');
    el.className = 'device';
    el.append(node('strong', machine.name));
    if (machine.online !== true)
      el.append(node('span', machine.online === false ? 'Offline' : 'Not measured'));
    else
      for (const [label, value] of [
        ['CPU', machine.cpu],
        ['Memory', machine.memory],
        ['Disk', machine.disk],
      ]) {
        el.append(
          node(
            'span',
            label + ' ' + (value == null ? 'not measured' : Math.round(value) + '%'),
            value >= 90,
          ),
        );
      }
    $('devices').append(el);
    return { machine, el };
  });
  scene?.setMachines(
    rows.map((m) => ({
      name: m.name,
      ok: m.online === true,
      health: { cpu: m.cpu, memoryPct: m.memory, diskPct: m.disk },
      processCount: m.processCount,
    })),
  );
}
function refreshText() {
  const { live, limits, machines } = state;
  const waiting = live.needsYou[0];
  const status = activity(live);
  set($('clock'), timeText());
  $('work').replaceChildren(status.working);
  if (status.needs) {
    const alert = node('span', status.needs);
    alert.className = 'ask';
    $('work').append(' ', alert);
  }
  drawLimits($('limits'), limits);
  set(
    $('notice'),
    live.stale ? (live.t ? 'Not live, last seen ' + clock(live.t) : 'Waiting for live data') : '',
  );
  drawMachines(machines);
  const trouble = machines.some(
    (m) => m.online === false || m.disk >= 90 || m.memory >= 90 || m.cpu >= 97,
  );
  if (Date.now() >= manualUntil) show(!waiting && trouble ? 'galaxy' : 'brain');
  else show(mode);
}
async function mount() {
  try {
    const { create } = await import('/tv/mind-scene.js');
    if (stopped || document.hidden || !catalog) return;
    const fresh = document.createElement('canvas');
    fresh.setAttribute('aria-hidden', 'true');
    canvas.replaceWith(fresh);
    canvas = fresh;
    scene = create(canvas, {
      quality: 'low',
      reducedMotion: reduced.matches,
      maxDots,
    });
    scene.onFrame(layout);
    canvas.addEventListener(
      'webglcontextlost',
      () => {
        scene?.dispose();
        scene = null;
        document.body.classList.add('text-only');
        $('devices').hidden = false;
      },
      { once: true },
    );
    document.body.classList.remove('text-only');
    scene.setData(catalog);
    await scene.ready;
  } catch {
    scene?.dispose();
    scene = null;
    document.body.classList.add('text-only');
  }
}
async function pair() {
  if (!challenge || challenge.expiresAt <= Date.now()) {
    challenge = await read('start', {});
    set($('code'), challenge.code);
    set($('expiry'), 'Use this code before ' + clock(challenge.expiresAt));
    view('pair');
    return;
  }
  const result = await read('poll', { ticket: challenge.ticket });
  if (result.state !== 'pending') challenge = null;
  if (result.state === 'paired') {
    set($('connection'), 'Opening display…');
    view('connection');
  } else if (challenge) view('pair');
}
async function refresh() {
  if (challenge) {
    await pair();
    return;
  }
  let next;
  try {
    next = await read('state');
  } catch (error) {
    if (error.status !== 401) throw error;
    reset();
    await pair();
    return;
  }
  if (next.live.needsYou[0]?.threadId !== state?.live.needsYou[0]?.threadId) manualUntil = 0;
  state = next;
  if (!catalog || Date.now() >= nextMap) {
    const fresh = await read('map');
    if (fresh) {
      catalog = fresh;
      scene?.setData(catalog);
    }
    nextMap = Date.now() + (catalog?.threads.length ? 60000 : 10000);
  }
  if (!catalog) return;
  view('display');
  if (!scene && !document.body.classList.contains('text-only')) await mount();
  if (stopped || document.hidden || !state) return;
  scene?.setLive(state.live);
  refreshText();
  lastGood = Date.now();
}
async function tick() {
  clearTimeout(timer);
  if (pending || stopped || document.hidden) return;
  pending = new AbortController();
  let delay = 2000;
  try {
    await refresh();
    if (challenge) delay = 3000;
  } catch (error) {
    if (pending.signal.aborted) return;
    delay = error.status === 429 ? 60000 : 5000;
    if (lastGood) set($('notice'), 'Not live, last seen ' + clock(lastGood));
    else {
      view('connection');
      set($('connection'), 'Not live. Reconnecting…');
    }
  } finally {
    if (pending.signal.aborted) delay = 0;
    pending = null;
    if (!stopped && !document.hidden) timer = setTimeout(tick, delay);
  }
}
document.addEventListener('keydown', (e) => {
  if (!state || e.repeat || !['ArrowLeft', 'ArrowRight', 'Enter', 'Select', ' '].includes(e.key))
    return;
  e.preventDefault();
  manualUntil = Date.now() + 60000;
  show(mode === 'brain' ? 'galaxy' : 'brain');
});
reduced.addEventListener('change', () => {
  reset();
  tick();
});
document.addEventListener('visibilitychange', () => {
  scene?.setPaused(document.hidden);
  document.body.classList.toggle('paused', document.hidden);
  if (document.hidden) {
    clearTimeout(timer);
    pending?.abort();
    return;
  }
  nextMap = 0;
  tick();
});
window.addEventListener('online', tick);
window.addEventListener('pagehide', () => {
  stopped = true;
  clearTimeout(timer);
  pending?.abort();
  reset();
});
window.addEventListener('pageshow', () => {
  if (stopped) {
    stopped = false;
    tick();
  }
});
tick();
