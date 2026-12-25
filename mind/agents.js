// Sessions and pane controls share a keyed row. A refresh must not remove a
// prompt that's being edited, or send it to the next row in the sort order.
function agentName(a) {
  const title = (a.threadTitle || a.title || a.terminal_title_stripped || '').trim();
  const folder = (a.cwd || '')
    .replace(/[/\\]+$/, '')
    .split(/[/\\]/)
    .pop();
  const kind = String(a.kind || 'agent').replace(/^./, (c) => c.toUpperCase());
  if (
    title &&
    title !== a.cwd &&
    !/^(?:~?\/|\w:\\|w\d+:p\d+|\d+$)/i.test(title) &&
    title.toLowerCase() !== kind.toLowerCase()
  )
    return title;
  return folder ? kind + ' in ' + folder : kind;
}

const paneOfAgent = (a) => a.pane_id || a.pane || '';
const agentKey = (a) => paneOfAgent(a) || 'process-' + a.pid;
const openAgents = new Set();
const paneTails = new Map();
let requestedPane = '';
function agentRoute(id) {
  requestedPane =
    id === 'agents' ? new URLSearchParams(location.hash.split('?')[1]).get('pane') || '' : '';
  if (id !== 'agents') {
    openAgents.clear();
    document.getElementById('other-sessions').open = false;
    paneTails.clear();
  }
}
function renderOtherSessions(threads, paneKeys) {
  const group = $('other-sessions');
  const sessions = (state?.agents || []).filter(
    (a) => paneOfAgent(a) && !threads.has(a.threadId || a.thread_id) && !paneKeys.has(paneOfAgent(a)),
  );
  group.hidden = !sessions.length;
  if (requestedPane || query()) group.open = true;
  const count = agentRows('agents-board', sessions);
  text('session-count', String(count));
}
function sessionStatus(a) {
  if (['waiting', 'needs_you', 'blocked'].includes(a.agent_status)) return a.agent_status;
  if (a.secs >= 86400 && a.cpu === 0) return 'idle';
  return a.agent_status || (a.cpu > 0 ? 'running' : 'idle');
}
function agentRows(id, all) {
  const sessions = id === 'agents-board';
  const items = all.filter((a) =>
    match(
      [
        agentName(a),
        a.kind,
        a.cwd,
        a.terminal_title_stripped,
        a.agent_status,
        a.pane_id,
        a.pane,
        a.pid,
        a.model,
      ].join(' '),
    ),
  );
  const ranks = {
    blocked: 0,
    waiting: 0,
    needs_you: 0,
    working: 1,
    running: 1,
    idle: 2,
    done: 3,
    unknown: 4,
  };
  items.sort((a, b) =>
    sorts[current] === 'name'
      ? agentName(a).localeCompare(agentName(b))
      : sorts[current] === 'age'
        ? b.secs - a.secs
        : (ranks[sessionStatus(a)] ?? 4) - (ranks[sessionStatus(b)] ?? 4),
  );
  let scroll;
  board(
    id,
    items,
    agentKey,
    (a) => {
      const key = agentKey(a),
        pane = paneOfAgent(a),
        name = agentName(a);
      if (sessions && requestedPane && (a.pane === requestedPane || a.pane_id === requestedPane)) {
        scroll = key;
        openAgents.add(key);
        requestedPane = '';
      }
      const expanded = sessions && openAgents.has(key);
      const status = sessionStatus(a),
        waiting = ranks[status] === 0;
      const statusText = waiting
        ? 'Needs you'
        : status === 'working' || status === 'running'
          ? 'Working'
          : status === 'done'
            ? 'Finished'
            : status === 'idle'
              ? 'Idle'
              : status;
      const info = [
        a.model && !name.toLowerCase().startsWith(a.model.toLowerCase()) ? a.model : '',
        a.tokens?.context?.match(/[\d.]+%/)?.[0],
        a.tokens?.limit,
      ].filter(Boolean);
      const details = [
        a.cwd,
        a.pid && 'PID ' + a.pid,
        a.pane_id && 'Pane ' + a.pane_id,
        a.pane && 'tmux ' + a.pane,
        a.win,
        a.secs && age(a.secs),
        a.pid && Number.isFinite(a.cpu) && Math.round(a.cpu) + '% CPU',
        a.rss && mem(a.rss),
      ].filter(Boolean);
      const label = `<span class="session-copy"><strong>${esc(name)}</strong>${info.length ? `<small>${info.map(esc).join(' · ')}</small>` : ''}</span>
     <span class="session-state ${waiting ? 'waiting' : ranks[status] === 1 ? 'working' : ''}">${esc(statusText)}</span>`;
      const focus = a.pane_id
        ? `<button class="agent-focus" data-focus="${esc(a.pane_id)}" aria-label="Focus ${esc(name)}">Focus</button>`
        : '';
      const link = pane ? '#/agents?pane=' + encodeURIComponent(pane) : '#/agents';
      const trigger = sessions
        ? `<button class="session-toggle" data-agent-toggle="${esc(key)}" aria-expanded="${expanded}">${label}${icon('M6 10l5 5 5-5')}</button>`
        : `<a class="session-toggle" href="${esc(link)}">${label}</a>`;
      return `<article class="agent-session">
      <div class="session-summary">${trigger}${focus}</div>
      ${
        expanded
          ? `<div class="session-expanded"><p>${details.map(esc).join(' · ')}</p>
       ${
         pane
           ? `<pre class="net-tail" data-tail="${esc(pane)}">${esc(paneTails.get(pane) || 'Reading the pane…')}</pre>
       <form class="net-prompt" data-herd-prompt="${esc(pane)}"><input name="text" aria-label="Prompt ${esc(name)}" required autocomplete="off" placeholder="Send a prompt"><button class="button-primary">Send</button></form>
       <div class="net-key-row">${['Enter', 'y', 'n', 'interrupt'].map((key) => `<button data-herd-action="${key}" data-pane="${esc(pane)}">${key === 'interrupt' ? 'Interrupt' : key}</button>`).join('')}</div>`
           : ''
       }</div>`
          : ''
      }
    </article>`;
    },
    'No agents are running. Start an agent to see its session here.',
    all.length,
  );
  if (scroll) {
    const wanted = Array.from($(id).children).find((row) => row.dataset.key === scroll);
    wanted?.scrollIntoView({ block: 'center' });
    pollAgentControls();
  }
  return items.length;
}
let checkingPanes = false;
async function pollAgentControls() {
  if (checkingPanes || document.hidden || current !== 'agents' || !$('other-sessions').open) return;
  checkingPanes = true;
  try {
    await Promise.all(
      [...$('agents-board').querySelectorAll('[data-tail]')].map(async (node) => {
        const pane = node.dataset.tail;
        let output;
        try {
          output =
            (await getJSON('/api/herd/read?pane=' + encodeURIComponent(pane) + '&lines=80')).text ||
            'No output yet.';
        } catch {
          output = 'Pane output unavailable.';
        }
        if (!node.isConnected || node.dataset.tail !== pane) return;
        paneTails.set(pane, output);
        if (node.textContent !== output) node.textContent = output;
      }),
    );
  } finally {
    checkingPanes = false;
  }
}
async function sendAgentControl(button, path, body) {
  if (button.disabled) return;
  button.disabled = true;
  try {
    const response = await fetch('/api/herd/' + path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!response.ok) throw Error((await response.json()).error || 'Could not send input.');
    text('action-status', path === 'interrupt' ? 'Interrupted the agent.' : 'Input sent.');
    await pollAgentControls();
    return true;
  } catch (e) {
    text('action-status', e.message);
    return false;
  } finally {
    button.disabled = false;
  }
}
document.getElementById('agents-board').addEventListener('click', (e) => {
  const toggle = e.target.closest('[data-agent-toggle]');
  if (toggle) {
    const key = toggle.dataset.agentToggle;
    if (openAgents.has(key)) openAgents.delete(key);
    else openAgents.add(key);
    renderCurrent();
    pollAgentControls();
    return;
  }
  const button = e.target.closest('[data-herd-action]');
  if (button) {
    const { pane, herdAction } = button.dataset;
    if (herdAction === 'interrupt') sendAgentControl(button, 'interrupt', { pane });
    else sendAgentControl(button, 'keys', { pane, keys: herdAction });
  }
});
document.getElementById('agents-board').addEventListener('submit', async (e) => {
  const form = e.target.closest('form[data-herd-prompt]');
  if (!form) return;
  e.preventDefault();
  const input = form.elements.text,
    message = input.value;
  if (!message.trim()) return;
  if (
    (await sendAgentControl(form.querySelector('button'), 'prompt', {
      pane: form.dataset.herdPrompt,
      text: message,
    })) &&
    input.value === message
  )
    form.reset();
});
setInterval(pollAgentControls, 2000);
