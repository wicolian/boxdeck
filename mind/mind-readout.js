// Shared between the signed-in view and the anonymous TV.
// Accept only live requests attached to an active agent.
export function activity(live) {
  const active = new Set(live?.agents?.map((a) => a.threadId));
  const waiting = new Set(
    live?.stale ? [] : live?.needsYou?.map((a) => a.threadId).filter((id) => active.has(id)),
  );
  const n = active.size - waiting.size;
  const word = ['No', 'One', 'Two', 'Three', 'Four', 'Five', 'Six', 'Seven', 'Eight', 'Nine', 'Ten'];
  return {
    request: waiting.values().next().value,
    count: waiting.size,
    working: live?.stale
      ? 'Live status unavailable.'
      : `${word[n] ?? n} agent${n === 1 ? '' : 's'} working.`,
    needs: waiting.size
      ? `${word[waiting.size] ?? waiting.size} need${waiting.size === 1 ? 's' : ''} you.`
      : '',
  };
}
const clock = new Intl.DateTimeFormat(undefined, {
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});
const day = new Intl.DateTimeFormat(undefined, { weekday: 'short' });
export const timeText = () => clock.format(Date.now());
// The accounts in the default folders, listed by the server under these ids.
const main = (a) => a.id === 'claudeAgent' || a.id === 'codex';
// One line per provider: its main account, else the next one with a usable reading. The
// limits panel lists every account, so a spent second account does not hide the
// main one here. A reading that could not be refreshed stays usable for an hour.
const usable = (a) =>
  a.state === 'ok' || (a.state === 'stale' && Date.now() - a.checkedAt < 3600000);
export function available(accounts) {
  const list = [];
  for (const provider of ['Claude', 'Codex']) {
    const mine = (accounts || [])
      .filter((a) => a.provider?.toLowerCase() === provider.toLowerCase())
      .sort((a, b) => main(b) - main(a));
    if (!mine.length) continue;
    list.push({ provider });
    for (const a of mine) {
      if (!usable(a)) continue;
      const rows = (a.windows || [])
        .filter((w) => ['weekly', 'session'].includes(w.id) && Number.isFinite(w.usedPct))
        .map((w) => ({ provider, left: 100 - w.usedPct, resetAt: w.resetsAt, window: w.id }));
      if (!rows.length) continue;
      list.push(...rows);
      break;
    }
  }
  return list;
}
export function drawLimits(container, rows, interactive = false) {
  const now = Date.now(),
    fragments = [];
  for (const provider of ['Claude', 'Codex']) {
    const matches = rows.filter((r) => r.provider === provider);
    if (!matches.length) continue;
    const row = matches
      .filter((r) => Number.isFinite(r.left) && (!r.resetAt || r.resetAt > now))
      .sort((a, b) => a.left - b.left)[0];
    const el = document.createElement(interactive ? 'button' : 'div');
    if (interactive) el.dataset.inspect = 'limits';
    el.className = 'agent-limit';
    el.dataset.provider = provider;
    const line = document.createElement('span'),
      amount = document.createElement('span'),
      reset = document.createElement('span');
    line.append(amount, reset);
    el.append(line);
    amount.textContent = provider;
    if (row) {
      const value = Math.round(Math.max(0, Math.min(100, row.left)));
      amount.textContent += ' ' + value + '%';
      const at = row.resetAt;
      if (at) reset.textContent = 'resets ' + (at - now < 86400000 ? clock : day).format(at);
      const bar = document.createElement('span'),
        fill = document.createElement('span');
      bar.className = 'left-bar';
      fill.style.width = value + '%';
      bar.append(fill);
      el.append(bar);
      if (value <= 10) el.classList.add('low');
      el.setAttribute('aria-label', amount.textContent + ' left ' + reset.textContent);
    } else reset.textContent = 'Not measured';
    fragments.push(el);
  }
  const old = container.querySelector(':focus')?.dataset.provider;
  container.replaceChildren(...fragments);
  if (old) fragments.find((el) => el.dataset.provider === old)?.focus({ preventScroll: true });
}
export function locateRequest(tag, line, point, width, height) {
  tag.hidden = line.hidden = !point;
  if (!point) return;
  const { x, y } = point;
  const unit = Math.min(width / 1920, height / 1080),
    length = Math.max(47, 150 * unit);
  const dir = x + length + tag.offsetWidth > width * 0.965 ? -1 : 1;
  const tx = x + dir * length,
    ty =
      width < 720
        ? Math.min(y - length, height * 0.225)
        : y + (y - length < height * 0.12 ? length : -length);
  tag.style.transform = `translate(${tx + dir * Math.max(8, 10 * unit) - (dir < 0 ? tag.offsetWidth : 0)}px,${ty - tag.offsetHeight / 2}px)`;
  line.style.width = Math.hypot(tx - x, ty - y) + 'px';
  line.style.transform = `translate(${x}px,${y}px) rotate(${Math.atan2(ty - y, tx - x)}rad)`;
}
