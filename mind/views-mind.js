// The shell supplies nav, $, esc, ago, getJSON, syncRows and patchNode.
import { activity, available, timeText, drawLimits, locateRequest } from './mind-readout.js';
import { installLiveAgents } from './live-agents.js';
import { projectHue } from './mind-shapes.js';
import { machineLabels } from './machine-labels.js';
import { normalizeMachines, machineId } from './mind-machine-data.js';
import { installSearch } from './mind-search.js';

const root = $('mind-view');
const motion = matchMedia('(prefers-reduced-motion: reduce)');
const shapes = [
  [
    'brain',
    'Brain',
    'What do they know?',
    'Projects occupy different lobes.',
    'M12 5C9 0 4 4 4 8C0 10 2 17 6 17C6 22 12 22 12 18V5ZM12 5C15 0 20 4 20 8C24 10 22 17 18 17C18 22 12 22 12 18M4 8Q9 8 8 12M20 8Q15 8 16 12M6 17L8 15M18 17L16 15',
  ],
  [
    'galaxy',
    'Machines',
    'What is running?',
    'Select a machine or process for details.',
    'M21 7C15 0 3 7 6 14C9 21 20 11 13 10Q9 10 11 14M3 17C9 24 21 17 18 10',
  ],
];
const glyph = (path) =>
  `<svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="${path}"/></svg>`;
const arrow = glyph('M5 12H19M13 6L19 12L13 18');
const closeButton = `<button class="bd-button" data-dismiss aria-label="Close thread">${glyph('M5 5L19 19M19 5L5 19')}</button>`;
const format = (n) => n.toLocaleString();
const when = (ms) =>
  ms
    ? new Date(ms).toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
      })
    : 'unknown';
const pct = (n) => Math.round(n) + '%';
const percent = (n) => Math.max(0, Math.min(100, n));
const project = (id) => snapshot?.projects.find((p) => p.id === id)?.name || 'Other work';
const account = (id) => limits?.accounts.find((a) => a.id === id)?.label || id || 'Unknown account';
const threadName = (a) => a.title || project(a.projectId);
const threadAttr = (a) => `data-thread="${esc(a.threadId || a.id)}"`;
const count = (n, noun) => `${format(n)} ${noun}${n === 1 ? '' : 's'}`;
const stateLine = (type, copy) => `<div class="bd-${type}">${copy}</div>`;
const loading = (copy) => stateLine('loading', copy);
const error = (copy) =>
  stateLine('error', copy + ' <button class="bd-button" data-retry>Try again</button>');
function replace(id, html) {
  const el = $(id);
  if (el.innerHTML === html) return;
  const template = document.createElement('template');
  template.innerHTML = html;
  const next = el.cloneNode(false);
  next.append(template.content);
  patchNode(el, next);
}

let scene,
  snapshot,
  live,
  limits,
  machines,
  active = false,
  shape = 'brain',
  failure = false,
  staleAt;
let sceneVersion = 0,
  detailVersion = 0,
  refreshVersion = 0,
  selected,
  loop;
const failed = new Set();
const fetching = new Set();
root.innerHTML = `
  <div class="agent-readout">
    <time class="agent-clock" id="mind-clock"></time>
    <span class="agent-line" id="request-line" hidden></span>
    <button class="agent-tag" id="request-tag" hidden>Needs you</button>
    <div class="agent-say" id="agent-say" role="status"></div>
    <div class="agent-limits" id="agent-limits"></div>
  </div>
  <div id="mind-health" role="status"></div>
  <div id="mind-caps"></div><div id="mind-hosts"></div>
  <div id="mind-status" role="status"></div>
  <div class="mind-map">
    <div class="mind-stage">
      <canvas aria-label="Thread map. Drag to rotate. Search or use the list to open a thread."></canvas>
      <div class="mind-still" hidden><div class="still-frame"></div></div>
      <div id="mind-labels" class="orbit-labels"></div>
    </div>
    <div id="mind-alternative" hidden></div>
    <div class="mind-controls" hidden>
      <div class="mind-modes" role="group" aria-label="Explore work">
        ${shapes.map(([id, label, question, , path]) => `<button class="bd-button" data-shape="${id}" title="${question}" aria-label="${label}. ${question}">${glyph(path)}${label}</button>`).join('')}
      </div>
      <div id="mind-question" aria-live="polite"></div>
      <div id="mind-scale"></div>
    </div>
  </div>
  <button class="mind-all bd-button" data-browse>Threads ${arrow}</button>
  <dialog class="bd-sheet mind-inspect"><header><button class="bd-button" aria-label="Close">×</button></header>
  <div class="mind-work">
    <nav class="work-links" aria-label="Work"><a href="#/agents">Agents</a><a href="#/usage">Usage</a></nav>
    <div id="mind-needs"></div>
    <h2>Working now <span id="mind-count"></span></h2>
    <div id="mind-agents"></div>
    <button class="bd-button mind-browse" data-browse>All threads ${arrow}</button>
  </div>
  <div class="mind-limits"><h2><a href="#/usage">Limits ${arrow}</a></h2><div id="mind-accounts"></div></div>
  <div class="mind-machines"><a href="#/boxes">Machines ${arrow}</a><div id="mind-boxes"></div></div></dialog>`;
