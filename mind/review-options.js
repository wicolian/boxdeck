// The queue and each review share the same account, model and effort picker.
const depths = { quick: 'Quick', deep: 'Deep', local: 'Run it locally' }
const option = (key, label) => `<option value="${esc(key)}">${esc(label)}</option>`
const caption = m => [m.label || m.model, m.account || m.provider].join(' / ')
const match = (a, b) => a.provider === b.provider && a.model === b.model
const same = (a, b) => match(a, b) && a.effort === b.effort

export function exception(row) {
  const changes = row.changes
  if (!changes) return ''
  const model = [changes.model, changes.provider].filter(Boolean).join(' / ')
  return [model, changes.effort && changes.effort + ' effort', depths[changes.depth]?.toLowerCase(), changes.note && 'your note'].filter(Boolean).join(', ')
}

export function receipt(row) {
  const s = row.used?.settings
  if (!s) return ''
  const facts = [s.model, s.provider, s.effort, depths[s.depth]].filter(Boolean)
  return `<details class="review-receipt">
    <summary>${row.state === 'reviewing' ? 'Reviewing with' : 'Reviewed with'} ${esc(s.model)}</summary>
    <p>${esc(facts.join(' / '))}</p>
    ${s.note ? `<h3>Private context</h3><p>${s.note.replaceAll('&', '&amp;').replaceAll('<', '&lt;')}</p>` : ''}
  </details>`
}

