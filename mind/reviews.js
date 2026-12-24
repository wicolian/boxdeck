import { reviewerForm, exception, receipt } from './review-options.js'
import { showThread } from './views-mind.js'

const root = document.getElementById('reviews-view')
const base = '/api/mind/reviews'
const sheet = document.createElement('dialog')
sheet.className = 'bd-sheet review-sheet'
sheet.setAttribute('aria-labelledby', 'review-name')
document.body.append(sheet)
const groups = [
  ['needsYou', 'Needs you'], ['reviewing', 'Reviewing now'],
  ['waiting', 'Waiting'], ['done', 'Done today'], ['skipped', 'Skipped']
]
const verdicts = { approved: 'Approved', changesRequested: 'Changes requested', commented: 'Commented', failed: 'Review failed' }
const icons = {
  needsYou: 'M12 7v6m0 4v.2M12 2a10 10 0 1 0 0 20 10 10 0 1 0 0-20',
  reviewing: 'M12 2a10 10 0 1 0 10 10M12 6v6l4 2M16 3l.1.1M20 6l.1.1',
  waiting: 'M12 6v6l4 2M12 2a10 10 0 1 0 0 20 10 10 0 1 0 0-20',
  done: 'M5 12l4 4L19 6',
  skipped: 'M5 6l9 6-9 6zM19 6v12',
  close: 'M5 5l14 14M5 19L19 5', ahead: 'M9 5l7 7-7 7',
  external: 'M7 17 18 6M7 6h11v11', refresh: 'M20 11a8 8 0 1 0-1 5M20 5v6h-6',
  up: 'm6 14 6-6 6 6', down: 'm6 10 6 6 6-6'
}
const icon = name => `<svg class="nav-icon" aria-hidden="true" viewBox="0 0 24 24"><path d="${icons[name]}"/></svg>`
const badges = [...document.querySelectorAll('[data-nav="reviews"],[data-group="reviews"]')].map(link => {
  const count = document.createElement('span')
  count.className = 'review-count'
  count.hidden = true
  link.append(count)
  return count
})

root.innerHTML = `
  <header class="review-heading">
    <h1 tabindex="-1">Reviews</h1>
    <button class="bd-button" data-refresh aria-label="Refresh reviews" title="Refresh reviews">${icon('refresh')}</button>
  </header>
  <div class="review-tools" hidden>
    <button class="bd-button" data-automatic aria-pressed="true"></button>
    <button class="bd-button" data-settings>Reviewer settings</button>
    <button class="bd-button" data-add>Add PR</button>
  </div>
  <div class="review-notice" role="status"></div>
  <div class="review-list" aria-label="Reviews"><p class="bd-loading">Checking reviews…</p></div>`
const tools = root.querySelector('.review-tools')
const automatic = tools.querySelector('[data-automatic]')
const list = root.querySelector('.review-list')
const heading = root.querySelector('h1')
const refresh = root.querySelector('[data-refresh]')
const notice = root.querySelector('.review-notice')
let data, loading, rendered, busy = false, selected, order, message = '', offline = false
const visible = () => !root.hidden && !document.hidden
const stamp = ms => new Date(ms).toLocaleString(undefined, {
  month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit'
})
function duration(ms) {
  if (!ms) return ''
  const mins = Math.floor(Math.max(0, Date.now() - ms) / 60000)
  if (mins < 1) return 'Just now'
  if (mins < 60) return mins + ' min'
  return Math.floor(mins / 60) + ' hr'
}
function status(row) {
  if (row.state === 'reviewing') return 'In progress'
  if (row.plan?.hold && row.state === 'waiting') return 'On hold'
  if (row.state === 'waiting') return row.priority ? 'Next in line' : 'Queued'
  if (row.state === 'skipped') return 'Skipped'
  if (row.reason === 'stopped') return 'Stopped'
  if (row.reason === 'approve') return 'Ready to approve'
  if (row.prState === 'closed') return 'Closed'
  return verdicts[row.verdict] || (row.prState === 'merged' ? 'Merged' : row.state === 'needsYou' ? 'Decision needed' : 'Reviewed')
}
function byline(row) {
  const who = row.requestedBy ? '@' + esc(row.requestedBy) : row.author ? 'By @' + esc(row.author) : 'Requester unknown'
  return `${who}<span aria-hidden="true">/</span>${esc(row.repo)} #${esc(row.number)}`
}
function listTitle(title) {
  if (!title) return 'Untitled pull request'
  // Keep ordinary headings such as “Search: …” and the original detail title.
  const prefix = /^(?:[a-z][\w-]*\([^()]+\)|feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)!?:\s+/i
  const subject = title.trim().replace(prefix, '') || title
  return subject.replace(/^\p{Ll}/u, letter => letter.toUpperCase())
}
function reviewRow(row) {
  const hint = row.state === 'waiting' ? row.reason : row.state === 'needsYou' || row.verdict === 'changesRequested' ? row.sentence : ''
  const action = row.state === 'needsYou' ? 'Review' : ''
  return `<button class="bd-row review-row" data-row="${esc(row.id)}" aria-haspopup="dialog">
    <span class="review-icon">${icon(row.state)}</span>
    <span class="review-copy">
      <strong>${esc(listTitle(row.title))}</strong>
      <span class="review-by">${byline(row)}</span>
      ${exception(row) ? `<span class="review-custom">${esc(exception(row))}</span>` : ''}
      ${hint ? `<span class="review-hint">${esc(hint)}</span>` : ''}
    </span>
    <span class="review-verdict">${esc(status(row))}${row.since ? `<time title="${stamp(row.since)}">${duration(row.since)}</time>` : ''}</span>
    <span class="review-go">${action}${icon('ahead')}</span>
  </button>`
}