root.dataset.shape = shape;
const stage = root.querySelector('.mind-stage');
const controls = root.querySelector('.mind-controls');
const alternative = $('mind-alternative');
const sheet = document.createElement('dialog');
sheet.className = 'bd-sheet mind-thread';
sheet.setAttribute('aria-label', 'Thread details');
document.body.append(sheet);

function work() {
  if (!live) {
    replace(
      'mind-status',
      failed.has('live') ? error('Cannot reach the agents.') : loading('Checking agents…'),
    );
    replace(
      'mind-agents',
      failed.has('live') ? error('Cannot reach the agents.') : loading('Checking agents…'),
    );
    return;
  }
  const status = activity(live);
  if (failure && shape === 'brain') drawStill();
  const tag = $('request-tag');
  tag.dataset.thread = status.request || '';
  if (!status.request) tag.hidden = $('request-line').hidden = true;
  replace(
    'agent-say',
    `<button data-inspect="work">${status.working}</button>` +
      (status.request
        ? ` <button class="ask" ${status.count === 1 ? 'data-thread="' + esc(status.request) + '"' : 'data-inspect="work"'}>${status.needs}</button>`
        : ''),
  );
  const agents = live.agents || [],
    needs = live.needsYou || [];
  const waiting = new Set(needs.map((n) => n.threadId));
  const jobs = agents.filter((a) => !waiting.has(a.threadId));
  const last = live.finished?.[0];
  const request = needs[0];
  const jobsText = jobs.length
    ? jobs.length + ' working'
    : last
      ? 'Last finished ' + ago(last.at) + ' ago'
      : 'No agents running';
  const pending = request
    ? `<button class="request" ${threadAttr(request)}><span>${esc(project(request.projectId))} is waiting for you</span><strong>Answer ${arrow}</strong></button>`
    : '';
  replace(
    'mind-status',
    pending +
      `<button data-inspect="work">${jobsText}${needs.length > 1 ? ' / ' + needs.length + ' waiting' : ''}</button>`,
  );
  if (live.stale || failed.has('live')) staleAt ??= live.t;
  else staleAt = null;
  const notices = [];
  if (live.stale && !live.t && snapshot?.source === 't3')
    notices.push('Live status is unavailable. Retrying…');
  if (staleAt) notices.push(`Live updates paused since ${when(staleAt)}. Retrying…`);
  if (failed.has('mind') && snapshot)
    notices.push(`Showing threads from ${when(snapshot.t)}. Retrying…`);
  replace('mind-health', notices.map((msg) => stateLine('error', msg)).join(''));
  replace(
    'mind-needs',
    needs.length
      ? `<h2>Needs you <span>${needs.length}</span></h2>` +
          needs
            .map(
              (a) =>
                `<button class="bd-row" ${threadAttr(a)}><span><strong>${esc(threadName(a))}</strong><small>${esc(a.reason || 'Waiting for you')}${a.since ? ' / ' + ago(a.since) + ' ago' : ''}</small></span>${arrow}</button>`,
            )
            .join('')
      : '',
  );
  text('mind-count', jobs.length || '');
  if (!jobs.length) {
    replace(
      'mind-agents',
      stateLine('empty', needs.length ? 'No other agents running.' : 'No agents running.') +
        (last
          ? `<button class="bd-row" ${threadAttr(last)}><span><strong>${esc(threadName(last))}</strong><small>Last finished ${ago(last.at)} ago</small></span></button>`
          : ''),
    );
    return;
  }
  const ordered = [],
    seen = new Set();
  function visit(a, depth) {
    if (seen.has(a.threadId)) return;
    seen.add(a.threadId);
    ordered.push({ ...a, depth });
    for (const child of jobs) if (child.parentId === a.threadId) visit(child, depth + 1);
  }
  for (const a of jobs) if (!jobs.some((b) => b.threadId === a.parentId)) visit(a, 0);
  for (const a of jobs) visit(a, 0);
  if (!$('mind-agents').firstElementChild?.dataset.key) $('mind-agents').replaceChildren();
  syncRows(
    'mind-agents',
    ordered,
    (a) => a.threadId,
    (a) => `
    <button class="bd-row mind-job" ${threadAttr(a)} data-child="${a.depth > 0}" style="--indent:${Math.min(3, a.depth) * 16}px" title="${esc(threadName(a))}">
      <i class="job-dot"></i>
      <span><strong>${esc(threadName(a))}</strong><small>${esc(a.activity?.label || 'Working')}<span class="job-model">${esc(a.model || account(a.account))}</span></small>
      <small class="job-project" style="--hue:${projectHue(a.projectId) * 100}%">${esc(project(a.projectId))}</small></span>
      <time>${ago(a.startedAt)}</time>
    </button>`,
  );
}