export function reviewerForm({ sheet, frame, action, row, rows, catalog, send, load }) {
  const global = action === 'settings'
  const restart = action === 'restart'
  const again = row && row.state !== 'waiting'
  const submit = global ? 'Save settings' : restart ? 'Stop and restart' : action === 'edit' ? 'Save changes' : again ? 'Review again' : 'Start review'
  const title = global ? 'Reviewer settings' : restart ? 'Restart this review?' : action === 'edit' ? 'Review options' : again ? 'Review again' : 'Start review'
  const repos = [...new Set([...Object.keys(catalog.repos), ...rows.map(r => r.repo)])].sort()
  frame(title, `<form class="review-form">
    ${global ? `<label>Apply to<select name="scope" class="bd-field">
      <option value="">All repositories</option>${repos.map(x => option(x, x)).join('')}
      <option value="+">Another repository…</option>
    </select></label>
    <label hidden>Repository name<input class="bd-field" name="repo" maxlength="100" pattern="[A-Za-z0-9][A-Za-z0-9_.\\-]{0,99}"></label>` :
    `<p><strong>${esc(row.title || row.repo)}</strong><br>${esc(row.repo)} #${row.number}</p>
    ${restart ? '<p class="review-impact">The current draft will be discarded without posting. A new review will start when a slot opens.</p>' : ''}
    ${again && !restart && row.verdict ? '<p>If this commit already has your review, the new assessment stays private.</p>' : ''}`}
    <label>Model and account<select class="bd-field" name="model"></select></label>
    <details class="review-search"><summary>Find another model</summary>
      <div><input class="bd-field" aria-label="Model name" name="query" maxlength="120">
      <button type="button" class="bd-button" data-search>Find</button></div>
      <small role="status"></small>
    </details>
    <div class="review-pair">
      <label>Effort<select class="bd-field" name="effort"></select></label>
      <label>Depth<select class="bd-field" name="depth">
        ${option('', global ? 'Automatic' : 'Use default')}${Object.entries(depths).map(([k, v]) => option(k, v)).join('')}
      </select></label>
    </div>
    <label>${global ? 'Standing note' : 'Extra context'}<textarea class="bd-field" rows="3" maxlength="2000" name="note" placeholder="Add a focus or link (optional)"></textarea></label>
    <small data-help></small>
    <footer>
      ${global ? '' : '<button class="bd-button" type="button" data-back>Back</button>'}
      <button class="bd-button" type="button" data-clear>Use default</button>
      <button class="bd-button primary" type="submit">${submit}</button>
    </footer>
  </form>`)
  const form = sheet.querySelector('form')
  const { scope, repo, model, effort, depth, note, query } = form.elements
  const clear = form.querySelector('[data-clear]')
  const help = form.querySelector('[data-help]')
  const save = form.querySelector('[type=submit]')
  const models = catalog.models || []
  const base = catalog.repos[row?.repo] || catalog.defaults
  const repoSettings = () => {
    const key = scopeRepo()
    return catalog.repos[key] || (key ? { ...catalog.defaults, note: '' } : catalog.defaults)
  }
  const inherit = () => !global && model.value === ''
  const current = () => inherit() ? models.find(x => match(x, base)) : models[model.value]
  const scopeRepo = () => scope.value === '+' ? repo.value.trim() : scope.value
  function updateEffort(value) {
    const m = current()
    const values = m?.efforts || []
    const selected = inherit() ? base.effort : value
    const lost = selected && !values.includes(selected)
    effort.innerHTML = (lost ? option('-', selected + ' (unavailable)') : '') +
      (values.length ? values.map(x => option(x, x)).join('') : option('', 'Automatic'))
    effort.disabled = !values.length
    if (lost) effort.value = '-'
    else if (values.includes(selected)) effort.value = selected
    else if (values.includes(m?.default)) effort.value = m.default
    effort.onchange = () => updateHelp(m)
    updateHelp(m)
  }
  function updateHelp(m) {
    save.disabled = !m || Boolean(m.blocked) || effort.value === '-'
    const reason = !catalog.models ? 'Cannot reach T3. Reopen settings after reconnecting.' :
      !m ? 'This model is unavailable. Find it in T3 or choose another reviewer.' :
      m.blocked || (effort.value === '-' ? 'This effort is unavailable. Choose another level.' : '')
    help.textContent = reason || (global ? scope.value ? 'Adds to the standing note for all repositories.' : 'Included privately in every review.' :
      'Applies to this PR, including new commits, until you clear it or the PR closes.')
  }
  function choose(s) {
    const i = models.findIndex(x => match(x, s))
    const inherit = !global && !s.provider
    model.innerHTML = (global ? '' : option('', 'Default / ' + base.model + ' / ' + base.provider)) +
      (!inherit && i < 0 ? option('-', (s.model || 'Reviewer') + ' / unavailable') : '') +
      models.map((m, j) => option(j, caption(m) + (m.blocked ? ' (unavailable)' : ''))).join('')
    model.value = inherit ? '' : i < 0 ? '-' : String(i)
    updateEffort(s.effort)
  }
  function fill(s) {
    choose(s)
    depth.value = s.depth || ''
    note.value = s.note || ''
    clear.hidden = global && !catalog.repos[scopeRepo()]
  }
  if (global) {
    scope.onchange = () => {
      repo.closest('label').hidden = scope.value !== '+'
      repo.required = scope.value === '+'
      fill(repoSettings())
      if (repo.required) repo.focus()
    }
    repo.onchange = () => fill(repoSettings())
  }
  fill(global ? catalog.defaults : row.plan?.override || {})
  model.onchange = () => updateEffort()
  clear.onclick = () => global ? send('settings', { repo: scopeRepo(), clear: true }) : fill({})
  const search = form.querySelector('[data-search]')
  query.onkeydown = e => {
    if (e.key === 'Enter') { e.preventDefault(); search.click() }
  }
  search.onclick = async () => {
    const result = form.querySelector('.review-search small')
    result.textContent = 'Checking T3…'
    search.disabled = true
    try {
      const found = (await load(query.value.trim())).models
      if (!found) throw new Error()
      if (found.length) {
        for (const m of found) if (!models.some(x => match(x, m))) models.push(m)
        choose(found[0])
        model.focus()
      }
      result.textContent = found.length ? 'Results are in the model list.' : 'No matches. Try a shorter name.'
    } catch { result.textContent = 'Cannot reach T3. Try again.' }
    finally { search.disabled = false }
  }
  form.onsubmit = e => {
    e.preventDefault()
    if (save.disabled) return
    const m = current()
    const settings = { depth: depth.value, note: note.value.trim() }
    if (m) {
      const choice = { provider: m.provider, model: m.model, effort: effort.value }
      if (global || !same(choice, { ...base, effort: base.effort || '' })) Object.assign(settings, choice)
    }
    if (!global && settings.depth === base.depth) settings.depth = ''
    send(action, global ? { repo: scopeRepo(), settings } : { head: row.head, settings, confirm: restart })
  }
}
