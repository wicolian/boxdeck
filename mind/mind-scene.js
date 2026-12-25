/**
 * create(canvas, {quality: 'high' | 'low', reducedMotion: boolean})
 * setData({threads: [{id, projectId, createdAt, runs, steps}]})
 * setLive({agents: [{threadId, parentId, projectId, startedAt}], finished: [{threadId, at}]})
 * setLimits({accounts: [{windows: [{id: 'weekly', usedPct}]}]}) uses the highest weekly usage.
 * setMachines([{id,name,online,measured,lastSeen,cpuPct,memTotal,memUsed,diskUsed,diskTotal,
 *   processes?:[{pid,name,cpu,mem,age,folder,kind,startTicks,threadId}],ports?:[{pid,port}]}]).
 * Capacity is bytes. Missing readings stay null. Call setLive with agent.machine = machine.name.
 * With machines supplied, setShape('galaxy') switches to devices. Pick, project and focus use
 * machine:<id>, process:<URL-encoded id>:<pid>:<startTicks>, or agent:<threadId>.
 * Dates are Unix milliseconds. setShape('brain' | 'galaxy' | 'helix' | 'blackHole').
 * focus(threadId | null), onPick(threadId => ...), stats(), dispose() on unmount.
 * Optional onFrame(project => ...) exposes project(threadId) -> {x,y} in canvas CSS pixels.
 */
import * as T from './vendor/three.js';
import { loadCortex, surface, air } from './mind-cortex.js';
import { signals, dotLayer } from './mind-fibres.js';
import { post } from './mind-light.js';
import { machinesLayer } from './mind-machines.js';
import { sample, seed, places } from './mind-shapes.js';

const shapes = ['brain', 'galaxy', 'helix', 'blackHole'];
const clamp = (x) => Math.min(1, Math.max(0, x)),
  mix = (a, b, k) => a + (b - a) * k;