function weekly() {
  const list = [];
  for (const a of limits?.accounts || [])
    for (const w of a.windows || []) {
      if (w.id === 'weekly' || (!w.id && w.durationMs === 604800000)) list.push({ ...w, account: a });
    }
  return list.sort((a, b) => b.usedPct - a.usedPct);
}
function meter(w) {
  const left = percent(100 - w.usedPct);
  const pace =
    w.durationMs && w.resetsAt ? percent(((w.resetsAt - Date.now()) / w.durationMs) * 100) : null;
  const status =
    pace == null
      ? ''
      : Math.abs(left - pace) < 1
        ? 'On pace'
        : left < pace
          ? 'Above pace'
          : 'Below pace';
  return `<div class="mind-window">
    <div><span>${esc(w.label)}</span><strong>${pct(left)} left</strong></div>
    <span class="bd-meter" role="meter" aria-label="${esc(w.label)} remaining" aria-valuenow="${left}" aria-valuemin="0" aria-valuemax="100" ${pace == null ? '' : `data-pace title="Even pace: ${pct(pace)} left"`}
      style="--level:${left}%;--pace:${pace}%;color:var(${left < 10 ? '--rust' : left < pace ? '--lamp' : '--ink-2'})"></span>
    <small>${w.resetsAt ? 'Resets ' + when(w.resetsAt) : 'Reset unknown'}</small>
    ${status ? `<small class="pace-note" title="Even pace leaves ${pct(pace)} until reset">${status}</small>` : ''}
  </div>`;
}
function accounts() {
  const values = available(limits?.accounts);
  drawLimits(
    $('agent-limits'),
    failed.has('limits') ? values.map((v) => ({ provider: v.provider })) : values,
    true,
  );
  let html = failed.has('limits') ? error('Limits unavailable.') : '';
  if (!limits && !html) html = loading('Reading limits…');
  if (limits && !limits.accounts.length)
    html += stateLine('empty', 'Sign in to an agent on this box to see its limits.');
  for (const a of limits?.accounts || []) {
    const note = failed.has('limits')
      ? 'Showing saved limits.'
      : {
          signedOut: 'Signed out. Sign in on the box.',
          stale: 'Updates paused.',
          error: 'Could not read limits.',
        }[a.state];
    html += `<a class="mind-account" href="#/usage">
      <div class="account-name">${esc(a.label)}<small>${esc(a.plan)}</small></div>
      ${note ? `<div class="account-note">${note} ${a.checkedAt ? 'Last checked ' + ago(a.checkedAt) + ' ago.' : ''}</div>` : ''}
      ${(a.windows || []).map(meter).join('') || (!note ? 'No limits reported.' : '')}</a>`;
  }
  replace('mind-accounts', html);
  const caps = (limits?.accounts || []).map((a) => {
    const w = a.windows?.find((w) => w.id === 'weekly') || a.windows?.[0];
    let status = w ? pct(percent(100 - w.usedPct)) + ' left' : 'No reading';
    if (a.state !== 'ok' || failed.has('limits'))
      status = a.state === 'signedOut' ? 'Signed out' : 'Last known';
    const low =
      w &&
      w.durationMs &&
      (w.usedPct >= 90 || 100 - w.usedPct < ((w.resetsAt - Date.now()) * 100) / w.durationMs);
    const title = w ? esc(w.label + ' resets ' + when(w.resetsAt)) : esc(a.label);
    return `<button title="${title}" data-inspect="limits" class="${low || a.state !== 'ok' ? 'low' : ''}">${esc(a.label)} <b>${status}</b></button>`;
  });
  replace(
    'mind-caps',
    caps.slice(0, 3).join('') +
      (caps.length > 3
        ? `<button data-inspect="limits">${caps.length - 3} more</button>`
        : !caps.length
          ? '<button data-inspect="limits">Limits</button>'
          : ''),
  );
}
function fleet() {
  const hosts = (machines || []).map((box) => {
    const h = box.health || {};
    const values = [
      ['CPU', h.cpu],
      ['Memory', h.memTotal > 0 && Number.isFinite(h.memUsed) ? (100 * h.memUsed) / h.memTotal : null],
      ['Disk', h.diskPct],
    ]
      .filter(([, v]) => Number.isFinite(v))
      .sort((a, b) => b[1] - a[1]);
    const [type, value] = values[0] || [];
    const copy = failed.has('boxes')
      ? 'Stale'
      : !box.ok
        ? 'Offline'
        : type
          ? type + ' ' + pct(value)
          : 'Not measured';
    return `<button class="${!box.ok ? 'offline' : value >= 90 ? 'low' : ''}" data-machine="${esc(box.id || box.name)}">${esc(box.name)} <b>${copy}</b></button>`;
  });
  replace(
    'mind-hosts',
    hosts.slice(0, 3).join('') +
      (hosts.length > 3
        ? `<button data-inspect="machines">${hosts.length - 3} more</button>`
        : !hosts.length
          ? '<button data-inspect="machines">Machines</button>'
          : ''),
  );

  const html = machines
    ?.map((box) => {
      const h = box.health || {};
      const memory =
        h.memTotal > 0 && Number.isFinite(h.memUsed) ? pct((h.memUsed / h.memTotal) * 100) : 'n/a';
      const details = box.ok
        ? `<span>CPU <b>${h.cpu == null ? 'n/a' : pct(h.cpu)}</b></span><span>Memory <b>${memory}</b></span><span>Disk <b>${h.diskPct == null ? 'n/a' : pct(h.diskPct)}</b></span>`
        : '';
      const cleanup = box.local && box.ok
        ? '<button class="bd-button" data-free-space aria-haspopup="dialog">Free up space</button>' : '';
      return `<a href="#/boxes" class="bd-row"><strong class="bd-status ${box.ok ? '' : 'off'}">${esc(box.name)}</strong><span>${box.ok ? 'Online' : 'Offline'}</span>${details}</a>${cleanup}`;
    })
    .join('');
  replace(
    'mind-boxes',
    failed.has('boxes')
      ? error('Machines unavailable.')
      : !machines
        ? loading('Checking machines…')
        : html || stateLine('empty', 'No machines connected.'),
  );
}

