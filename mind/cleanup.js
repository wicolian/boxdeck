// Cleanup is an owner action. The server supplies the only target IDs we
// can submit. A refreshed preview always requires a fresh confirmation.
const endpoint = '/api/mind/cleanup/';
const sheet = document.createElement('dialog');
sheet.className = 'space-sheet';
sheet.setAttribute('aria-labelledby', 'space-title');
sheet.innerHTML = `<header><button data-do="back" aria-label="Back" hidden>‹</button>
 <h2 id="space-title">Free up space</h2>
 <button data-do="close" aria-label="Close cleanup"><svg width="20" height="20" viewBox="0 0 20 20" aria-hidden="true"><path d="M4 4l12 12m0-12L4 16" stroke="currentColor" stroke-width="1.6" fill="none"/></svg></button></header>
 <div class="space-page" tabindex="-1"></div>`;
document.body.append(sheet);
const page = sheet.lastElementChild;
const text = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch],
  );
const bytes = (n) => {
  if (!Number.isFinite(n) || n < 0) return 'Not measured';
  if (n === 0) return '0 GB';
  if (n < 1e6) return n < 1000 ? Math.round(n) + ' B' : Math.round(n / 1e3) + ' KB';
  const [size, unit] = n >= 1e12 ? [1e12, 'TB'] : n >= 1e9 ? [1e9, 'GB'] : [1e6, 'MB'];
  return Number((n / size).toFixed(1)).toLocaleString() + ' ' + unit;
};
const date = (n) =>
  n
    ? new Date(n).toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
      })
    : '';
const measured = (item) => !item.sizePending && Number.isFinite(item.bytes) && item.bytes >= 0;
const itemSize = (item) => (item.sizePending ? 'Size not measured' : bytes(item.bytes));
const sum = (items) => items.reduce((n, item) => n + (measured(item) ? item.bytes : 0), 0);
const listOnly = (item) =>
  /^Finished proofs and scratch folders/.test(item.name) || item.reason === 'Listing only';
const manual = (item) => item.tier === 3 && !listOnly(item);
const reviewTargets = (rows) => rows.flatMap((row) => (row.members?.length ? row.members : [row]));
const bySize = (a, b) => (measured(b) ? b.bytes : -1) - (measured(a) ? a.bytes : -1);
const primaryMinimum = 100e6;
const projectBuilds = (item) => item.tier === 2 && item.buttonOnly === true && item.members?.length > 0;
const eligible = (item) =>
  item.eligible === true &&
  (item.tier === 1 || item.tier === 2) &&
  (!item.members?.length || projectBuilds(item)) &&
  !listOnly(item);