function render() {
  const n = data?.needsYou
  for (const count of badges) {
    count.hidden = !n
    count.textContent = n ? String(n) : ''
    count.parentElement.setAttribute('aria-label', n ? `Reviews, ${n} ${n === 1 ? 'needs' : 'need'} your attention` : 'Reviews')
  }
  if (!visible()) return
  tools.hidden = typeof data?.automatic !== 'boolean'
  for (const b of tools.querySelectorAll('button')) b.disabled = offline || data?.stale || busy
  automatic.textContent = data?.automatic ? 'Automatic on' : 'Automatic off'
  automatic.setAttribute('aria-pressed', String(Boolean(data?.automatic)))
  const warnings = []
  if (data?.reviewerRunning === false) warnings.push('The reviewer is off.')
  if (offline || data?.stale) {
    warnings.push((offline ? 'Boxdeck is offline.' : 'GitHub is unavailable.') +
      (data?.checkedAt ? ' Last checked ' + stamp(data.checkedAt) + '. Actions are paused.' : ''))
  }
  notice.classList.toggle('review-success', !warnings.length && !offline)
  notice.textContent = [...warnings, message].filter(Boolean).join(' ')
  heading.textContent = !data?.enabled || n == null ? 'Reviews' :
    n === 1 ? '1 review needs you' : n ? `${n} reviews need you` : 'Nothing needs you'
  const rows = data?.reviews || []
  if (!rows.length) {
    const empty = !data && !offline ? 'Checking reviews…' :
      data && !data.enabled ? 'Reviews are off. Connect the reviewer in the server configuration.' :
      offline || data?.stale ? 'Refresh when the connection is back.' :
      'New requests and reviews finished today will appear here.'
    rendered = null
    list.innerHTML = `<p class="bd-empty">${empty}</p>`
    return
  }
  const expanded = list.querySelector('details')?.open
  const focus = document.activeElement
  const html = groups.map(([state, title]) => {
    const subset = rows.filter(row => row.state === state)
    if (!subset.length) return ''
    const content = subset.map(reviewRow).join('')
    if (state === 'skipped') return `<details class="review-group" data-kind="skipped" ${expanded ? 'open' : ''}>
      <summary>Skipped (${subset.length})</summary>${content}</details>`
    return `<section class="review-group" data-kind="${state}" aria-label="${title}">
      ${state === 'needsYou' ? '' : `<h2>${title}</h2>`}${content}</section>`
  }).join('')
  if (html === rendered) return
  list.innerHTML = html
  rendered = html
  if (focus?.dataset.row) rowButton(focus.dataset.row)?.focus({ preventScroll: true })
  else if (focus?.tagName === 'SUMMARY') list.querySelector('summary')?.focus({ preventScroll: true })
}
const rowButton = id => [...list.querySelectorAll('[data-row]')].find(el => el.dataset.row === id)
async function update() {
  if (loading) return loading
  refresh.disabled = true
  loading = (async () => {
    try {
      data = await getJSON(base)
      offline = false
    } catch {
      offline = true
    } finally {
      render()
      refresh.disabled = false
      loading = null
    }
  })()
  return loading
}