function describe() {
  const info = scene?.stats();
  if (!snapshot || !info) return;
  const [, , question, hint] = shapes.find((s) => s[0] === shape) ??
    [shape, '', shape === 'helix' ? 'Work over time' : 'Weekly limits', ''];
  const week = weekly()[0];
  const caption = week
    ? `${esc(week.account.label)} has used ${pct(week.usedPct)} this week, the highest share. Resets ${when(week.resetsAt)}.`
    : '';
  replace('mind-question', `<strong>${question}</strong> ${hint || caption}`);
  const { runs, steps, threads } = snapshot.counts;
  const summary = [count(threads, 'thread'), count(runs, 'run'), count(steps, 'step')];
  const scales = [],
    hidden = [];
  for (const [n, dots, unit] of [
    [runs, info.runs, 'run'],
    [steps, info.steps, 'step'],
  ]) {
    if (dots >= n) continue;
    if (dots) scales.push(count(Math.ceil(n / dots), unit));
    else hidden.push(unit + 's');
  }
  const scale = [
    scales.length && '1 dot is up to ' + scales.join(' or '),
    hidden.length && hidden.join(' and ') + ' hidden',
  ]
    .filter(Boolean)
    .join(' · ');
  replace(
    'mind-scale',
    summary.map((s, i) => `<span class="size-${i}">${s}</span>`).join('') + `<small>${scale}</small>`,
  );
  for (const button of controls.querySelectorAll('button')) {
    button.setAttribute('aria-pressed', button.dataset.shape === shape);
    button.disabled = button.dataset.shape === 'blackHole' && !week;
    button.title = button.disabled
      ? 'No weekly limits available'
      : shapes.find((s) => s[0] === button.dataset.shape)[2];
  }
}

