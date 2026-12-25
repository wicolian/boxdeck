import * as T from './vendor/three.js';
import { normalizeMachines, machineId, processId } from './mind-machine-data.js';
import { seed } from './mind-shapes.js';

const tau = 2 * Math.PI;
const clamp = (x) => Math.min(1, Math.max(0, x));
// Orbit in the inclined plane of the host. The CPU mirrors this transform
// for hits and labels only. Both use CSS pixels at the focal plane.
function orbit(x, y, z, angle) {
  const c = Math.cos(angle),
    s = Math.sin(angle);
  return [x * c - y * s, x * s + y * c, z];
}
function projectLocal(system, rad, angle, height = 0) {
  const y = rad * Math.sin(angle);
  const [dx, dy, dz] = orbit(
    rad * Math.cos(angle),
    y * system.squash + height,
    y * 0.82,
    system.tilt,
  );
  const scale = system.r / (1 - 0.2 * dz);
  return [system.x + dx * scale, system.y + dy * scale];
}

const vertexShader = `
  uniform vec2 viewport,pan;
  uniform float clock,amount,dpr,zoom,focused,selected;
  attribute vec4 orbit,paint,meta;
  attribute vec2 released;
  varying vec3 tint;
  varying float kind,energy;
  void main(){
    float r=orbit.x,t=orbit.y+clock*orbit.z;
    float life=released.x<0.?1.:smoothstep(0.,1.3,clock-released.x);
    float shed=(1.-life)*released.y;
    r+=.32*life*shed;
    t+=.5*life*shed;
    float h=r*sin(t),c=cos(meta.x),s=sin(meta.x);
    vec2 p=mat2(c,s,-s,c)*vec2(r*cos(t),h*meta.y+orbit.w);
    float perspective=1./(1.-.164*h);
    p=position.xy+p*position.z*perspective;
    p=(p+pan-viewport*.5)*zoom*amount;
    gl_Position=vec4(2.*p/viewport*vec2(1.,-1.),0.,1.);
    float focus=focused<0.||abs(focused-meta.z)<.5?1.:.065;
    kind=meta.w;
    energy=paint.w;
    float pix=paint.w*perspective*dpr*sqrt(zoom);
    gl_PointSize=max(1.,pix)*amount;
    tint=paint.rgb*focus*amount*amount*(1.+shed*8.);
    if(selected>=0.){
      if(abs(float(gl_VertexID)-selected)<.5){
        tint=vec3(7.,12.,18.);
        gl_PointSize=max(gl_PointSize,28.*dpr);
      }else tint*=.075;
    }
    if(kind==3.)tint*=.84+.5*sin(4.*clock+orbit.y);
  }`;
const fragmentShader = `
  varying vec3 tint;
  varying float kind,energy;
  void main(){
    vec2 q=gl_PointCoord*2.-1.;
    float r=length(q);
    if(r>1.) discard;
    float f=exp(-4.8*r*r)*(1.-smoothstep(.62,1.,r));
    if(kind==1.){
      float core=exp(-150.*r*r)*4.+exp(-7.*r)*.35;
      float diffraction=.13*exp(-75.*abs(q.y)-2.6*abs(q.x));
      f=(core+diffraction)*(1.-smoothstep(.6,1.,r));
    }
    if(kind==4.){
      vec2 uv=q/.56;
      float edge=length(uv);
      vec3 normal=vec3(uv,sqrt(max(0.,1.-dot(uv,uv))));
      float light=max(0.,dot(normal,normalize(vec3(-.54,-.76,.42))));
      float rim=pow(1.-normal.z,2.6);
      f=(.08+.76*light+.13*rim)*(1.-smoothstep(.88,1.,edge))+.08*exp(-3.*r*r);
    }
    if(kind==2.){
      float surface=.61+.25*sqrt(max(0.,1.-r*r*4.));
      f=(1.-smoothstep(.28,.57,r))*(.63-.35*q.x-.64*q.y)*surface;
    }
    gl_FragColor=vec4(tint*f,1.);
  }`;