function frame(title, body) {
  sheet.innerHTML = `<header><h2 id="review-name" tabindex="-1">${esc(title)}</h2>
    <button class="bd-button" data-close aria-label="Close review">${icon('close')}</button></header>
    ${body}<p class="review-notice" role="status"></p>`
  if (!sheet.open) sheet.showModal()
  sheet.scrollTop = 0
  sheet.querySelector('h2').focus({ preventScroll: true })
}
function can(action) {
  return !offline && !data.stale && selected.actions.includes(action)
}
function detail(row) {
  selected = row
  const choices = [], position = []
  const waitingForStart = row.state === 'waiting' && can('start')
  const add = (action, label, primary = false) => {
    if (!can(action)) return
    const section = row.plan && ['next', 'hold', 'release', 'order', 'skip'].includes(action) && row.state === 'waiting' ? position : choices
    section.push(`<button class="bd-button ${primary ? 'primary' : ''}" data-action="${action}">${label}</button>`)
  }
  add('message', 'Message reviewer', true)
  add('restart', 'Restart…')
  add('stop', 'Stop…')
  add('start', row.state === 'waiting' ? 'Start review…' : 'Review again…', waitingForStart || !can('approve'))
  add('edit', 'Review options')
  add('hold', 'Hold')
  add('release', 'Release hold')
  add('approve', 'Approve…', !waitingForStart)
  if (!row.plan?.hold) add('next', 'Review next')
  const waiting = data.reviews.filter(r => r.actions.includes('order'))
  if (waiting.length > 1 && waiting.length <= 35) add('order', 'Reorder queue')
  add('skip', 'Skip')
  add('resume', 'Resume', true)
  if ((offline || data.stale) && row.approvalEligible)
    choices.push('<button class="bd-button" disabled>Approve</button><span>Refresh after reconnecting to approve.</span>')
  const findings = (row.findings || []).map(f => `
    <details class="review-finding">
      <summary><b>${esc(f.severity || '#' + f.number)}</b><span>${esc(f.file || f.text.split('\n')[0])}</span>${icon('down')}</summary>
      <p>${esc(f.text)}</p>
    </details>`).join('')
  const links = []
  if (row.threadId) links.push('<button class="bd-button" data-thread-link>Open review thread</button>')
  if (row.url?.startsWith('https://')) links.push(`<a class="bd-button" target="_blank" rel="noopener noreferrer" href="${esc(row.url)}">Open on GitHub ${icon('external')}</a>`)
  frame(row.title || 'Pull request', `
    <p class="review-by">${byline(row)}</p>
    <h3>${esc(status(row))}</h3>
    <p>${esc((row.state === 'waiting' ? row.reason : row.sentence || row.reason) || (row.state === 'reviewing' ? 'The reviewer is checking this version.' : 'No review summary yet.'))}</p>
    ${row.state === 'waiting' && exception(row) ? `<p class="review-custom">${esc(exception(row))}</p>` : ''}
    ${receipt(row)}
    ${findings ? '<h3>Findings</h3>' + findings : ''}
    <dl>${row.author && row.author !== row.requestedBy ? `<dt>Author</dt><dd>${esc(row.author)}</dd>` : ''}
    ${row.round ? `<dt>Round</dt><dd>${row.round}</dd>` : ''}
    ${row.since ? `<dt>Since</dt><dd>${stamp(row.since)}</dd>` : ''}
    ${row.head ? `<dt>Commit</dt><dd><code>${esc(row.head.slice(0, 10))}</code></dd>` : ''}
    </dl>
    <div class="review-links">${links.join('')}</div>
    ${position.length ? `<details class="review-position"><summary>Queue position and holds</summary>
      <div>${position.join('')}</div></details>` : ''}
    ${choices.length ? `<footer>${choices.join('')}</footer>` : ''}`)
}
function approval() {
  if (!can('approve') || !selected.head) return
  frame('Approve this version?', `
    <p><strong>${esc(selected.title || 'Pull request')}</strong></p>
    <p class="review-by">${byline(selected)}</p>
    <code>${esc(selected.head)}</code>
    <p>${selected.headPushedAt ? 'Pushed ' + stamp(selected.headPushedAt) : 'Push time unavailable'}</p>
    <form>
      <label for="review-note">Approval message</label>
      <textarea class="bd-field" id="review-note" rows="3" maxlength="1500" required>Approved for this version.</textarea>
      <footer><button class="bd-button" type="button" data-back>Back</button>
      <button type="submit" class="bd-button primary">Approve this version</button></footer>
    </form>`)
  const input = sheet.querySelector('textarea')
  input.oninput = () => { sheet.querySelector('[type=submit]').disabled = !input.value.trim() }
  sheet.querySelector('form').onsubmit = e => {
    e.preventDefault()
    if (input.value.trim()) submit('approve', { confirm: true, head: selected.head, note: input.value.trim() })
  }
}
function reorder() {
  frame('Review order', `<p>First in the list goes first when dependencies allow. Saving clears “Review next”.</p>
    ${order.map((r, i) => `<div class="review-order">
      <span>${esc(r.title || r.repo)}</span>
      ${[-1, 1].map(move => `<button class="bd-button" data-index="${i}" data-move="${move}" aria-label="Move ${esc(r.title || r.repo)} ${move < 0 ? 'up' : 'down'}" ${order[i + move] ? '' : 'disabled'}>${icon(move < 0 ? 'up' : 'down')}</button>`).join('')}
    </div>`).join('')}
    <footer><button class="bd-button" data-back>Back</button><button class="bd-button primary" data-save>Save order</button></footer>`)
}
const load = (query = '') => getJSON(base + '/settings?search=' + encodeURIComponent(query))
async function options(action) {
  const row = action === 'settings' ? null : selected
  frame(row ? 'Review options' : 'Reviewer settings', '<p>Checking available models…</p>')
  const title = sheet.querySelector('h2')
  try {
    const catalog = await load()
    // T3 returns a short catalog first. Look up a saved model outside that list by name.
    const chosen = row?.plan?.override?.model ? row.plan.override : catalog.repos[row?.repo] || catalog.defaults
    if (catalog.models && !catalog.models.some(m => m.provider === chosen.provider && m.model === chosen.model)) {
      const extra = (await load(chosen.model)).models || []
      for (const m of extra) if (!catalog.models.some(x => x.provider === m.provider && x.model === m.model)) catalog.models.push(m)
    }
    if (sheet.open && title.isConnected) reviewerForm({ sheet, frame, row, action, catalog, rows: data.reviews, send: submit, load })
  } catch {
    if (title.isConnected) sheet.querySelector('p').textContent = 'Could not load settings. Refresh reviews and try again.'
  }
}
function promptAction(action) {
  const add = action === 'add'
  const stop = action === 'stop'
  const title = add ? 'Add a pull request' : stop ? 'Stop this review?' : 'Message reviewer'
  frame(title, `<form class="review-form">
    ${add ? `<label>GitHub pull request link<input type="url" class="bd-field" name="url" maxlength="1000" required></label>
      <small>Use an open PR from your organization. ${data.automatic ? 'The reviewer will start it automatically.' : 'You choose when it starts.'}</small>` :
    `<p><strong>${esc(selected.title || selected.repo)}</strong></p>
      ${stop ? '<p>This draft will be discarded without posting to GitHub. The review will stay on hold until you start it.</p>' :
      '<label>Private message<textarea class="bd-field" name="note" rows="4" maxlength="2000" required></textarea></label><small>Sent to the running reviewer for this round only.</small>'}`}
    <footer><button type="button" class="bd-button" ${add ? 'data-close' : 'data-back'}>${stop ? 'Keep reviewing' : 'Cancel'}</button>
    <button class="bd-button primary" type="submit">${add ? 'Add to queue' : stop ? 'Stop review' : 'Send message'}</button></footer>
  </form>`)
  const form = sheet.querySelector('form')
  form.oninput = () => { sheet.querySelector('.review-notice').textContent = '' }
  form.onsubmit = e => {
    e.preventDefault()
    submit(action, add ? { url: form.elements.url.value.trim() } : stop ? { confirm: true } : { note: form.elements.note.value.trim() })
  }
}
tools.querySelector('[data-settings]').onclick = () => options('settings')
tools.querySelector('[data-add]').onclick = () => promptAction('add')
automatic.onclick = () => submit('automatic', { automatic: !data.automatic })