const inspect = root.querySelector('.mind-inspect');
function panel(key) {
  for (const name of ['work', 'machines', 'limits'])
    root.querySelector('.mind-' + name).hidden = key !== name;
  inspect.showModal();
}
inspect.querySelector('header button').onclick = () => inspect.close();
inspect.addEventListener('click', (e) => {
  if (e.target === inspect || e.target.closest('a')) inspect.close();
});
let selection = null;
const labels = machineLabels($('mind-labels'), {
  onSelect: pick,
  onThread: (id) => {
    switchShape('brain');
    showThread(id);
  },
  async onStop(row, process) {
    if (!row.local || !snapshot || snapshot.source === 'demo' || !process.startTicks)
      throw new Error('Stop unavailable in this session.');
    const response = await fetch('/api/proc/kill', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ pid: process.pid, startTicks: process.startTicks, signal: 'SIGTERM' }),
    });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || 'Process changed. Refresh before trying again.');
    due.boxes = 0;
  },
});
function pick(id) {
  if (shape !== 'galaxy') {
    if (id) showThread(id);
    return;
  }
  if (id?.startsWith('agent:')) {
    switchShape('brain');
    showThread(id.slice(6));
    return;
  }
  selection = id;
  scene?.focus(id);
  labels.update(machines || [], id);
}
function switchShape(next) {
  // Search and agent selection stay in the current history entry.
  const path = next === 'galaxy' ? '#/machines' : '#/mind';
  if (location.hash !== path) history.replaceState(null, '', path);
  selection = null;
  shape = next;
  root.dataset.shape = shape;
  scene?.focus(null);
  scene?.setShape(shape);
  alternativeView();
  if (!scene && !failure) startScene();
  labels.update(shape === 'galaxy' ? machines || [] : [], null);
  describe();
}
document.addEventListener('keydown', (e) => {
  if (active && e.key === 'Escape' && selection && !document.querySelector('dialog[open]')) pick(null);
});
async function loadFleet() {
  let summary;
  try {
    summary = await getJSON(endpoints.boxes);
  } catch (err) {
    if (err.status !== 404) throw err;
  }
  if (!Array.isArray(summary?.machines)) {
    const rows = await getJSON('/api/boxes');
    if (!Array.isArray(rows)) return [];
    if (shape === 'galaxy' && snapshot?.source !== 'demo') {
      const local = rows.find((r) => r.local);
      if (local) {
        local.processes = await getJSON('/api/ui/procs?n=1000&sort=cpu').catch(() => null);
        local.listeners = state?.ports?.filter((p) => !p.ephemeral);
        local.containers = state?.docker;
      }
    }
    return rows;
  }
  if (shape !== 'galaxy') return normalizeMachines(summary.machines);
  const rows = await Promise.all(
    summary.machines.map(async (m) => {
      if (!m.measured || !m.online || m.summaryOnly) return m;
      const detail = await getJSON('/api/mind/machines/' + encodeURIComponent(m.id)).catch(() => null);
      if (detail?.machine?.id !== m.id) return m;
      return {
        ...detail.machine,
        processes: detail.processes,
        ports: detail.ports,
        containers: detail.containers,
        failedServices: detail.failedServices,
      };
    }),
  );
  return normalizeMachines(rows);
}
function alternativeView() {
  const none = snapshot?.source === 'none';
  const empty = none || !snapshot?.threads?.length;
  const still = failure && shape === 'brain' && !empty;
  const unavailable = (empty && shape !== 'galaxy') || (failure && !still);
  root.classList.toggle('still', still);
  stage.querySelector('.mind-still').hidden = !still;
  if (still) drawStill();
  root.classList.toggle('text-fallback', unavailable);
  stage.hidden = unavailable;
  controls.hidden = !snapshot && !machines;
  alternative.hidden = !unavailable;
  if (!unavailable) {
    alternative.replaceChildren();
    return;
  }
  if (!snapshot)
    alternative.innerHTML = failed.has('mind')
      ? error('Cannot load threads.')
      : loading('Loading threads…');
  else if (failure && shape === 'galaxy')
    alternative.innerHTML = '<h2>Machines</h2>' + $('mind-boxes').innerHTML;
  else if (empty)
    alternative.innerHTML = stateLine(
      'empty',
      none
        ? 'T3 Code is unavailable on this box. Install it or check the data location.'
        : 'Start a thread in T3 Code to see it here.',
    );
  else
    alternative.innerHTML =
      `<h2>Recent threads</h2><p>WebGL is unavailable. Browse the list or search all threads.</p>` +
      [...snapshot.threads]
        .sort((a, b) => b.updatedAt - a.updatedAt)
        .slice(0, 8)
        .map((a) => `<button class="bd-row" ${threadAttr(a)}>${esc(threadName(a))}</button>`)
        .join('');
}
// Projected from the same mesh and pose as the small, data-free background.
const anchors = [
  [0.60855, 0.28168],
  [0.27611, 0.6003],
  [0.50907, 0.63371],
  [0.37052, 0.2878],
  [0.7212, 0.61455],
  [0.49564, 0.35951],
  [0.61987, 0.53318],
  [0.38858, 0.60965],
  [0.33956, 0.46777],
  [0.70392, 0.43096],
  [0.47368, 0.5106],
  [0.56621, 0.34429],
  [0.46215, 0.22579],
  [0.65371, 0.58915],
  [0.39598, 0.52786],
  [0.61886, 0.4079],
  [0.43028, 0.29374],
  [0.38949, 0.39779],
  [0.53792, 0.46407],
  [0.32876, 0.58498],
  [0.44597, 0.60323],
  [0.56928, 0.58066],
  [0.61011, 0.63965],
  [0.51845, 0.21485],
  [0.32637, 0.38337],
  [0.65757, 0.47628],
  [0.70361, 0.50268],
  [0.66425, 0.37889],
  [0.52069, 0.29442],
  [0.65664, 0.29236],
  [0.57681, 0.6343],
  [0.28431, 0.48271],
];
function drawStill() {
  const frame = stage.querySelector('.still-frame');
  const waiting = new Set(live?.needsYou?.map((n) => n.threadId));
  const agents = (live?.agents || [])
    .slice()
    .sort(
      (a, b) =>
        Number(waiting.has(b.threadId)) - Number(waiting.has(a.threadId)) ||
        a.threadId.localeCompare(b.threadId),
    );
  const next = agents.slice(0, anchors.length).map((a, i) => {
    const [x, y] = anchors[(i + (waiting.size ? 0 : 1)) % anchors.length];
    const button = document.createElement('button');
    button.dataset.thread = a.threadId;
    button.classList.toggle('waiting', waiting.has(a.threadId));
    button.setAttribute('aria-label', threadName(a));
    button.style.left = x * 100 + '%';
    button.style.top = y * 100 + '%';
    return button;
  });

  const focused = frame.querySelector(':focus')?.dataset.thread;
  frame.replaceChildren(...next);
  if (focused) next.find((b) => b.dataset.thread === focused)?.focus({ preventScroll: true });
  const request = frame.querySelector('.waiting');
  const rect = request?.getBoundingClientRect();
  const area = stage.getBoundingClientRect();
  locateRequest(
    $('request-tag'),
    $('request-line'),
    rect
      ? { x: rect.left + rect.width / 2 - area.left, y: rect.top + rect.height / 2 - area.top }
      : null,
    area.width,
    area.height,
  );
}
window.addEventListener('resize', () => {
  if (active && failure && shape === 'brain') drawStill();
});
async function startScene() {
  const version = ++sceneVersion;
  if (!active || (!snapshot?.threads?.length && shape !== 'galaxy')) return;
  try {
    const { create } = await import('./mind-scene.js');
    if (!active || version !== sceneVersion) return;

    const canvas = document.createElement('canvas');
    canvas.setAttribute('aria-label', stage.firstElementChild.getAttribute('aria-label'));
    stage.firstElementChild.replaceWith(canvas);
    canvas.addEventListener(
      'webglcontextlost',
      () => {
        failure = true;
        stopScene();
        alternativeView();
      },
      { once: true },
    );
    scene = create(canvas, {
      quality: innerWidth <= 720 ? 'low' : 'high',
      reducedMotion: motion.matches,
    });
    scene.onPick(pick);
    scene.onFrame((project) => {
      if (
        shape === 'brain' &&
        innerWidth <= 720 &&
        !motion.matches &&
        scene?.stats().totalFrames % 10 === 0
      ) {
        const stats = scene.stats();
        if (stats.totalFrames > 25 && stats.fps > 0 && stats.fps < 15) {
          failure = true;
          stopScene();
          alternativeView();
          return;
        }
      }
      if (shape === 'galaxy') labels.frame(project);
      if (shape === 'brain') {
        const tag = $('request-tag');
        locateRequest(
          tag,
          $('request-line'),
          !selected && tag.dataset.thread ? project(tag.dataset.thread) : null,
          stage.clientWidth,
          stage.clientHeight,
        );
      }
    });
    scene.setData(snapshot || { threads: [] });
    scene.setLive(live);
    scene.setLimits(limits);
    scene.setMachines(machines || []);
    scene.setShape(shape);
    scene.focus(selected || selection);
    labels.update(shape === 'galaxy' ? machines || [] : [], selection);
    describe();
    await scene.ready;
  } catch {
    if (version !== sceneVersion) return;
    stopScene();
    failure = true;
    alternativeView();
  }
}
function stopScene() {
  ++sceneVersion;
  scene?.dispose();
  scene = null;
}
motion.addEventListener('change', () => {
  stopScene();
  startScene();
});