const paths = {
  build: 'M3 8l9-5 9 5-9 5-9-5Zm0 5 9 5 9-5M3 18l9 5 9-5',
  downloads: 'M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4',
  branch:
    'M6 7v10m0-4c10 0 12-2 12-6M6 3a2 2 0 1 1 0 4 2 2 0 1 1 0-4ZM6 17a2 2 0 1 1 0 4 2 2 0 1 1 0-4ZM18 3a2 2 0 1 1 0 4 2 2 0 1 1 0-4Z',
  process: 'M3 4h18v16H3zM7 9l3 3-3 3m5 0h5',
  image: 'M3 6h18v13H3zM3 16l5-5 5 5 3-3 5 5M15 9h1',
  folder: 'M3 6h7l2 3h9v11H3z',
  volume: 'M4 6c0-4 16-4 16 0S4 10 4 6Zm0 0v12c0 4 16 4 16 0V6M4 12c0 4 16 4 16 0',
  check: 'M4 12l5 5L20 6',
  skip: 'M5 12h14',
};
function symbol(name) {
  return `<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true"><path d="${paths[name]}"/></svg>`;
}
function describe(item) {
  const name = item.name || '';
  if (listOnly(item))
    return ['folder', 'Finished temporary work', 'For inspection only. These folders stay on disk.'];
  if (projectBuilds(item)) return ['build', name, 'Older test builds. The newest 3 stay.'];
  if (item.members?.length)
    return ['image', 'Saved builds', 'Open the group to check one build at a time.'];
  if (manual(item)) {
    if (name.startsWith('Volume '))
      return [
        'volume',
        'Unused storage volume',
        'It may hold the only copy of a database. Check its contents and backup first.',
      ];
    if (name.startsWith('Image '))
      return ['image', 'Unused image', 'This may be the only copy. Check that you can rebuild it.'];
    return ['folder', 'Unrecognized folder', 'Check the contents first. Removal is permanent.'];
  }
  if (name.startsWith('Merged checkout '))
    return ['branch', 'Merged project copies', 'These changes are merged. The branches stay.'];
  if (name.includes('(PID '))
    return [
      'process',
      'Leftover helpers',
      'Their tasks ended over two hours ago. Idle helpers will be asked to close.',
    ];
  if (name.startsWith('Dangling image '))
    return ['image', 'Unused image layers', 'No container uses them.'];
  if (name === 'Unused pnpm packages')
    return [
      'downloads',
      'Unused downloads',
      'Only unused copies go. The estimate includes shared files.',
    ];
  if (name === 'npm cache') return ['downloads', 'Cached downloads', 'They can be downloaded again.'];
  if (/build cache/i.test(name))
    return ['build', 'Build leftovers', 'They are made again when needed.'];
  return ['folder', 'Unused files', 'Checked again before removal.'];
}
// Keep the overview broad, then identify each individual result.
function itemLabel(item) {
  if (item.name === 'Docker build cache') return 'Container builds';
  if (item.name === 'Go build cache') return 'Compiled files';
  if (item.name === 'npm cache' || item.name === 'Unused pnpm packages') return describe(item)[1];
  return item.name;
}
function reason(value) {
  if (!value) return 'The safety check could not be completed.';
  if (/24 hours/i.test(value)) return 'Used in the last day.';
  if (/uncommitted|untracked|unpushed|open pull request/i.test(value))
    return 'Work here may still need saving or sharing.';
  if (/checking|cannot verify|could not verify|could not check|not measured/i.test(value))
    return 'Could not verify it was safe to remove.';
  if (/in use|using|running|activity|open thread/i.test(value)) return 'Still in use.';
  if (/changed|gone|no longer/i.test(value)) return 'It changed after the scan.';
  if (/protected|symlink|ignored file/i.test(value)) return 'May contain protected files.';
  if (/signal|refused|could not complete/i.test(value)) return 'The system could not finish this step.';
  return value;
}

let preview,
  enabled,
  runs,
  screen = 'closed',
  version = 0,
  selected = [],
  notice = '',
  activeRequest = false;
let savedOpen = null,
  trigger,
  returnTo,
  previousScroll = 0;