async function submit(action, body = {}) {
  const queue = ['add', 'settings', 'automatic'].includes(action)
  if (busy || offline || data.stale || (!queue && !can(action))) return
  if (['message', 'restart', 'stop'].includes(action)) {
    body.runId = selected.used.runId
    body.threadId = selected.used.threadId
  }
  busy = true
  const route = queue || action === 'order' ? action : encodeURIComponent(selected.id) + '/' + action
  const status = sheet.open ? sheet.querySelector('.review-notice') : notice
  const controls = [...(sheet.open ? sheet : tools).querySelectorAll('button:enabled,textarea:enabled,select:enabled,input:enabled')]
  status.textContent = action === 'approve' ? 'Checking the commit…' : 'Saving…'
  for (const el of controls) el.disabled = true
  try {
    const response = await fetch(base + '/' + route, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
    })
    const result = await response.json()
    if (!response.ok || !result.ok) throw new Error(result.error || 'Check the review before trying again.')
    message = result.warning || ({
      add: 'PR added to the queue.', settings: 'Reviewer settings saved.', edit: 'Review options saved.',
      automatic: body.automatic ? 'Reviews start automatically.' : 'You start new reviews. Active reviews continue.',
      start: 'Review queued.', hold: 'Review on hold.', release: 'Hold released.',
      stop: 'Stop requested. Posting is blocked.', restart: 'Stop requested. The new review is queued.',
      message: 'Message sent to the reviewer.', approve: 'Approval recorded.', skip: 'Review skipped.', resume: 'Review resumed.', next: 'This review is next.', order: 'Review order saved.' })[action]
    sheet.close()
  } catch (error) {
    status.textContent = error instanceof TypeError || error instanceof SyntaxError
      ? 'Could not verify the result. Check GitHub and refresh before trying again.' : error.message
    if (!sheet.open) message = status.textContent
    for (const el of controls) el.disabled = false
    status.scrollIntoView({ block: 'nearest' })
  } finally {
    if (loading) await loading
    busy = false
    await update()
  }
}
sheet.addEventListener('cancel', e => { if (busy) e.preventDefault() })
sheet.addEventListener('click', e => {
  if (busy) return
  const button = e.target.closest('button')
  if (button?.hasAttribute('data-close')) return sheet.close()
  if (e.target === sheet) {
    const bounds = sheet.getBoundingClientRect()
    if (e.clientX < bounds.left || e.clientX > bounds.right || e.clientY < bounds.top || e.clientY > bounds.bottom) sheet.close()
    return
  }
  if (!button || button.disabled) return
  if (button.hasAttribute('data-thread-link')) {
    sheet.close()
    return showThread(selected.threadId)
  }
  if (button.hasAttribute('data-back')) return detail(selected)
  const { action, index, move } = button.dataset
  if (['start', 'edit', 'restart'].includes(action)) return options(action)
  if (['message', 'stop'].includes(action)) return promptAction(action)
  if (action === 'approve') return approval()
  if (action === 'order') {
    order = data.reviews.filter(r => r.actions.includes('order'))
    return reorder()
  }
  if (move) {
    const i = Number(index), j = i + Number(move)
    order.splice(j, 0, ...order.splice(i, 1))
    reorder()
    const next = sheet.querySelector(`[data-index="${j}"][data-move="${move}"]:enabled`) || sheet.querySelector(`[data-index="${j}"]:enabled`)
    next?.focus()
    return
  }
  if (button.hasAttribute('data-save')) return submit('order', { ids: order.map(r => r.id) })
  if (action) submit(action)
})
list.onclick = e => {
  const id = e.target.closest('[data-row]')?.dataset.row
  if (!id) return
  const row = data.reviews.find(r => r.id === id)
  if (row) detail(row)
}
refresh.onclick = () => { message = ''; update() }
function route() {
  if (sheet.open && !visible()) sheet.close()
  if (visible()) {
    message = ''
    render()
    update()
  }
}
window.addEventListener('hashchange', route)
document.addEventListener('visibilitychange', () => { if (!document.hidden) update() })
setInterval(() => { if (!document.hidden && !sheet.open) update() }, 30000)
update()