function layout(n, w, h) {
  if (n === 1) return [[0.5 * w, 0.47 * h, Math.min(w * 0.37, h * 0.56)]];
  if (w < h) {
    // Keep the camera full bleed while leaving the top controls clear.
    const top = w < 800 ? 68 : 0;
    const step = (h - top) / n;
    return Array.from({ length: n }, (_, i) => [
      w / 2,
      top + (i + 0.61) * step,
      Math.min(w * 0.36, step * 0.47),
    ]);
  }
  const size = Math.min(w * 0.216, h * 0.382);
  if (n <= 3)
    return [
      [0.285 * w, 0.405 * h, size],
      [0.726 * w, 0.598 * h, 0.88 * size],
      [0.365 * w, 0.827 * h, 0.39 * size],
    ];
  if (n === 5)
    return [
      [0.17 * w, 0.32 * h, 0.63 * size],
      [0.5 * w, 0.32 * h, 0.63 * size],
      [0.83 * w, 0.32 * h, 0.63 * size],
      [0.34 * w, 0.73 * h, 0.63 * size],
      [0.68 * w, 0.73 * h, 0.63 * size],
    ];
  const cols = Math.ceil(Math.sqrt(((n * w) / h) * 0.65)),
    rows = Math.ceil(n / cols);
  return Array.from({ length: n }, (_, i) => [
    (((i % cols) + 0.5) * w) / cols,
    ((Math.floor(i / cols) + 0.5) * h) / rows,
    0.39 * Math.min(w / cols, h / rows),
  ]);
}