async function request(path, method = 'GET', body) {
  const response = await fetch(endpoint + path, {
    method,
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  const result = await response.json().catch(() => null);
  if (!response.ok || !result)
    throw Object.assign(Error(result?.error || 'Could not reach this machine.'), {
      status: response.status,
      run: result?.run,
    });
  return result;
}
function action(label, cmd, primary = false) {
  return `<button class="${primary ? 'space-primary' : 'space-secondary'}" data-do="${cmd}">${text(label)}</button>`;
}
function show(next, markup) {
  screen = next;
  sheet.querySelector('[data-do=back]').hidden = next !== 'confirm';
  page.innerHTML = markup;
  page.scrollTop = 0;
  if (sheet.open) page.focus({ preventScroll: true });
}
function free(amount, total, estimate = 0, before = null) {
  if (!Number.isFinite(amount)) return '';
  const now = Number.isFinite(total) && total > 0 ? Math.min(100, (100 * amount) / total) : null;
  const gain = now === null ? 0 : Math.min(100 - now, (100 * estimate) / total);
  const old = Number.isFinite(before) && total > 0 ? Math.max(0, 100 - (100 * before) / total) : null;
  return `<div class="space-capacity">
  ${now === null ? '' : `<div class="space-track" aria-hidden="true"><i style="width:${100 - now - gain}%${old == null ? '' : ';--previous-width:' + old + '%'}"></i>${gain ? `<b style="width:${gain}%"></b>` : ''}</div>`}
  <span>${bytes(amount)} free now</span>${now === null ? '' : `<span>${bytes(total)} total</span>`}</div>`;
}
function facts(item) {
  return `${item.lastUsed ? `<div>Last used ${text(date(item.lastUsed))}</div>` : ''}
  ${item.reason ? `<p>${text(reason(item.reason))}</p>` : ''}`;
}
function raw(item) {
  return `<div class="space-raw"><strong>${text(item.name)}</strong>${measured(item) || item.sizePending ? ' · ' + itemSize(item) : ''}
 ${facts(item)}
 ${item.why && !listOnly(item) ? `<p>${text(item.why)}</p>` : ''}</div>`;
}
function fold(label, list, key) {
  if (!list.length) return '';
  return `<details class="space-fold" data-key="${key}"><summary>${label}<span>${list.length}</span></summary>${list.join('')}</details>`;
}
function groups(items) {
  const grouped = new Map();
  for (const item of items) {
    const [icon, title, why] = describe(item);
    if (!grouped.has(title)) grouped.set(title, { icon, title, why, items: [] });
    grouped.get(title).items.push(item);
  }
  const weight = (group) => (group.items.some(measured) ? sum(group.items) : -1);
  return Array.from(grouped.values()).sort((a, b) => weight(b) - weight(a));
}
function age(time) {
  if (!Number.isFinite(time) || !Number.isFinite(preview.t)) return 'Age unknown';
  const hours = Math.max(0, Math.floor((preview.t - time) / 3600000));
  if (hours < 1) return 'Under 1 hour';
  const n = hours < 24 ? hours : Math.floor(hours / 24);
  return n + ' ' + (hours < 24 ? 'hour' : 'day') + (n === 1 ? '' : 's') + ' old';
}
function buildDetails(item) {
  if (!projectBuilds(item)) return raw(item);
  return [...item.members]
    .sort(bySize)
    .map(
      (member) =>
        `<div class="space-build"><span>${text(member.name)}</span><span>${age(member.lastUsed)}</span><b>${itemSize(member)}</b></div>`,
    )
    .join('');
}
function groupSize(items) {
  if (items.some(measured)) return bytes(sum(items));
  if (items.some((item) => item.sizePending)) return 'Size not measured';
  return items.length + ' found';
}
function cleanupRows(items) {
  return groups(items)
    .map(
      ({ icon, title, why, items }) => `<details class="space-group">
  <summary>${symbol(icon)}<span>${text(title)}</span><b>${groupSize(items)}</b><small>${why}</small></summary>
  ${items.sort(bySize).map(buildDetails).join('')}</details>`,
    )
    .join('');
}
// Image groups are navigation. Keep only actionable members and never
// count the disabled group itself among the blocked items.
function organize(items) {
  const safe = [],
    review = [],
    blocked = [],
    scratch = [];
  for (const item of items) {
    if (listOnly(item)) {
      scratch.push(...(item.members || []));
    } else if (eligible(item)) {
      safe.push(item);
    } else if (manual(item) && item.members?.length) {
      const members = [];
      for (const part of item.members) {
        if (!manual(part) || part.members?.length) continue;
        (part.eligible ? members : blocked).push(part);
      }
      if (members.length)
        review.push({
          ...item,
          members: members.sort(bySize),
          sizePending: item.sizePending || members.some((m) => m.sizePending),
          bytes: members.every(measured) ? sum(members) : null,
        });
    } else if (manual(item) && item.eligible) {
      review.push(item);
    } else if (!item.eligible) {
      blocked.push(item);
    }
  }
  const reasons = new Map();
  for (const item of blocked) {
    const group = blockedReason(item.reason);
    if (!reasons.has(group)) reasons.set(group, []);
    reasons.get(group).push(item);
  }
  return {
    safe,
    review: review.sort(bySize),
    blocked,
    scratch,
    reasons: [...reasons].sort((a, b) => b[1].length - a[1].length),
  };
}
function blockedReason(value) {
  if (/cannot|could not|not measured|unavailable|unknown/i.test(value)) return 'Could not be checked';
  if (/24 hours|recent/i.test(value)) return 'Used in the last day';
  if (/in use|using|running|open thread|busy/i.test(value)) return 'In use';
  if (/protected|symlink|ignored|synced/i.test(value)) return 'Protected files';
  if (/uncommitted|untracked|unpushed|open pull request/i.test(value)) return 'Work to keep';
  return 'Could not be checked';
}
function explanation([reason, items]) {
  const n = items.length;
  const caches = items.every((i) => i.tier === 1 && /cache|unused pnpm/i.test(i.name));
  const subject = n + ' ' + (caches ? 'cache' : 'item') + (n === 1 ? '' : 's');
  const verb = n === 1 ? ' is' : ' are';
  switch (reason) {
    case 'In use':
      return subject + verb + ' in use. Try again when ' + (caches ? 'builds' : 'tasks') + ' finish.';
    case 'Used in the last day':
      return subject + (n === 1 ? ' was' : ' were') + ' used in the last day. Check again tomorrow.';
    case 'Work to keep':
      return subject + ' may contain work you still need.';
    case 'Protected files':
      return subject + verb + ' protected to keep your files safe.';
    default:
      return subject + ' could not be checked safely. Try scanning again later.';
  }
}
function blockedRows(blocked, reasons) {
  const small = Number(preview.smallCacheCount) || 0;
  if (!blocked.length && !small) return '';
  const label = blocked.length ? blocked.length + ' in use or not checked' : 'Other folders';
  return `<details class="space-fold space-blocked" data-key="blocked"><summary>${label}</summary>
 ${reasons.map(([title, items], n) => fold(title, items.sort(bySize).map(raw), 'reason-' + n)).join('')}
 ${small ? `<p class="space-unlisted">${small} small folder${small === 1 ? '' : 's'} not listed</p>` : ''}</details>`;
}
function reviewRow(item) {
  const [icon, , why] = describe(item);
  const content = item.members?.length
    ? item.members.map(reviewRow).join('')
    : `<div class="space-raw"><p class="${icon === 'volume' ? 'space-warning' : ''}">${why}</p>${facts(item)}</div>
       <button class="space-secondary" data-review="${text(item.id)}">Review removal</button>`;
  return `<details class="space-group space-choice" data-key="${text(item.id)}">
   <summary>${symbol(icon)}<span>${text(item.name)}</span><b>${itemSize(item)}</b></summary>
   ${content}</details>`;
}
function reviewRows(items) {
  if (!items.length) return '';
  const limit = 10;
  const rest = items.slice(limit);
  const more = rest.length
    ? `<details class="space-more" data-key="more"><summary><span>Show ${rest.length} more</span><span>Show fewer</span></summary>${rest.map(reviewRow).join('')}</details>`
    : '';
  return `<details class="space-fold" data-key="review"><summary>Needs a look<span>${items.length}</span></summary>${items.slice(0, limit).map(reviewRow).join('')}${more}</details>`;
}
function history() {
  if (!runs) return '<p class="space-note">History unavailable.</p>';
  return fold(
    'History',
    runs.map(
      (r) =>
        `<div class="space-log"><span>${text(date(r.at))}</span><span>${r.dryRun ? 'Scan only' : r.source === 'auto' ? 'Automatic' : 'Manual'}</span><b>${r.dryRun ? 'No changes' : Number.isFinite(r.freedBytes) ? bytes(r.freedBytes) + ' back' : 'Not measured'}</b></div>`,
    ),
    'history',
  );
}
function options() {
  return `<div class="space-auto">
 <div><span id="space-auto-label">Do this by itself when space runs low</span>
 <button data-do="toggle" role="switch" aria-checked="${enabled === true}" aria-labelledby="space-auto-label" aria-describedby="space-auto-help" ${enabled == null ? 'disabled' : ''}><i></i></button></div>
 <p id="space-auto-help">${enabled == null ? 'Setting unavailable. ' : ''}Starts below 10% free and stops at 15%. Never removes old test builds or items in “Needs a look”.</p>
 <p class="space-setting" role="status"></p></div>${history()}`;
}
function headline(safe, review, reasons, size) {
  if (size >= primaryMinimum) return `<h3>You can free about<strong>${bytes(size)}</strong></h3>`;
  if (size) return `<p>You can free about ${bytes(size)}</p>`;
  if (safe.length) return '<p>Items ready for cleanup</p>';
  if (reasons.length) {
    const title = review.length ? 'Some items need a look' : 'Nothing can go right now';
    return `<h3>${title}</h3><p>${explanation(reasons[0])}</p>`;
  }
  return review.length
    ? ''
    : '<h3>Nothing to clean</h3><p>No unused files or finished tasks qualify.</p>';
}
function ready() {
  const { safe, review, blocked, reasons, scratch } = organize(preview.items);
  const size = sum(safe);
  const prominent = size >= primaryMinimum;
  const leadReview = !prominent && review.length > 0;
  const choices = reviewRows(review);
  show(
    'ready',
    `<div class="space-hero">
    <div class="space-kicker">${text(preview.machine)}</div>
    ${headline(safe, review, reasons, size)}
    ${free(preview.freeBytes, preview.totalBytes, prominent ? size : 0)}
    ${prominent ? action('Free ' + bytes(size), 'free', true) : ''}
  </div>
  ${notice ? `<p class="space-note" role="status">${text(notice)}</p>` : ''}
  ${leadReview ? choices : ''}
  ${safe.length ? `<div class="space-list">${cleanupRows(safe)}</div>` : ''}
  ${safe.length && !prominent ? action(size ? 'Review ' + bytes(size) : 'Review cleanup', 'free') : ''}
  ${leadReview ? '' : choices}
  ${fold('Finished temporary work', scratch.map(raw), 'scratch')}
  ${blockedRows(blocked, reasons)}
  ${options()}`,
  );
  for (const d of page.querySelectorAll('details[data-key]'))
    d.open = savedOpen ? savedOpen.includes(d.dataset.key) : leadReview && d.dataset.key === 'review';
}
function confirm(items) {
  if (screen === 'ready') {
    previousScroll = page.scrollTop;
    savedOpen = Array.from(page.querySelectorAll('details[open][data-key]'), (d) => d.dataset.key);
  }
  selected = items;
  const item = items[0],
    separate = manual(item),
    size = sum(items);
  const heading = separate
    ? 'Permanently remove this item?'
    : size
      ? 'Free about ' + bytes(size) + '?'
      : 'Clean up these items?';
  const helpers = items.filter((i) => i.name.includes('(PID ')).length;
  const change =
    helpers === items.length
      ? 'Stop only the leftover helpers below.'
      : helpers
        ? 'Remove listed files and stop leftover helpers.'
        : 'Remove only the files below.';
  const description = separate
    ? describe(item)[2]
    : change + ' Unsaved work, active tasks and sign-ins stay untouched.';
  show(
    'confirm',
    `<div class="space-hero"><div class="space-kicker">${text(preview.machine)}</div>
 <h3>${heading}</h3><p class="${separate ? 'space-warn' : ''}">${description}</p>
 ${notice ? `<p class="space-note">${text(notice)}</p>` : ''}</div>
 ${separate ? `<div class="space-raw"><strong>${text(item.name)}</strong>${measured(item) ? ' · about ' + itemSize(item) : item.sizePending ? ' · Size not measured' : ''}</div>` : cleanupRows(items)}
 <footer>${action('Cancel', 'back')}${action(separate ? 'Remove permanently' : size ? 'Free ' + bytes(size) : 'Confirm cleanup', 'run', true)}</footer>`,
  );
}
function cancelConfirm() {
  notice = '';
  ready();
  page.scrollTop = previousScroll;
  const choice = Array.from(page.querySelectorAll('[data-review]')).find(
    (b) => b.dataset.review === selected[0]?.id,
  );
  (choice || page.querySelector('[data-do=free]'))?.focus({ preventScroll: true });
}
function result(run, unsaved = false) {
  const rows = run.items || [];
  const byId = new Map(selected.map((i) => [i.id, i]));
  const output = rows
    .map((r) => {
      const i = byId.get(r.id);
      const skipped = r.status === 'skipped';
      const status =
        { skipped: 'Skipped', removed: 'Removed', stopped: 'Stopped', wouldRemove: 'No change' }[
          r.status
        ] || 'No change';
      return `<div class="space-outcome ${skipped ? 'skip' : ''}">${symbol(skipped ? 'skip' : 'check')}<span>${text(i ? itemLabel(i) : r.name)}</span><b>${status}</b>${skipped ? `<small>${text(reason(r.reason))}</small>` : ''}</div>`;
    })
    .join('');
  if (!unsaved) runs = [run, ...(runs || []).filter((r) => r.id !== run.id)];
  show(
    'done',
    `<div class="space-hero"><div class="space-kicker">${text(preview.machine)}</div>
   <h3 role="status">${Number.isFinite(run.freedBytes) ? `<strong>${bytes(run.freedBytes)} back</strong>` : 'Cleanup finished'}</h3>
   ${Number.isFinite(run.freeAfter) ? free(run.freeAfter, preview.totalBytes, 0, run.freeBefore) : '<p>Free space could not be measured.</p>'}
   ${unsaved ? '<p>Could not save this run in History.</p>' : ''}</div>
   ${output}${action('Done', 'close', true)}${history()}`,
  );
  document.dispatchEvent(new Event('space-cleaned'));
}
function fail(error, afterRun = false) {
  const signed = error.status === 401 || (error.status === 403 && !/demo/i.test(error.message));
  const unavailable = [404, 405, 501].includes(error.status) || /demo|unsupported/i.test(error.message);
  const busy = error.status === 409 && /progress|busy/i.test(error.message);
  const title = signed
    ? 'Sign in to continue'
    : unavailable
      ? 'Cleanup unavailable'
      : busy
        ? 'Cleanup in progress'
        : afterRun
          ? 'Check the result'
          : 'Cannot scan this machine';
  const note = signed
    ? 'Open this page in the owner’s browser.'
    : unavailable
      ? 'This machine does not support cleanup.'
      : busy
        ? 'Another cleanup is running. Wait for it to finish, then scan again.'
        : afterRun
          ? 'The connection ended before the result arrived. Check History before trying again.'
          : 'Check the connection and try again.';
  show(
    'error',
    `<div class="space-hero"><h3>${title}</h3><p role="alert">${note}</p></div>
 ${signed ? `<a class="space-primary" href="/login?next=${encodeURIComponent('/' + location.hash)}">Sign in</a>` : unavailable ? action('Close', 'close') : action('Scan again', 'scan', true)}`,
  );
}
async function scan(keep = false) {
  const turn = ++version;
  const previous = keep ? selected : [];
  if (!keep) {
    notice = '';
    savedOpen = null;
    selected = [];
  }
  show(
    'scan',
    `<div class="space-hero"><h3 role="status">Checking storage…</h3><p>Looking for unused files and finished tasks. This can take up to 15 seconds.</p><div class="space-scan"></div></div>`,
  );
  try {
    const [p, setting, history] = await Promise.all([
      request('preview'),
      request('auto').catch(() => null),
      request('history').catch(() => null),
    ]);
    if (turn !== version) return;
    preview = p;
    enabled = setting?.enabled;
    runs = history?.runs;
    if (!p.id || !Array.isArray(p.items) || !Number.isFinite(p.expiresAt))
      throw Error('Invalid preview');
    if (previous.length) {
      const { safe, review } = organize(p.items);
      const candidates = new Map([...safe, ...reviewTargets(review)].map((i) => [i.id, i]));
      const refreshed = previous
        .map((i) => candidates.get(i.id))
        .filter((item, index) => item?.tier === previous[index].tier);
      if (refreshed.length) {
        notice = 'Storage was scanned again. Check what’s still available before continuing.';
        confirm(refreshed);
        return;
      }
      notice = 'The previous selection is no longer available. Nothing was removed.';
    }
    ready();
  } catch (error) {
    if (turn === version) fail(error);
  }
}
async function run() {
  if (screen !== 'confirm' || !selected.length || activeRequest) return;
  if (Date.now() >= preview.expiresAt) return scan(true);
  const separate = manual(selected[0]);
  if (separate ? selected.length !== 1 || !selected[0].eligible : !selected.every(eligible)) return;
  const body = { previewId: preview.id, itemIds: selected.map((i) => i.id) };
  if (separate) body.confirmId = body.itemIds[0];
  activeRequest = true;
  show(
    'working',
    `<div class="space-hero"><h3 role="status">Freeing up space…</h3>
 <p>Checking each item again before removal.</p>${free(preview.freeBytes, preview.totalBytes, sum(selected))}</div>
 ${selected.map((i) => `<div class="space-outcome"><i class="space-spinner"></i><span>${text(itemLabel(i))}</span><b>Pending</b></div>`).join('')}`,
  );
  try {
    const response = await request('run', 'POST', body);
    result(response);
  } catch (error) {
    if (error.run) result(error.run, true);
    else if (error.status === 409 && !/progress|busy/i.test(error.message)) await scan(true);
    else {
      if (error.status !== 409) selected = [];
      fail(error, true);
    }
  } finally {
    activeRequest = false;
  }
}

async function toggle(button) {
  if (screen !== 'ready' || enabled == null || activeRequest) return;
  const output = page.querySelector('.space-setting');
  activeRequest = true;
  button.disabled = true;
  try {
    const result = await request('auto', 'PUT', { enabled: !enabled });
    enabled = result.enabled;
    button.setAttribute('aria-checked', String(enabled));
    output.textContent = enabled ? 'Automatic cleanup is on.' : 'Automatic cleanup is off.';
  } catch (error) {
    if (error.status === 401 || error.status === 403) fail(error);
    else
      output.textContent =
        error.status === 409
          ? 'A cleanup is running. Try again when it finishes.'
          : 'Setting unchanged. Check the connection and retry.';
  } finally {
    button.disabled = false;
    activeRequest = false;
  }
}
function open(origin) {
  trigger = origin;
  returnTo = trigger.closest('.orbit-name')
    ? '#mind-labels .orbit-name[data-key="machine:local"]'
    : null;
  if (!sheet.open) sheet.showModal();
  if (!activeRequest && screen !== 'done') scan();
}
sheet.addEventListener('close', () => {
  if (!activeRequest) {
    ++version;
    screen = 'closed';
  }
  if (trigger?.isConnected) trigger.focus({ preventScroll: true });
  else if (returnTo) {
    const row = document.querySelector(returnTo);
    (row?.querySelector('[data-free-space]') || row?.querySelector('.orbit-title'))?.focus({
      preventScroll: true,
    });
  }
});
sheet.addEventListener('click', (e) => {
  const button = e.target.closest('button');
  if (button?.dataset.do === 'close' || e.target === sheet) {
    sheet.close();
    return;
  }
  if (!button || activeRequest) return;
  const cmd = button.dataset.do;
  if (cmd === 'back') return cancelConfirm();
  if (cmd === 'scan') return scan(selected.length > 0);
  if (cmd === 'toggle') return toggle(button);
  if (cmd === 'run') return run();
  if (screen !== 'ready') return;
  if (cmd === 'free') return confirm(preview.items.filter(eligible));
  if (button.dataset.review) {
    const item = reviewTargets(organize(preview.items).review).find(
      (i) => i.id === button.dataset.review,
    );
    if (item && item.eligible && manual(item) && !item.members?.length) confirm([item]);
  }
});
sheet.addEventListener('cancel', (e) => {
  if (screen === 'confirm') {
    e.preventDefault();
    cancelConfirm();
  }
});
document.addEventListener('click', (e) => {
  const origin = e.target.closest('[data-free-space]');
  if (origin) open(origin);
});
addEventListener('hashchange', () => {
  if (sheet.open) sheet.close();
});