function safeLink(url, t3 = false) {
  try {
    const u = new URL(url);
    if (u.protocol === 'https:' || (t3 && ['http:', 't3-thread:'].includes(u.protocol)))
      return esc(u.href);
  } catch {}
  return '';
}
function row(a) {
  return `<button class="bd-row" ${threadAttr(a)}>${esc(threadName(a))}${arrow}</button>`;
}
export async function showThread(id) {
  if (inspect.open) inspect.close();
  if (active && shape === 'galaxy') switchShape('brain');
  if (!id) return;
  const version = ++detailVersion;
  selected = id;
  scene?.focus(id);
  sheet.innerHTML = `<header>Thread ${closeButton}</header><div aria-live="polite">${loading('Opening thread…')}</div>`;
  if (!sheet.open) sheet.showModal();
  sheet.querySelector('button').focus();
  sheet.scrollTop = 0;
  try {
    const a = await getJSON('/api/mind/thread?id=' + encodeURIComponent(id));
    if (version !== detailVersion) return;
    const recent = a.stepsRecent || [];
    const url = safeLink(a.openUrl, true);
    const parent = a.parent || snapshot?.threads.find((t) => t.id === a.parentId);
    const links = (a.pullRequests || [])
      .map((pr) => {
        const href = safeLink(pr.url || pr);
        return href
          ? `<a class="bd-row" target="_blank" rel="noopener noreferrer" href="${href}">${esc(pr.title || pr.label || 'Pull request ' + (pr.number || ''))} ↗</a>`
          : '';
      })
      .join('');
    sheet.lastElementChild.innerHTML = `<h2>${esc(threadName(a))}</h2>
      ${url ? `<a class="bd-button primary" href="${url}" target="_blank" rel="noopener noreferrer">Open in T3 ↗</a>` : '<p>No T3 link for this thread.</p>'}
      <dl><dt>Project</dt><dd><button class="bd-button" data-project="${esc(a.projectId)}">${esc(project(a.projectId))} ${arrow}</button></dd>
      <dt>Account</dt><dd><a href="#/usage">${esc(account(a.account))} ↗</a></dd>
      <dt>Model</dt><dd>${esc(a.model || 'Unknown')}</dd>
      <dt>Status</dt><dd>${esc(a.state)}</dd></dl>
      ${parent ? '<h3>Parent</h3>' + row(parent) : ''}
      ${a.children?.length ? '<h3>Sub-agents</h3>' + a.children.map(row).join('') : ''}
      ${links ? '<h3>Pull requests</h3>' + links : ''}
      <h3>Last steps</h3>
      ${recent.length ? recent.map((s) => `<div class="mind-step"><span>${esc(s.label)}</span><time>${when(s.at)}</time></div>`).join('') : 'No steps recorded.'}`;
  } catch (err) {
    if (version !== detailVersion) return;
    sheet.lastElementChild.innerHTML =
      err.status === 403
        ? 'This session cannot open thread details.'
        : error('Could not open this thread.');
  }
}
sheet.addEventListener('close', () => {
  ++detailVersion;
  selected = null;
  scene?.focus(null);
});
sheet.addEventListener('click', (e) => {
  if (e.target === sheet || e.target.closest('[data-dismiss]')) sheet.close();
  const button = e.target.closest('button');
  if (!button) return;
  if (button.hasAttribute('data-retry')) showThread(selected);
  if (button.dataset.thread) showThread(button.dataset.thread);
  if (button.dataset.project) {
    sheet.close();
    search.openProject(button.dataset.project);
  }
});
root.addEventListener('click', (e) => {
  const button = e.target.closest('button');
  if (!button) return;
  if (button.dataset.thread) showThread(button.dataset.thread);
  if (button.dataset.inspect) panel(button.dataset.inspect);
  if (button.dataset.machine) {
    if (failure) {
      panel('machines');
      return;
    }
    switchShape('galaxy');
    pick(machineId(button.dataset.machine));
    due.boxes = 0;
  }
  if (button.hasAttribute('data-browse')) {
    inspect.close();
    search.openThreads();
  }
  if (button.hasAttribute('data-retry')) refreshMind(true);
  if (button.dataset.shape) {
    if (button.dataset.shape === 'brain' && shape !== 'galaxy') return switchShape('brain');
    location.hash = button.dataset.shape === 'galaxy' ? '/machines' : '/mind';
  }
});