export function machinesLayer(low, reducedMotion, maxDots = 12000) {
  const uniforms = {
    viewport: { value: new T.Vector2() },
    pan: { value: new T.Vector2() },
    clock: { value: 0 },
    amount: { value: 0 },
    zoom: { value: 1 },
    dpr: { value: 1 },
    focused: { value: -1 },
    selected: { value: -1 },
  };
  const material = new T.ShaderMaterial({
    vertexShader,
    fragmentShader,
    uniforms,
    depthTest: false,
    depthWrite: false,
    transparent: true,
    blending: T.AdditiveBlending,
  });
  const points = new T.Points(new T.BufferGeometry(), material);
  points.frustumCulled = false;
  const group = new T.Group();
  group.add(points);
  group.visible = false;
  const targets = new Map();
  let rows = [],
    systems = [],
    w = 1,
    h = 1,
    live = [];

  const previousDisk = new Map();
  const releases = new Map();
  function rebuild() {
    const coords = layout(rows.length, w, h);
    const values = { position: [], orbit: [], paint: [], meta: [], released: [] };
    targets.clear();

    systems = rows.map((row, i) => {
      const [x, y, r] = coords[i];
      return {
        x,
        y,
        r,
        idx: i,
        tilt: i % 2 ? 0.24 : -0.28,
        squash: i % 2 ? 0.49 : 0.42,
        name: row.id || row.name,
      };
    });
    const perMachine = Math.floor((low ? maxDots : 70000) / Math.max(rows.length, 1));
    rows.forEach((row, i) => {
      const count = !row.processes && Number.isSafeInteger(row.processCount) ? row.processCount : 0;
      const anonymous = Math.max(0, Math.min(count, Math.floor(perMachine / 3)));
      const budget = Math.max(
        0,
        Math.min(low ? 3500 : 17000, Math.floor((perMachine - (low ? anonymous + 1 : 0)) / 2)),
      );
      const sys = systems[i],
        { x, y, r, tilt, squash } = sys;
      function add(radius, angle, height, speed, color, size, kind = 0, id = null, release = null) {
        values.position.push(x, y, r);
        values.orbit.push(radius, angle, speed, height);
        values.paint.push(...color, size);
        values.meta.push(tilt, squash, i, kind);
        values.released.push(release?.time ?? -1, release?.gain ?? 0);
        if (id)
          targets.set(id, {
            sys,
            radius,
            angle,
            height,
            speed,
            kind,
            size,
            vertex: values.meta.length / 4 - 1,
          });
      }
      const health = row.health || {};
      const id = machineId(row.id || row.name);
      const cpu = Number.isFinite(health.cpu) ? clamp(health.cpu / 100) : null;
      const power = cpu === null ? 0.18 : 0.68 + cpu * 14;
      const unknown = row.ok && row.measured === false;
      const diameter = unknown
        ? Math.min(125, Math.max(54, r * 0.82))
        : row.ok
          ? Math.min(164, Math.max(54, r * 0.366))
          : Math.min(90, Math.max(48, r * 0.48));
      add(
        0,
        0,
        0,
        0,
        unknown ? [0.4, 0.69, 1.06] : row.ok ? [power * 0.66, power * 0.91, power] : [0.23, 0.32, 0.45],
        diameter,
        unknown ? 4 : row.ok ? 1 : 2,
        id,
      );
      if (!row.ok || unknown) {
        previousDisk.delete(id);
        releases.delete(id);
        return;
      }
      const previous = previousDisk.get(id);
      if (!reducedMotion && Number.isFinite(health.diskPct) && previous > health.diskPct)
        releases.set(id, { from: previous / 100, time: uniforms.clock.value });
      previousDisk.set(id, health.diskPct);
      const change = releases.get(id);
      if (change && uniforms.clock.value - change.time > 1.5) releases.delete(id);

      // A broad spiral of equal capacity samples, one turn per resource.
      // Sample count represents resolution, never a count of processes.
      const memory =
        health.memTotal > 0 && Number.isFinite(health.memUsed)
          ? (100 * health.memUsed) / health.memTotal
          : health.memoryPct;
      for (const [band, value] of [
        [0, memory],
        [1, health.diskPct],
      ]) {
        if (!Number.isFinite(value)) continue;
        const used = clamp(value / 100);
        const rand = seed(row.name + ':' + band);
        const shade =
          value >= 97
            ? [1, 0.037, 0.018]
            : value >= 90
              ? [1, 0.29, 0.035]
              : band
                ? [0.062, 0.26, 1]
                : [0.42, 0.68, 1];
        const start = band ? -0.9 : 2.26;
        for (let j = 0; j < budget; j++) {
          const fraction = (j + 0.5) / budget;
          const lane = rand() + rand() + rand() - 1.5;
          const theta = start + fraction * tau;
          const distance =
            (band ? 0.77 : 0.315) + fraction * (band ? 0.35 : 0.38) + lane * (band ? 0.139 : 0.125);
          const thickness = (rand() + rand() - 1) * (0.036 + 0.045 * Math.abs(lane));
          const level =
            (fraction < used ? 1 : 0.147) * (0.08 + Math.pow(rand(), 4) * 0.94) * (low ? 2.1 : 1);
          const size = Math.max(0.95, r / 190) * (0.8 + 1.22 * rand()) * (low ? 1.4 : 1);
          const shed =
            band && change && fraction >= used && fraction < change.from
              ? { time: change.time, gain: 1 + lane * 0.4 }
              : null;
          add(
            distance,
            theta,
            thickness,
            0,
            shade.map((c) => c * level),
            size,
            0,
            null,
            shed,
          );
        }
      }
      const ports = new Set(row.listeners?.map((p) => p.pid));
      // A display has only a count. Identical points convey no per-process facts.
      if (anonymous) {
        const rand = seed(row.name + ':anonymous');
        for (let j = 0; j < anonymous; j++) {
          add(
            0.24 + 0.9 * rand(),
            tau * rand(),
            (rand() - 0.5) * 0.28,
            0.055,
            [0.19, 0.4, 0.76],
            Math.max(2.5, r * 0.014),
          );
        }
      }
      const all = row.processes || [];
      const byCPU = [...all].sort((a, b) => b.cpu - a.cpu || b.mem - a.mem);
      const byMemory = [...all].sort((a, b) => b.mem - a.mem || b.cpu - a.cpu);
      const top = new Set();
      for (let j = 0; j < all.length && top.size < 5; j++) {
        top.add(byCPU[j]);
        if (top.size < 5) top.add(byMemory[j]);
      }
      for (const p of row.processes || []) {
        const key = processId(row.id || row.name, p);
        const rand = seed(key);
        const tags = p.tags || [p.kind];
        const agent = tags.includes('agent'),
          server = tags.includes('server') || ports.has(p.pid);
        const family = agent
          ? 0
          : server
            ? 1
            : tags.includes('browser')
              ? 2
              : tags.includes('container')
                ? 3
                : 4;
        const load = clamp((p.cpu || 0) / 100);
        const memory = clamp(Math.sqrt((p.mem || 0) / 2 ** 31));
        const weight = Math.max(memory, load);
        const radius = top.has(p)
          ? 0.21 + 0.21 * (1 - weight) + 0.04 * rand()
          : 0.26 + 0.114 * family + 0.32 * (1 - weight) + 0.1 * rand();
        const angle = tau * rand();
        const rate = (0.033 + 0.018 * rand()) / Math.pow(radius, 1.5);
        const amp = (top.has(p) ? 1.25 : 0.16) * (0.44 + Math.sqrt(load) * 4);
        const size = Math.max(2.1, r / 94) * (top.has(p) ? 3.2 + memory * 3 : 0.69 + memory * 1.8);
        const tint = agent ? [0.5, 0.81, 1] : server ? [0.22, 0.51, 1] : [0.27, 0.43, 0.85];
        add(
          radius,
          angle,
          (rand() - 0.5) * 0.23,
          rate,
          tint.map((c) => c * amp),
          size,
          0,
          key,
        );
      }
      for (const a of live.filter((a) => a.machine === row.name)) {
        const rand = seed(a.threadId);
        add(
          0.21 + 0.11 * rand(),
          tau * rand(),
          0.05,
          0.13,
          [1.4, 3, 6],
          Math.max(10, r * 0.067),
          3,
          'agent:' + a.threadId,
        );
      }
    });
    const geometry = new T.BufferGeometry();
    for (const [name, array] of Object.entries(values))
      geometry.setAttribute(
        name,
        new T.Float32BufferAttribute(array, name === 'position' ? 3 : name === 'released' ? 2 : 4),
      );
    points.geometry.dispose();
    points.geometry = geometry;
  }
  function locate(target) {
    const { sys, radius, angle, height, speed } = target;
    return projectLocal(sys, radius, angle + speed * uniforms.clock.value, height);
  }
  function project(id) {
    if (!targets.has(id)) return null;
    const [x, y] = locate(targets.get(id)),
      pan = uniforms.pan.value;
    const factor = uniforms.zoom.value * uniforms.amount.value;
    return {
      x: w / 2 + (x + pan.x - w / 2) * factor,
      y: h / 2 + (y + pan.y - h / 2) * factor,
      r: targets.get(id).sys.r * factor,
    };
  }
  return {
    group,
    count: () => points.geometry.attributes.position?.count || 0,
    project,
    update(data, agents, width, height) {
      rows = normalizeMachines(data);
      live = agents || [];
      w = width;
      h = height;
      uniforms.viewport.value.set(w, h);
      rebuild();
    },
    draw(time, amount, ratio, focus, blend) {
      group.visible = amount > 0.001;
      if (!group.visible) return;
      uniforms.clock.value = time;
      uniforms.amount.value = amount;
      uniforms.dpr.value = ratio;
      const target = targets.get(focus);
      uniforms.focused.value = target?.sys.idx ?? -1;
      uniforms.selected.value = target?.kind === 0 ? target.vertex : -1;
      const zoom = target && !reducedMotion ? Math.min(3.1, w / (2.6 * target.sys.r)) : 1;
      uniforms.zoom.value += (zoom - uniforms.zoom.value) * blend;
      const [x, y] = target && !reducedMotion ? locate(target) : [w / 2, h / 2];
      const pan = uniforms.pan.value;
      const card = target && target.kind !== 0 && !reducedMotion;
      // Centre the star in the space to the right of the detail panel.
      // The shader applies zoom after pan, so work back from screen pixels.
      const offset = card && w >= 800 ? Math.min(231, w * 0.24) / zoom : 0;
      pan.x += (w / 2 + offset - x - pan.x) * blend;
      pan.y += (h * (card && w < 800 ? 0.23 : 0.5) - y - pan.y) * blend;
    },
    pick(x, y, touch) {
      let best = Infinity,
        id;
      for (const [key, t] of targets) {
        const p = project(key),
          dist = Math.hypot(x - p.x, y - p.y);
        if (
          dist <=
            Math.max(
              touch ? 22 : 7,
              t.kind === 1 || t.kind === 2 ? t.size * 0.21 : t.size * 0.45,
            ) &&
          dist < best
        ) {
          id = key;
          best = dist;
        }
      }
      if (!id)
        for (const s of systems) {
          const key = machineId(s.name),
            c = project(key);
          if (Math.hypot((x - c.x) / c.r, (y - c.y) / (c.r * 0.66)) < 1.25) return key;
        }
      return id;
    },
    dispose() {
      for (const node of [points]) {
        node.geometry.dispose();
        node.material.dispose();
      }
      targets.clear();
    },
  };
}