function free(group) {
  if (!group) return;
  group.removeFromParent();
  const geometry = new Set(),
    material = new Set();
  group.traverse((o) => {
    if (o.geometry) geometry.add(o.geometry);
    if (o.material) material.add(o.material);
  });
  for (const g of geometry) g.dispose();
  for (const m of material) m.dispose();
}
export function create(
  canvas,
  { quality = 'high', reducedMotion = false, maxDots = 12000, manual = false } = {},
) {
  const low = quality === 'low',
    cap = low
      ? Number.isSafeInteger(maxDots)
        ? Math.min(12000, Math.max(2000, maxDots))
        : 12000
      : 60000;
  const renderer = new T.WebGLRenderer({
    canvas,
    powerPreference: low ? 'low-power' : 'high-performance',
    preserveDrawingBuffer: manual,
  });
  renderer.autoClear = false;
  renderer.setClearColor(0, 1);
  const pipeline = post(renderer, low),
    scene = new T.Scene(),
    camera = new T.PerspectiveCamera(24, 1, 0.1, 40);
  const brain = new T.Group(),
    shell = new T.Group(),
    systems = machinesLayer(low, reducedMotion, cap);
  brain.add(shell);
  scene.add(brain, systems.group);
  const weights = new T.Vector4(1, 0, 0, 0),
    from = weights.clone(),
    target = weights.clone();
  const U = {
    weights: { value: weights },
    shellAlpha: { value: 1 },
    split: { value: 0 },
    machineMix: { value: 0 },
    used: { value: 0 },
    clock: { value: 0 },
    hot: { value: Array.from({ length: 8 }, () => new T.Vector4(0, 0, 0, 0)) },
    amber: { value: new T.Vector4() },
    px: { value: 1 },
    focus: { value: 6 },
  };
  const dust = air(scene, U, seed('dust'));
  let shape = 'brain',
    focused,
    drag,
    callback,
    afterFrame,
    machines,
    mesh,
    points,
    layer,
    lights,
    sites;
  let data,
    live = {},
    liveKey = '',
    paused = false,
    disposed = false,
    frame = 0,
    changedAt = -Infinity;
  let yaw = 0,
    pitch = 0,
    width = 1,
    height = 1,
    ratio = 1,
    resolution = 1,
    unit = 1,
    last = 0,
    frames = 0,
    totalFrames = 0,
    fps = 0,
    epoch = 0;
  const start = performance.now(),
    local = new T.Vector3(),
    aim = new T.Vector3();
  const observer = new ResizeObserver(resize);
  observer.observe(canvas);
  function resize() {
    if (disposed) return;
    width = Math.max(1, canvas.clientWidth);
    height = Math.max(1, canvas.clientHeight);
    unit = Math.min(width, height) * 0.42;
    camera.aspect = width / height;
    resolution = 1;
    epoch = 0;
    resizeBuffers();
    if (machines) systems.update(machines, live.agents, width, height);
    schedule();
  }
  // Only the backing buffers change. Projection, labels, hit testing and
  // CSS dimensions stay fixed, including the frame in which we resize.
  function resizeBuffers() {
    ratio =
      resolution * Math.min(low ? 1 : 1.25, canvas.ownerDocument.defaultView?.devicePixelRatio || 1);
    renderer.setDrawingBufferSize(width, height, ratio);
    pipeline.resize(Math.max(1, Math.floor(width * ratio)), Math.max(1, Math.floor(height * ratio)));
    U.px.value = Math.max(0.48, Math.min(height, width * 0.9) / 1080) * ratio;
  }
  const ready = loadCortex(low).then((result) => {
    if (disposed) {
      result.geometry.dispose();
      return;
    }
    mesh = result;
    sites = places(mesh);
    surface(shell, mesh.geometry, U);
    rebuild();
  });
  function rebuild() {
    if (!mesh || !data || disposed) return;
    free(layer);
    free(lights?.group);
    points =
      manual && data.geometry
        ? data.geometry
        : sample(data.threads || [], cap, mesh, live, sites, focused);
    U.split.value = points.split;
    const { dots, fur } = dotLayer(points, U);
    layer = new T.Group();
    layer.add(dots, fur);
    lights = signals(points, live, U, low);
    brain.add(layer, lights.group);
    settle();
    schedule();
  }
  function settle() {
    if (!points || reducedMotion) return;
    for (const entry of live.finished || []) {
      const i = points.index.get(entry.threadId);
      const elapsed = (Date.now() - entry.at) / 1000;
      if (i == null || elapsed < 0 || elapsed > 2) continue;
      points.settled[i] = U.clock.value - elapsed;
      layer.children[0].geometry.attributes.settled.needsUpdate = true;
    }
  }
  function setData(value) {
    data = value;
    rebuild();
  }
  function setLive(value) {
    live = value || {};
    const key = JSON.stringify([
      live.agents?.map((a) => [a.threadId, a.parentId, a.place, a.machine]),
      live.needsYou?.map((a) => a.threadId),
    ]);
    if (key !== liveKey) {
      liveKey = key;
      rebuild();
      if (machines) systems.update(machines, live.agents, width, height);
    } else settle();
    schedule();
  }
  function setMachines(value) {
    machines = value || [];
    data ??= { threads: [] };
    if (!points) rebuild();
    systems.update(machines, live.agents, width, height);
    schedule();
  }

  function setShape(name) {
    if (!shapes.includes(name) || shape === name) return;
    shape = name;
    from.copy(weights);
    target.set(0, 0, 0, 0).setComponent(shapes.indexOf(name), 1);
    changedAt = performance.now();
    yaw = pitch = 0;
    schedule();
  }
  // Mirror only queried points on the CPU for link endpoints, camera and
  // picking. The four buffers never move across the bus during a morph.
  function position(i, out) {
    const [a, b, c, d] = points.positions;
    const k = i * 3;
    for (let j = 0; j < 3; j++) {
      out.setComponent(
        j,
        a[k + j] * weights.x + b[k + j] * weights.y + c[k + j] * weights.z + d[k + j] * weights.w,
      );
    }
    return out;
  }

  function screenPoint(i) {
    position(i, local).applyMatrix4(brain.matrixWorld).project(camera);
    local.x = (1 + local.x) * width * 0.5;
    local.y = (1 - local.y) * height * 0.5;
    return local;
  }
  function project(id) {
    if (machines && shape === 'galaxy') return systems.project(id);
    const i = points?.index.get(id);
    if (i == null) return null;
    const { x, y } = screenPoint(i);
    return { x, y };
  }
  function pick(x, y, touch) {
    if (machines && shape === 'galaxy') {
      const id = systems.pick(x, y, touch);
      if (id) callback?.(id);
      return;
    }
    if (!points) return;
    let best = Infinity,
      owner;
    for (let i = 0; i < points.owners.length; i++) {
      const p = screenPoint(i),
        dist = (x - p.x) ** 2 + (y - p.y) ** 2;
      if (dist > (touch ? 24 : 14) ** 2) continue;
      const lit = lights.focus.has(points.owners[i]) && points.index.get(points.owners[i]) === i;
      if (!touch && !lit && dist > 49) continue;
      const cost = dist + 20 * p.z - (lit ? 180 : 0);
      if (cost < best) {
        best = cost;
        owner = points.owners[i];
      }
    }
    if (owner) callback?.(owner);
  }
  function schedule() {
    if (!frame && !manual && !paused && !disposed && points) frame = requestAnimationFrame(draw);
  }
  function draw(now) {
    frame = 0;
    if (!points || paused || disposed) return;
    const dt = now - last;
    if (low && dt < 30) {
      schedule();
      return;
    }
    if (
      !low &&
      !reducedMotion &&
      frames > 0 &&
      now - epoch > 1200 &&
      dt < 140 &&
      now - changedAt > 1500
    ) {
      const recent = (1000 * (frames + 1)) / (now - epoch);
      if (recent < 57.5 && resolution > 0.65) {
        resolution = Math.max(0.65, resolution - 0.05);
        resizeBuffers();
      }
    }
    const phase = reducedMotion ? 1 : clamp((now - changedAt) / 1400);
    weights.lerpVectors(from, target, phase * phase * (3 - 2 * phase));
    renderAt(
      reducedMotion ? 9 : 4 + (now - start) / 1000,
      1,
      0,
      reducedMotion ? 1 : 1 - Math.exp(-dt / 265),
    );
    last = now;
    if (!epoch || dt > 500) {
      epoch = now;
      fps = frames = 0;
    } else frames++;
    if (now - epoch > 1200) {
      fps = (1000 * frames) / (now - epoch);
      epoch = now;
      frames = 0;
    }
    if (!reducedMotion) schedule();
  }
  function renderAt(t, k = 1, pan = 0, blend = 1) {
    if (!points || disposed || paused) return;
    U.clock.value = t;
    // Lock the pose for native playback. Only the ambient light clock loops.
    const pose = manual ? 9 : t;
    const orbit = -0.3 + 0.16 * Math.sin(pose * 0.16);
    brain.rotation.set(
      pitch + mix(0.16, 0.05, k),
      yaw + mix(-0.75, orbit, k) + (1 - k) * 0.02 * pose,
      mix(0.1, 0, k),
    );
    brain.scale.setScalar(1 + 0.004 * Math.sin(pose * 0.9));
    const bow = Math.sin(k * Math.PI);
    camera.position.set(
      mix(-1.95, 0, k) + pan * 0.05,
      mix(0.22, 0.16, k) + 0.1 * bow,
      mix(4.9, 7.3, k) - 0.55 * bow,
    );
    camera.lookAt(mix(-1.95, 0, k) + pan * 0.03, mix(0.14, -0.1, k), 0);
    const i = points.index.get(focused);
    const selected = i != null && !reducedMotion && shape !== 'galaxy';
    if (selected) position(i, aim).applyEuler(brain.rotation).multiplyScalar(-brain.scale.x);
    else aim.set(0, 0, 0);
    brain.position.lerp(aim, blend);
    camera.zoom = mix(camera.zoom, Math.min(1, (width / height) * 0.91) * (selected ? 3.25 : 1), blend);
    camera.updateProjectionMatrix();
    camera.updateMatrixWorld();
    U.focus.value = mix(2.2, selected ? 7.3 : 5.5, k);
    U.shellAlpha.value = weights.x * weights.x;
    const amount = machines ? weights.y : 0;
    U.machineMix.value = amount;
    systems.draw(t, amount, ratio, focused, blend);
    shell.visible = weights.x > 0.001 && (manual || points.owners.length > 0);
    layer.children[1].visible = shell.visible;
    layer.visible = amount < 0.999;
    lights.group.visible = weights.x > 0.25;
    dust.visible = true;
    lights.animate(t);
    const u = pipeline.u;
    u.defocus.value = 0.66 * Math.pow(1 - k, 1.7);
    u.clock.value = t;
    u.dim.value = mix(0.66, 1, k);
    u.lamp.value.set(mix(0.55, 0, k), 0);
    u.bloom.value = mix(1.1, 0.9, k);
    pipeline.draw(scene, camera);
    totalFrames++;
    afterFrame?.(project);
  }

  const events = new AbortController();
  function listen(type, fn) {
    canvas.addEventListener(type, fn, { signal: events.signal });
  }
  listen('pointerdown', (e) => {
    if (!e.isPrimary || e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    drag = { id: e.pointerId, x: e.clientX, y: e.clientY, yaw, pitch };
  });
  listen('pointermove', (e) => {
    if (drag?.id !== e.pointerId) return;
    const dx = e.clientX - drag.x,
      dy = e.clientY - drag.y;
    if (Math.hypot(dx, dy) > 5) drag.moved = true;
    if (drag.moved) {
      yaw = drag.yaw + dx / unit;
      pitch = drag.pitch + dy / unit;
      schedule();
    }
  });
  listen('pointerup', (e) => {
    if (drag?.id !== e.pointerId) return;
    const rect = canvas.getBoundingClientRect();
    if (!drag.moved) pick(e.clientX - rect.left, e.clientY - rect.top, e.pointerType === 'touch');
    drag = null;
  });
  listen('pointercancel', () => {
    drag = null;
  });
  resize();
  return {
    setData,
    setMachines,
    setLive,
    setShape,
    project,

    ready,
    renderAt,
    projectPlaces() {
      return sites.map((p) => {
        local.fromArray(p).applyMatrix4(brain.matrixWorld).applyMatrix4(camera.matrixWorldInverse);
        const depth = clamp(0.5 + (camera.position.z + local.z) * 0.38);
        local.applyMatrix4(camera.projectionMatrix);
        return [(0.5 + 0.5 * local.x) * width, (0.5 - 0.5 * local.y) * height, depth];
      });
    },
    setPaused(value) {
      paused = value;
      if (paused) {
        cancelAnimationFrame(frame);
        frame = 0;
      } else schedule();
    },
    setLimits(value) {
      const windows = value?.accounts?.flatMap((a) => a.windows || []) || [];
      U.used.value = clamp(
        Math.max(
          0,
          ...windows
            .filter((w) => w.id === 'weekly' || w.durationMs === 604800000)
            .map((w) => w.usedPct),
        ) / 100,
      );
      schedule();
    },
    focus(id) {
      focused = id;
      if (id && points && !points.index.has(id) && data.threads?.some((t) => t.id === id)) rebuild();
      schedule();
    },
    onPick(fn) {
      callback = fn;
    },
    onFrame(fn) {
      afterFrame = fn;
      schedule();
    },
    stats() {
      const { memory, programs, render } = renderer.info;
      return {
        shape,
        fps: performance.now() - last > 500 ? 0 : fps,
        totalFrames,
        resolution,
        points: shape === 'galaxy' && machines ? systems.count() : points?.owners.length || 0,
        threads: points?.threads,
        runs: points?.runSlots,
        steps: 0,
        calls: render.calls,
        geometries: memory.geometries,
        textures: memory.textures,
        programs: programs.length,
      };
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      cancelAnimationFrame(frame);
      observer.disconnect();
      events.abort();
      systems.dispose();
      free(brain);
      free(dust);
      pipeline.dispose();
      scene.clear();
      renderer.dispose();
      callback = afterFrame = mesh = points = layer = lights = data = live = sites = machines = null;
    },
  };
}