const endpoints = {
  live: '/api/mind/live',
  mind: '/api/mind',
  limits: '/api/limits',
  boxes: '/api/mind/machines',
};
const frequency = { live: 2000, mind: 60000, limits: 60000, boxes: 10000 };
const due = {};
document.addEventListener('space-cleaned', () => {
  due.boxes = 0;
});
async function update(key) {
  if (fetching.has(key)) return;
  const version = refreshVersion;
  fetching.add(key);
  due[key] = Date.now() + frequency[key];
  let result;
  try {
    result = key === 'boxes' ? await loadFleet() : await getJSON(endpoints[key]);
    if (version !== refreshVersion) return;
    failed.delete(key);
  } catch {
    if (version !== refreshVersion) return;
    failed.add(key);
    due[key] = Date.now() + Math.min(10000, frequency[key]);
  } finally {
    if (version === refreshVersion) fetching.delete(key);
  }
  const offline = !snapshot && failed.size === Object.keys(endpoints).length;
  const recovered = root.classList.contains('unavailable') && !offline;
  root.classList.toggle('unavailable', offline);
  if (offline) {
    alternative.innerHTML = error('Boxdeck is offline. Reconnecting automatically.');
    return;
  }
  if (recovered) alternativeView();
  if (key === 'mind') {
    if (result) {
      if (result.source === 'none') due.mind = Date.now() + 10000;
      result.threads ??= [];
      result.projects ??= [];
      const changed = !snapshot || snapshot.t !== result.t;
      snapshot = result;
      if ((!snapshot.threads.length || snapshot.source === 'none') && shape !== 'galaxy') stopScene();
      else if (!scene && !failure) startScene();
      else if (changed) scene?.setData(snapshot);
    }
    alternativeView();
    work();
    describe();
  }
  if (key === 'live') {
    if (result) {
      const prev = live;
      live = result;
      if (live.finished?.[0]?.at && prev && live.finished[0].at !== prev.finished?.[0]?.at)
        update('mind');

      const ids = new Set(live.agents?.map((a) => a.threadId));
      live.needsYou = live.stale ? [] : (live.needsYou || []).filter((a) => ids.has(a.threadId));
      scene?.setLive(live);
    }
    work();
  }
  if (key === 'limits') {
    if (result) {
      result.accounts ??= [];
      limits = result;
      scene?.setLimits(limits);
      if (shape === 'blackHole' && !weekly().length) {
        switchShape('brain');
      }
    }
    accounts();
    describe();
  }
  if (key === 'boxes') {
    if (result) {
      machines = result;
      scene?.setMachines(machines);
      if (shape === 'galaxy') labels.update(machines, selection);
    }
    fleet();
    if (failure && shape === 'galaxy') alternativeView();
  }
}
function refreshMind(force = false) {
  if (!active || document.hidden) return;
  text('mind-clock', timeText());
  for (const key of Object.keys(endpoints)) if (force || !(due[key] > Date.now())) update(key);
}
let pending;
const search = installSearch({
  data: () => snapshot,
  live: () => live,
  focusProject(id) {
    if (!id) {
      scene?.focus(selected);
      return;
    }
    const latest = snapshot?.threads
      .filter((t) => t.projectId === id)
      .sort((a, b) => b.updatedAt - a.updatedAt)[0];
    if (latest) scene?.focus(latest.id);
  },
  open: (id) => {
    if (active) showThread(id);
    else {
      pending = id;
      location.hash = '/mind';
    }
  },
});
function routeMind() {
  if (sheet.open) sheet.close();
  if (inspect.open) inspect.close();
  search.close();
  const requested = /^#\/?machines(?:\?|$)/.test(location.hash) ? 'galaxy' : 'brain';
  if (active && current === 'mind' && requested !== shape) {
    switchShape(requested);
    due.boxes = 0;
    refreshMind();
  }
  if (active === (current === 'mind')) return;
  active = current === 'mind';
  if (!active) {
    selection = null;
    clearInterval(loop);
    ++refreshVersion;
    fetching.clear();
    stopScene();
    return;
  }
  failure = false;
  shape = requested;
  root.dataset.shape = shape;
  alternativeView();
  work();
  accounts();
  fleet();
  if (snapshot || shape === 'galaxy') startScene();
  refreshMind(true);
  loop = setInterval(refreshMind, 1000);
  if (pending) {
    showThread(pending);
    pending = null;
  }
}
installLiveAgents(showThread);
window.addEventListener('hashchange', routeMind);
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refreshMind(true);
});
routeMind();

// The voice and review controls use the same local thread and project views.
export function openMindResult(id, nextShape) {
  if (id?.startsWith('thread:')) return showThread(id.slice(7));
  if (id?.startsWith('project:')) return search.openProject(id.slice(8));
  if (nextShape || id?.startsWith('machine:')) {
    const next = nextShape || 'galaxy';
    const open = () => {
      switchShape(next);
      if (id?.startsWith('machine:')) pick(id);
    };
    if (active) return open();
    window.addEventListener('hashchange', open, { once: true });
    location.hash = next === 'galaxy' ? '/machines' : '/mind';
  }
}
