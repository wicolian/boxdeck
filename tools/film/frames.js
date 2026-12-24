// Offline, on an isolated origin. No display session or live data is used.
import { create } from './mind/mind-scene.js';

import { loadCortex } from './mind/mind-cortex.js';
import { seed } from './mind/mind-shapes.js';

// Recover normals from the public cortical surface. The worker gets no
// timestamps, identifiers, titles, user names, text or live activity.
async function stillCloud() {
  const [mesh, ...groups] = await Promise.all([
    loadCortex(false),
    ...[0, 1].map(async (n) => new Float32Array(await (await fetch('./points/' + n)).arrayBuffer())),
  ]);
  const n = (groups[0].length + groups[1].length) / 3;
  const first = groups[0].length / 3;
  const xyz = new Float32Array(n * 3);
  xyz.set(groups[0]);
  xyz.set(groups[1], groups[0].length);
  const points = mesh.geometry.attributes.position.array;
  const cells = new Map();
  const key = (x, y, z) => x + 256 * (y + 256 * z);
  for (let i = 0; i < points.length; i += 3) {
    const k = key(
      Math.round(points[i] * 28),
      Math.round(points[i + 1] * 28),
      Math.round(points[i + 2] * 28),
    );
    if (!cells.has(k)) cells.set(k, []);
    cells.get(k).push(i);
  }
  const normals = new Float32Array(3 * n),
    style = new Float32Array(4 * n),
    index = new Map();
  const lp = new Float32Array(6 * n),
    ln = new Float32Array(6 * n),
    le = new Float32Array(2 * n);
  for (let i = 0; i < n; i++) {
    const x = xyz[3 * i],
      y = xyz[3 * i + 1],
      z = xyz[3 * i + 2];
    let nearest = 0,
      dist = Infinity;
    for (let a = -1; a <= 1; a++)
      for (let b = -1; b <= 1; b++)
        for (let c = -1; c <= 1; c++) {
          const cell = cells.get(
            key(Math.round(x * 28) + a, Math.round(y * 28) + b, Math.round(z * 28) + c),
          );
          if (cell)
            for (const j of cell) {
              const d = (points[j] - x) ** 2 + (points[j + 1] - y) ** 2 + (points[j + 2] - z) ** 2;
              if (d < dist) {
                dist = d;
                nearest = j;
              }
            }
        }
    normals.set(mesh.nor.subarray(nearest, nearest + 3), 3 * i);
    const random = seed(x + ',' + y + ',' + z);
    const u = random(),
      v = random(),
      blue = i >= first;
    style.set([u, 0.075 + Math.pow(random(), 36) * 0.87, 0.4 + 0.9 * v, blue ? 1 : 0], 4 * i);
    for (let e = 0; e < 2; e++) {
      le[2 * i + e] = e + (blue ? 10 : 0);
      for (let j = 0; j < 3; j++) {
        const normal = normals[i * 3 + j];
        ln[i * 6 + e * 3 + j] = normal;
        lp[i * 6 + e * 3 + j] = xyz[i * 3 + j] + e * normal * (0.003 + 0.009 * v * v);
      }
    }
  }
  // A sparse set of fixed paths, with no running lights or comets.
  const wires = Math.min(n, 620);
  for (let i = 0; i < wires; i++) index.set(i, Math.floor((i * n) / wires));
  mesh.geometry.dispose();
  return {
    positions: [xyz, xyz, xyz, xyz],
    style,
    normals,
    lp,
    ln,
    le,
    settled: new Float32Array(n).fill(-100),
    index,
    owners: { length: n },
    split: first === n ? 3 : first === 0 ? -3 : 0.11 + 2.2 * (first / n - 0.5),
  };
}

function ease(x) {
  // cubic-bezier(.62,0,.16,1), sampled at video frame boundaries.
  let t = x;
  for (let i = 0; i < 8; i++) {
    const u = 1 - t;
    const error = 3 * u * u * t * 0.62 + 3 * u * t * t * 0.16 + t * t * t - x;
    const slope = 3 * u * u * 0.62 + 6 * u * t * (0.16 - 0.62) + 3 * t * t * (1 - 0.16);
    t -= error / slope;
  }
  return t * t * (3 - 2 * t);
}

const canvas = document.querySelector('canvas');
const scene = create(canvas, { manual: true });
async function render() {
  const { counts } = await (await fetch('./map')).json();
  scene.setData({ geometry: await stillCloud() });
  await scene.ready;
  for (const [name, count] of Object.entries(counts)) {
    const loop = name === 'agents' || name === 'home';
    for (let i = 0; i < count; i++) {
      const phase = i / count;
      const view = loop
        ? Number(name === 'agents')
        : name === 'in'
          ? ease(i / (count - 1))
          : 1 - ease(i / (count - 1));
      // All animated noise, dust, veins and light are on the same continuous
      // periodic clock. Exclude the repeated endpoint from the MP4.
      const time = 9 + (loop ? (Math.sin(2 * Math.PI * phase) * count) / (60 * 2 * Math.PI) : 0);
      scene.renderAt(time, view);
      const places = scene.projectPlaces().map((p) => p.map((x) => Math.round(x * 100) / 100));
      const frame = await new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.96));
      if (!frame) throw Error('Empty frame');
      const reply = await fetch('./' + name + '/' + i, {
        method: 'POST',
        body: frame,
        headers: { 'X-Places': JSON.stringify(places) },
      });
      if (!reply.ok) throw Error('Frame rejected');
    }
  }
}
try {
  await render();
  document.title = 'Complete';
} catch (error) {
  document.title = 'Failed';
  throw error;
} finally {
  scene.dispose();
}
