// Runs only on the source machine. Do not expose this module, or the
// database and its raw rows, through the worker's temporary HTTP origin.
import { readFile } from 'node:fs/promises';
import { decodeCortex } from '../../mind/mind-cortex.js';
import { sample } from '../../mind/mind-shapes.js';

export async function readThreads(path) {
  if (path.endsWith('.json')) {
    const { threads } = JSON.parse(await readFile(path));
    return threads.map(({ id, projectId, account, runs, createdAt, updatedAt }) => ({
      id,
      projectId,
      account,
      runs,
      createdAt,
      updatedAt,
    }));
  }
  const { DatabaseSync } = await import('node:sqlite');
  const db = new DatabaseSync(path, { readOnly: true });
  try {
    db.exec('PRAGMA query_only=ON; PRAGMA busy_timeout=20;');
    // Use the same last-run provider and run counts as the interactive scene.
    // Batch by key so a background export never pins a long WAL snapshot.
    const page = db.prepare(`SELECT t.thread_id AS id, t.project_id AS projectId,
      t.created_at AS createdAt,t.updated_at AS updatedAt,
      (SELECT count(*) FROM orchestration_v2_projection_runs WHERE thread_id=t.thread_id) AS runs,
      coalesce((SELECT coalesce(provider_instance_id,provider) FROM orchestration_v2_projection_runs
        WHERE thread_id=t.thread_id ORDER BY ordinal DESC LIMIT 1),t.provider_instance_id,'') AS account
     FROM orchestration_v2_projection_threads t WHERE t.deleted_at IS NULL AND t.thread_id>?
     ORDER BY t.thread_id LIMIT 128`);
    const rows = [];
    for (;;) {
      const batch = page.all(rows.at(-1)?.id || '');
      if (!batch.length) break;
      for (const row of batch)
        rows.push({
          ...row,
          createdAt: Date.parse(row.createdAt),
          updatedAt: Date.parse(row.updatedAt),
        });
    }
    return rows;
  } finally {
    db.close();
  }
}

export async function geometry(threads) {
  if (!threads.length) throw Error('No threads to render');
  const bin = await readFile(new URL('../../mind/vendor/brain.bin', import.meta.url));
  const mesh = decodeCortex(bin.buffer.slice(bin.byteOffset, bin.byteOffset + bin.byteLength));
  const cloud = sample(threads, 60000, mesh, {}, []);
  // Separate buffers by light colour. Each buffer contains xyz triples only.
  // Position is the only per-point input to the offline renderer.
  const groups = [[], []];
  const xyz = cloud.positions[0];
  for (let i = 0; i < xyz.length / 3; i++) {
    const x = xyz[3 * i],
      y = xyz[3 * i + 1],
      z = xyz[3 * i + 2];
    if (![x, y, z].every(Number.isFinite)) throw Error('Non-finite position');
    groups[cloud.style[4 * i + 3]].push(x, y, z);
  }
  return groups.map((g) => Buffer.from(Float32Array.from(g).buffer));
}
