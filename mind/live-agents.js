import { activity } from './mind-readout.js';

// The thread tree and the brain use the same definition of active work.
// Pane names are not thread identifiers. Never join them by folder or title.
export function installLiveAgents(openThread) {
  const board = $('live-agents'),
    expanded = new Set();
  let catalog,
    live,
    refreshAt = 0,
    loading = false,
    failed = false;
  function render() {
    if (current !== 'agents') return;
    const active = new Map((live?.agents || []).map((a) => [a.threadId, a]));
    const paneKeys = new Set([...active.values()].flatMap((a) => [a.pane_id, a.pane]).filter(Boolean));
    renderOtherSessions(active, paneKeys);
    if (!live) {
      board.textContent = failed ? 'Cannot load agents. Retrying…' : 'Loading agents…';
      return;
    }
    const summary = activity(live);
    text('view-summary', [summary.working, summary.needs].filter(Boolean).join(' '));
    if (failed || live.stale) {
      board.textContent = 'Live status is unavailable. Retrying…';
      return;
    }
    const needs = new Set(live.needsYou.map((a) => a.threadId));
    const nodes = new Map();
    for (const [id, a] of active) {
      const thread = catalog?.threads.get(id);
      const project = catalog?.projects.get(a.projectId || thread?.projectId);
      const name = thread?.title || a.title || project || 'Untitled thread';
      const waiting = needs.has(id);
      nodes.set(id, {
        id,
        name,
        project,
        parent: a.parentId || thread?.parentId,
        waiting,
        children: [],
        started: a.startedAt || thread?.createdAt,
        match: match([name, project, a.account, a.model, a.activity?.label].join(' ')),
      });
    }
    const roots = [];
    for (const node of nodes.values()) {
      const p = nodes.get(node.parent);
      if (p && p !== node) p.children.push(node);
      else roots.push(node);
    }
    const seen = new Set();
    function collect(node) {
      if (seen.has(node)) return false;
      seen.add(node);
      node.children = node.children.filter(collect);
      node.show = node.match || node.children.some((child) => child.show);
      node.urgent = node.waiting || node.children.some((child) => child.urgent);
      return true;
    }
    roots.forEach(collect);
    for (const node of nodes.values()) if (collect(node)) roots.push(node);
    const shown = [];
    function append(list, depth) {
      list.sort(
        (a, b) =>
          Number(b.urgent) - Number(a.urgent) ||
          (sorts.agents === 'name' ? a.name.localeCompare(b.name) : a.started - b.started),
      );
      for (const n of list) {
        if (!n.show) continue;
        const children = n.children.filter((child) => child.show);
        const open = expanded.has(n.id) || !!query();
        shown.push({ ...n, depth, children, open });
        if (open) append(children, depth + 1);
      }
    }
    append(roots, 0);
    if (!shown.length) {
      board.innerHTML = emptyHTML('No agents running.', active.size > 0);
      return;
    }
    if (!board.firstElementChild?.hasAttribute('data-key')) board.replaceChildren();
    syncRows(
      'live-agents',
      shown,
      (n) => n.id,
      (n) => {
        const count = n.children.length;
        const sub = n.project && n.name !== n.project ? `<small>${esc(n.project)}</small>` : '';
        return `<article class="thread-agent" style="--level:${Math.min(n.depth, 4)}">
       <button class="thread-open" data-thread="${esc(n.id)}">
         <i class="${n.waiting ? 'waiting' : ''}" aria-hidden="true"></i>
         <span>${esc(n.name)}${sub}</span>
         <small class="session-state ${n.waiting ? 'waiting' : 'working'}">${n.waiting ? 'Needs you' : 'Working'}</small>
       </button>
       ${
         count
           ? `<button class="thread-children" data-parent="${esc(n.id)}" aria-expanded="${n.open}">
        ${icon('M6 10l5 5 5-5')}${count} subagent${count === 1 ? '' : 's'}${!n.open && n.children.some((c) => c.urgent) ? '<span>Needs you</span>' : ''}</button>`
           : ''
       }
     </article>`;
      },
    );
  }
  board.onclick = (e) => {
    const b = e.target.closest('button');
    if (b?.dataset.thread) openThread(b.dataset.thread);
    else if (b?.dataset.parent) {
      const id = b.dataset.parent;
      if (expanded.has(id)) expanded.delete(id);
      else expanded.add(id);
      render();
    }
  };
  async function poll() {
    if (current !== 'agents' || loading || document.hidden) return;
    loading = true;
    try {
      const requests = [getJSON('/api/mind/live')];
      if (!catalog || Date.now() >= refreshAt) requests.push(getJSON('/api/mind').catch(() => null));
      const [next, map] = await Promise.all(requests);
      live = next;
      failed = false;
      if (map) {
        catalog = {
          threads: new Map(map.threads.map((t) => [t.id, t])),
          projects: new Map(map.projects.map((p) => [p.id, p.name])),
        };
        refreshAt = Date.now() + 60000;
      }
    } catch {
      failed = true;
    } finally {
      loading = false;
      render();
    }
  }
  document.addEventListener('agent-view', render);
  window.addEventListener('hashchange', poll);
  document.addEventListener('visibilitychange', poll);
  setInterval(poll, 2000);
  poll();
}
