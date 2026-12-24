export const machineId = (id) => 'machine:' + id;
export const processId = (id, p) =>
  'process:' + encodeURIComponent(id) + ':' + p.pid + ':' + p.startTicks;

// Accept the fleet summary or the same rows enriched from machine detail.
// Counts are not substitutes for process records on the owner's screen.
export function normalizeMachines(rows) {
  return rows.map((row) => {
    if (row.ok != null) return row;
    const h = row.measured
      ? {
          cpu: row.cpuPct,
          memUsed: row.memUsed,
          memTotal: row.memTotal,
          uptime: row.uptime,
          netRx: row.netRx,
          netTx: row.netTx,
          diskTotal: row.diskTotal,
          diskUsed: row.diskUsed,
          diskPct:
            row.diskTotal > 0 && Number.isFinite(row.diskUsed)
              ? (100 * row.diskUsed) / row.diskTotal
              : null,
        }
      : {};
    return {
      ...row,
      ok: row.online,
      local: row.id === 'local',
      health: h,
      lastSeenAt: row.lastSeen,
      listeners: Array.isArray(row.ports) ? row.ports : null,
    };
  });
}
