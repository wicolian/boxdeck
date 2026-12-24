export function seed(key) {
  let h = 2166136261;
  for (let i = 0; i < key.length; i++) h = Math.imul(h ^ key.charCodeAt(i), 16777619);
  return () => {
    h = (h + 0x6d2b79f5) | 0;
    let t = Math.imul(h ^ (h >>> 15), 1 | h);
    t ^= t + Math.imul(t ^ (t >>> 7), 61 | t);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export function projectHue(id) {
  return seed(String(id))();
}

const week = 604800000,
  tau = 2 * Math.PI;
const ice = (row) => /claude|sonnet|opus|haiku/i.test(row.account + ' ' + row.model);
const distance = (a, b) => (a[0] - b[0]) ** 2 + (a[1] - b[1]) ** 2 + (a[2] - b[2]) ** 2;

// Stable, separated locations on exposed folds. The display can project the
// same anchors into a film without recording any information about an agent.
export function places(mesh, n = 32) {
  const sites = [],
    random = seed('cortex / anterior');
  for (let i = 0; i < n; i++) {
    let best,
      score = -Infinity;
    for (let j = 0; j < 180; j++) {
      const p = mesh.point(random),
        [x, y, z, k] = p;
      if (z < 0.26 || mesh.cav[k] > 0 || mesh.reg[k] > 1) continue;
      const sx = 0.96 * x - 0.27 * z;
      const cost =
        i === 0
          ? -((sx - 0.52) ** 2) - (y - 0.51) ** 2
          : Math.min(...sites.map(([u, v, w]) => (sx - 0.96 * u + 0.27 * w) ** 2 + (y - v) ** 2));
      const value =
        cost -
        0.5 * Math.max(0, 0.55 - z) -
        Math.max(0, -0.45 - y) -
        0.2 * Math.max(0, Math.abs(sx) - 1.07);
      if (value > score) {
        best = p;
        score = value;
      }
    }
    sites.push(best || mesh.point(random));
  }
  return sites;
}
export function sample(threads, cap, mesh, live, sites, focused) {
  const agents = live.agents || [],
    waiting = new Set(live.needsYou?.map((a) => a.threadId));
  const active = new Map(),
    byId = new Map(threads.map((t) => [t.id, t]));
  const ordered = agents
    .slice()
    .sort(
      (a, b) =>
        Number(waiting.has(b.threadId)) - Number(waiting.has(a.threadId)) ||
        a.threadId.localeCompare(b.threadId),
    );
  for (const a of ordered) {
    const id = a.threadId;
    if (!byId.has(id))
      byId.set(id, {
        id,
        projectId: a.projectId,
        account: a.account,
        createdAt: a.startedAt,
        updatedAt: a.startedAt,
        runs: 0,
      });
    const offset = waiting.size ? 0 : 1;
    active.set(id, sites[a.place ?? (active.size + offset) % sites.length]);
  }
  const all = Array.from(byId.values());
  const priority = (t) => (t.id === focused ? 2 : active.has(t.id) ? 1 : 0);
  const rows =
    all.length > cap
      ? all.sort((a, b) => priority(b) - priority(a) || b.updatedAt - a.updatedAt).slice(0, cap)
      : all;
  let oldest = Infinity,
    newest = 0,
    runs = 0,
    iceCount = 0,
    total = 0;
  for (const t of all) {
    const weight = 1 + t.runs;
    total += weight;
    if (ice(t)) iceCount += weight;
    newest = Math.max(newest, t.updatedAt || 0);
    oldest = Math.min(oldest, t.createdAt || 0);
  }
  for (const t of rows) runs += t.runs;
  const fraction = total ? iceCount / total : 0.5;
  const split = fraction === 1 ? 3 : fraction === 0 ? -3 : 0.11 + 2.2 * (fraction - 0.5);
  const runSlots = Math.min(runs, cap - rows.length),
    n = runSlots + rows.length;
  const positions = Array.from({ length: 4 }, () => new Float32Array(3 * n));
  const normals = new Float32Array(n * 3),
    style = new Float32Array(n * 4);
  const owners = [],
    index = new Map(),
    projects = new Map(),
    settled = new Float32Array(n).fill(-100);
  const furCount = Math.min(n, 52000),
    lp = new Float32Array(furCount * 6),
    ln = new Float32Array(furCount * 6),
    le = new Float32Array(furCount * 2);
  const side = (p) => p[0] * 0.55 - p[1] * 0.9 - split;
  let seen = 0;
  for (const row of rows) {
    const { id, projectId } = row,
      provider = ice(row) ? 0 : 1;
    const key = provider + ':' + projectId;
    if (!projects.has(key)) projects.set(key, mesh.point(seed(key)));
    const group = projects.get(key),
      random = seed(id);
    const age = Math.max(0, newest - (row.updatedAt || row.createdAt));
    const recency = 0.33 + 0.72 * Math.exp(-age / (4 * week)) + 0.45 * Math.exp(-age / week);
    const elapsed = Math.max(0, row.createdAt - oldest);
    const progress = elapsed / Math.max(1, newest - oldest);
    const nr = runs
      ? Math.floor(((seen + row.runs) * runSlots) / runs) - Math.floor((seen * runSlots) / runs)
      : 0;
    seen += row.runs;
    const clustered = random() < 0.38;
    let centre = active.get(id);
    index.set(id, owners.length);
    for (let j = 0; j <= nr; j++) {
      let point = centre,
        best = Infinity;
      const near = j > 0 && random() < 0.77;
      if (j || !centre)
        for (let t = 0; t < (near ? 16 : clustered ? 8 : 4); t++) {
          const p = mesh.point(random);
          const mismatch = Math.max(0, side(p) * (provider ? -1 : 1));
          const cost =
            mismatch * (near ? 0.3 : 2) +
            (near ? distance(p, centre) : clustered ? distance(p, group) : random());
          if (cost < best) {
            point = p;
            best = cost;
          }
        }
      if (j === 0) centre = point;
      const i = owners.length,
        [x, y, z, k] = point;
      owners.push(id);
      positions[0].set([x, y, z], 3 * i);
      normals.set(mesh.nor.subarray(k * 3, k * 3 + 3), i * 3);
      const u = random(),
        v = random(),
        w = random();
      const size = (j === 0 ? 0.13 : 0.03) + Math.pow(w, 36) * 0.87;
      style.set([u, size, recency * (0.72 + v * 0.95), provider], i * 4);
      if (i < furCount) {
        const length = 0.003 + 0.009 * v * v;
        for (let e = 0; e <= 1; e++) {
          const t = i * 2 + e;
          for (let d = 0; d < 3; d++) {
            const normal = normals[i * 3 + d];
            ln[3 * t + d] = normal;
            lp[3 * t + d] = positions[0][3 * i + d] + normal * length * e;
          }
          le[t] = e + (provider ? 10 : 0);
        }
      }
      const radius = 0.06 + Math.sqrt(1 - progress) * 1.08,
        angle = tau * projectHue(projectId) + radius * 4.7 + 0.1 * u;
      positions[1].set(
        [radius * Math.cos(angle), radius * 0.53 * Math.sin(angle), radius * 0.84 * Math.sin(angle)],
        3 * i,
      );
      const phase = (tau * elapsed) / week + Math.PI * (v > 0.5 ? 1 : 0),
        ht = (progress - 0.5) * 1.82;
      const width = w < 0.23 ? 0.42 * (2 * u - 1) : 0.39 + 0.065 * u;
      positions[2].set(
        [
          width * Math.cos(phase) + 0.34 * ht,
          ht - 0.145 * width * Math.cos(phase),
          width * Math.sin(phase),
        ],
        3 * i,
      );
      const theta = tau * u,
        ring = 0.32 + 0.83 * v * v;
      positions[3].set(
        [
          ring * Math.cos(theta),
          ring * 0.42 * Math.sin(theta) + ring * 0.18 * Math.cos(theta) + (w - 0.5) * 0.06,
          ring * 0.84 * Math.sin(theta),
        ],
        3 * i,
      );
    }
  }
  return {
    positions,
    style,
    normals,
    lp,
    ln,
    le,
    owners,
    index,
    settled,
    split,
    threads: rows.length,
    runSlots,
  };
}
