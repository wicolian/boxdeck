// A host supplies real readings and retains responsibility for process control.
import { normalizeMachines, machineId, processId } from './mind-machine-data.js';
const usage = (used, total) => (total > 0 && Number.isFinite(used) ? (100 * used) / total : null);
const reading = (n) => (Number.isFinite(n) ? Math.round(n) + '%' : 'Not measured');
const bytes = (n) =>
  !Number.isFinite(n)
    ? 'Not measured'
    : n >= 1e9
      ? (n / 1e9).toFixed(1) + ' GB'
      : Math.round(n / 1e6) + ' MB';
function rate(n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + ' MB/s';
  return n >= 1000 ? Math.round(n / 1000) + ' KB/s' : Math.round(n) + ' B/s';
}
function whenGone(row) {
  const t = row.lastSeenAt || Date.parse(row.since);
  if (!t) return 'Offline';
  const minutes = Math.max(0, Math.floor((Date.now() - t) / 60000));
  const [number, unit] =
    minutes >= 1440
      ? [Math.floor(minutes / 1440), 'day']
      : minutes >= 60
        ? [Math.floor(minutes / 60), 'hour']
        : [minutes, 'minute'];
  return (
    'Offline, ' +
    (row.lastSeenAt ? 'last seen ' : 'unreachable for ') +
    number +
    ' ' +
    unit +
    (number === 1 ? '' : 's') +
    (row.lastSeenAt ? ' ago' : '')
  );
}
function key(row) {
  return row.id || row.name;
}
export function machineLabels(element, { onSelect, onStop, onThread } = {}) {
  let records = [],
    selected = null,
    confirmation = null,
    busy = false;
  const doc = element.ownerDocument;
  function node(tag, cls, text) {
    const el = doc.createElement(tag);
    el.className = cls;
    if (text != null) el.textContent = text;
    return el;
  }
  function button(label, click, cls = '') {
    const el = node('button', cls, label);
    el.onclick = click;
    return el;
  }
  function cleanupButton(label, cls) {
    const b = node('button', cls, label);
    b.dataset.freeSpace = '';
    b.setAttribute('aria-haspopup', 'dialog');
    return b;
  }
  function detail(item, row) {
    item.classList.add('orbit-detail');
    const h = row.health || {};
    const subtitle = [
      h.uptime ? Math.floor(h.uptime / 3600) + 'h uptime' : '',
      Number.isFinite(h.netRx) ? rate(h.netRx) + ' in' : '',
      Number.isFinite(h.netTx) ? rate(h.netTx) + ' out' : '',
    ].filter(Boolean);
    if (subtitle.length) item.append(node('small', '', subtitle.join(' / ')));
    if (row.local) item.append(cleanupButton('Free up space', 'orbit-cleanup'));
    if (row.summaryOnly) {
      item.append(node('p', '', 'Totals only on this machine'));
      return;
    }
    if (row.measured === false) return;
    item.append(node('h3', '', 'Using the most now'));
    const sorted = [...(row.processes || [])]
      .sort((a, b) => b.cpu - a.cpu || b.mem - a.mem)
      .slice(0, 5);
    if (!sorted.length)
      item.append(node('p', '', row.processes ? 'No processes running' : 'Not measured'));
    for (const p of sorted) {
      const b = button('', () => onSelect?.(processId(key(row), p)), 'orbit-row');
      b.append(
        node('span', '', p.name),
        node('span', '', reading(p.cpu) + ' CPU'),
        node('span', '', bytes(p.mem)),
      );
      item.append(b);
    }
    for (const [title, list, fmt, link] of [
      ['Ports', row.listeners, (p) => [p.port, p.name || p.proc].filter(Boolean).join(' '), 'ports'],
      ['Containers', row.containers, (c) => [c.name, c.state].filter(Boolean).join(' '), 'docker'],
      ['Failed services', row.failedServices, (s) => s, null],
    ]) {
      const text = list ? list.map(fmt).join(', ') || 'None' : 'Not measured';
      const line = node(row.local && link ? 'a' : 'div', 'orbit-fact');
      if (row.local && link) line.href = '#/' + link;
      line.append(node('span', '', title), node('span', '', text));
      item.append(line);
    }
  }
  function processControls(item, row, p) {
    if (p.folder || p.cwd || Number.isFinite(p.age)) {
      const extra = [
        p.folder || p.cwd,
        Number.isFinite(p.age) ? Math.floor(p.age / 60) + ' min old' : '',
      ].filter(Boolean);
      item.append(node('small', '', extra.join(' / ')));
    }
    if (p.threadId && onThread)
      item.append(button('Open thread', () => onThread(p.threadId), 'orbit-open'));
    if (!row.local) {
      item.append(node('small', '', 'Can only be stopped on ' + row.name));
      return;
    }
    if (!onStop || !Number.isSafeInteger(p.startTicks) || p.startTicks <= 0 || p.pid <= 1) return;
    const tools = node('div', 'orbit-actions');
    const reset = () => {
      confirmation = null;
      tools.replaceChildren(button('Stop', ask, 'orbit-stop'));
    };
    const ask = () => {
      confirmation = selected;
      const cancel = button('Cancel', () => {
        reset();
        tools.firstChild.focus();
      });
      const confirm = button(
        'Stop',
        async () => {
          if (busy || confirmation !== selected) return;
          busy = confirm.disabled = cancel.disabled = true;
          confirm.textContent = 'Stopping…';
          try {
            await onStop(row, p);
            tools.replaceChildren(node('p', '', 'Stop signal sent'));
          } catch (error) {
            reset();
            tools.prepend(node('p', 'critical', error.message || 'Could not stop the process.'));
          } finally {
            busy = false;
            confirmation = null;
          }
        },
        'orbit-stop',
      );
      tools.replaceChildren(
        node('p', '', 'Stop ' + p.name + '? Unsaved work in it is lost.'),
        cancel,
        confirm,
      );
      cancel.focus({ preventScroll: true });
    };
    reset();
    item.append(tools);
  }
  function update(data, id) {
    if (id && confirmation === id) return;
    confirmation = null;
    selected = id;
    const rows = normalizeMachines(data);
    const restore = doc.activeElement?.closest('.orbit-name')?.dataset.key;
    element.replaceChildren();
    records = [];
    for (const row of rows) {
      const mid = machineId(key(row));
      const p = row.processes?.find((proc) => processId(key(row), proc) === id);
      if (id && !p && id !== mid) continue;
      const { cpu, memUsed, memTotal, diskPct } = row.health || {};
      const memory = usage(memUsed, memTotal);
      const item = node(
        'div',
        'orbit-name' + (row.ok ? '' : ' offline') + (p ? ' orbit-selected' : ''),
      );
      item.dataset.key = mid;
      const name = button(
        p ? p.name + ', on ' + row.name : row.name,
        () => onSelect?.(id ? null : mid),
        'orbit-title',
      );
      item.append(name);
      if (id) item.append(button('×', () => onSelect?.(null), 'orbit-close'));
      if (!row.ok) item.append(node('span', '', whenGone(row)));
      else if (p) {
        item.append(node('span', '', reading(p.cpu) + ' CPU'), node('span', '', bytes(p.mem)));
        processControls(item, row, p);
      } else {
        if (row.measured === false) item.append(node('span', '', 'Online, usage not measured'));
        else {
          if (Number.isFinite(cpu)) item.append(node('span', '', reading(cpu) + ' CPU'));
          item.append(
            node(
              'span',
              memory >= 97 ? 'critical' : memory >= 90 ? 'low' : '',
              'Memory ' + reading(memory).toLowerCase(),
            ),
          );
          const disk = 'Disk ' + reading(diskPct).toLowerCase() + (Number.isFinite(diskPct) ? ' full' : '');
          const level = diskPct >= 97 ? 'critical' : diskPct >= 90 ? 'low' : '';
          item.append(
            row.local && level
              ? cleanupButton(disk, 'orbit-pressure ' + level)
              : node('span', level, disk),
          );
        }
        if (id) detail(item, row);
      }
      element.append(item);
      if (mid === restore) name.focus({ preventScroll: true });
      records.push({ row, item, key: p ? id : mid, process: !!p });
    }
    if (id && !records.length) onSelect?.(null);
  }
  function frame(project) {
    const w = element.clientWidth,
      h = element.clientHeight,
      portrait = w < 800;
    records.forEach(({ row, item, key, process }, i) => {
      const pin = project(key);
      if (!pin || !pin.r) {
        item.hidden = true;
        return;
      }
      item.hidden = false;
      let x = pin.x,
        y = pin.y;
      if (process) {
        x = portrait ? w * 0.5 : pin.x + item.offsetWidth / 2 + 54;
        y = portrait ? pin.y + item.offsetHeight / 2 + 48 : pin.y;
      } else if (selected) {
        x = portrait ? w * 0.5 : Math.min(w * 0.2, 252);
        y = portrait ? h * 0.63 : h * 0.5;
      } else if (h > w) y -= pin.r * 0.75;
      else if (!row.ok) y += 48;
      else if (records.length === 1) {
        x -= pin.r * 0.91;
        y -= pin.r * 0.66;
      } else if (records.length <= 3) {
        x += pin.r * (i === 0 ? -0.78 : 0.75);
        y -= pin.r * (i === 0 ? 0.69 : 0.85);
      } else y -= pin.r * 0.81;
      const left = Math.min(w - item.offsetWidth - 12, Math.max(12, x - item.offsetWidth / 2));
      const top = Math.min(
        h - item.offsetHeight - 12,
        Math.max(portrait && !selected ? 68 : 12, y - item.offsetHeight / 2),
      );
      item.style.transform = `translate(${Math.round(left)}px,${Math.round(top)}px)`;
    });
  }
  return {
    update,
    frame,
    dispose() {
      element.replaceChildren();
      records = [];
    },
  };
}
