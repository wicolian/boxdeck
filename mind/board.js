import { puffin, scarf } from './crew.js'

const root = document.getElementById('board-view')
const calm = matchMedia('(prefers-reduced-motion: reduce)')
const narrow = matchMedia('(max-width: 820px)')
// The international signal flags. Each one says at sea what its column says here.
const flags = {
  ask: ['Flag K: I want to talk to you', '<path fill="#f5c211" d="M0 0h12v18H0z"/><path fill="#1d5fd1" d="M12 0h12v18H12z"/>'],
  todo: ['Flag P: ready to sail', '<path fill="#1d5fd1" d="M0 0h24v18H0z"/><path fill="#fff" d="M8 6h8v6H8z"/>'],
  working: ['Flag D: keep clear, I am at work', '<path fill="#f5c211" d="M0 0h24v18H0z"/><path fill="#1d5fd1" d="M0 4.500h24v9H0z"/>'],
  review: ['Flag Q: I ask for clearance', '<path fill="#f5c211" d="M0 0h24v18H0z"/>'],
  merged: ['Flag C: yes', '<path fill="#1d5fd1" d="M0 0h24v18H0z"/><path fill="#fff" d="M0 3.600h24v10.800H0z"/><path fill="#d93636" d="M0 7.200h24v3.600H0z"/>']
}
const flag = name => `<svg class="b-flag" viewBox="0 0 24 18" role="img" aria-label="${flags[name][0]}"><title>${flags[name][0]}</title>${flags[name][1]}</svg>`
const columns = [
  { id: 'todo', name: 'To do', states: ['todo', 'waiting'], none: 'Nothing left to start.' },
  { id: 'working', name: 'Working', states: ['working'], none: 'Nobody has a card in hand.' },
  { id: 'review', name: 'In review', states: ['review', 'approved'], none: 'Nothing waits for a review.' },
  { id: 'merged', name: 'Merged', states: ['merged'], none: 'Nothing is merged yet.' }
]
const columnOf = state => columns.find(c => c.states.includes(state))?.id
const slowAfter = 2 * 3600000
const fold = { todo: 7, waiting: 3, merged: 8 }
const icons = {
  sun: 'M12 7a5 5 0 1 0 0 10 5 5 0 0 0 0-10M12 1.500v2M12 20.500v2M1.500 12h2M20.500 12h2M4.600 4.600 6 6M18 18l1.400 1.400M4.600 19.400 6 18M18 6l1.400-1.400',
  moon: 'M20 14.500A8.500 8.500 0 0 1 9.500 4a8.500 8.500 0 1 0 10.500 10.500',
  play: 'M4 5v5h5M4.500 10A8 8 0 1 1 4 13.500M12 8.500V13l3 2', stop: 'M7 7h10v10H7z',
  close: 'M5 5l14 14M5 19L19 5', external: 'M7 17 18 6M7 6h11v11'
}
const icon = name => `<svg class="nav-icon" aria-hidden="true" viewBox="0 0 24 24"><path d="${icons[name]}"/></svg>`
const person = id => /^\d+$/.test(id) ? 'Worker ' + id : id ? id[0].toUpperCase() + id.slice(1) : 'Nobody'
const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`

const sheet = document.createElement('dialog')
sheet.className = 'bd-sheet b-sheet'
sheet.setAttribute('aria-labelledby', 'board-card-name')
document.body.append(sheet)

root.innerHTML = `
  <header class="b-head">
    <div><h1 tabindex="-1">Board</h1><p class="b-last">Reading the board…</p></div>
    <button class="bd-button" data-replay hidden></button>
    <button class="bd-button" data-light></button>
  </header>
  <p class="b-said" role="status"></p>
  <section class="b-asks" aria-label="For you" hidden></section>
  <div class="b-rail" hidden><span></span><div></div></div>
  <div class="b-tabs" hidden role="tablist" aria-label="Columns">${columns.map(c =>
    `<button role="tab" data-tab="${c.id}" id="b-tab-${c.id}" aria-controls="b-col-${c.id}">${c.name}<b></b></button>`).join('')}</div>
  <div class="b-cols" hidden>${columns.map(c => `
    <section class="b-col" id="b-col-${c.id}" data-col="${c.id}" aria-label="${c.name}">
      <h2>${flag(c.id)}${c.name}<b></b></h2>
      <div class="b-list"></div>
      ${c.id === 'todo' ? '<h3>Held by other work<b></b></h3><div class="b-list" data-held></div>' : ''}
    </section>`).join('')}</div>
  <div class="b-none" hidden></div>`
const $ = selector => root.querySelector(selector)
const heading = $('h1'), last = $('.b-last'), said = $('.b-said'), asks = $('.b-asks'), rail = $('.b-rail'), none = $('.b-none')
const replayButton = $('[data-replay]'), lightButton = $('[data-light]')

let data, tag, skew = 0, timer, loading, trouble = '', replay = 0, clock = 0, tab = 'working', drawn = false, ghosts = 0
const open = new Set()
const cards = new Map() // card id to its element
const crew = new Map() // worker to its puffin
const visible = () => !root.hidden && !document.hidden
const now = () => clock || Date.now() + skew
function span(ms) {
  const mins = Math.floor(Math.max(0, ms) / 60000)
  if (mins < 1) return 'a minute'
  if (mins < 60) return mins + ' min'
  if (mins < 1440) return Math.floor(mins / 60) + ' h' + (mins % 60 && mins < 600 ? ' ' + mins % 60 + ' min' : '')
  return plural(Math.floor(mins / 1440), 'day')
}
const past = at => now() - at < 60000 ? 'just now' : span(now() - at) + ' ago'
const time = at => new Date(at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })

// Everyone is in one place: the card in hand, else the card they wait for, else asleep on the rail.
function places() {
  const at = new Map()
  const first = (states, mine) => data.cards.filter(c => states.includes(c.state) && mine(c)).sort((a, b) => a.since - b.since)
  const queue = first(['review'], () => true)
  const ids = data.workers.map(w => w.id)
  if (data.reviewer && !ids.includes(data.reviewer)) ids.push(data.reviewer)
  for (const c of data.cards) if (c.state === 'working' && !ids.includes(c.worker)) ids.push(c.worker)
  for (const id of ids) {
    const mine = c => c.worker === id
    const hand = first(['working'], mine).pop()
    const review = id === data.reviewer && queue.find(c => c.worker !== id)
    const held = first(['waiting'], c => mine(c) && !data.cards.some(o => o.state === 'todo' && mine(o))).pop() || first(['approved', 'review'], mine).pop()
    const [card, pose] = hand ? [hand, 'work'] : review ? [review, 'look'] : held ? [held, 'wait'] : [null, 'sleep']
    // Whoever asked and has no card in hand stands next to the question.
    const asked = !hand && !review && !replay && data.questions.find(q => q.from === id)
    at.set(id, asked ? { ask: asked.id, pose: 'wait' } : { card: card?.id, pose })
  }
  return at
}

function status(c, at) {
  const long = now() - c.since
  if (c.state === 'working') return [`${person(c.worker)} for ${span(long)}`, long > slowAfter ? 'b-slow' : '']
  if (c.state === 'approved') return ['Passed. Merges next.', 'b-yes']
  if (c.state === 'merged') return [`${person(c.worker)}, ${past(c.since)}`]
  if (c.state === 'review')
    return at.get(data.reviewer)?.card === c.id && at.get(data.reviewer).pose === 'look'
      ? [`${person(data.reviewer)} reviews it`] : [`Built by ${c.worker}, in line for ${span(long)}`]
  if (c.state === 'waiting') {
    const [ref, ...more] = c.waitsFor || []
    if (!ref) return ['Waits']
    const mine = c.waitsFor.some(r => data.questions.some(q => 'q' + q.id === r))
    if (mine) return ['Waits for your answer', 'b-you']
    const other = data.cards.find(o => String(o.id) === ref)
    return [`Waits for ${ref[0] === 'q' ? 'an answer' : '#' + ref + (other ? ' ' + other.title : '')}${more.length ? ` and ${more.length} more` : ''}`]
  }
  return c.sentBack ? ['Sent back: ' + c.sentBack, 'b-back'] : c.worker ? ['For ' + person(c.worker).toLowerCase()] : ['']
}
function face(c, at) {
  const [say, mood = ''] = status(c, at)
  return `<span class="b-top"><span>#${c.id}</span><span>${esc(c.area)}</span></span>
    <strong>${esc(c.title)}</strong><span class="b-say ${mood}">${esc(say)}</span>`
}

function render(animate = true) {
  if (!data) return
  const n = data.questions.length
  for (const link of links) {
    link.hidden = !data.enabled
    localStorage.setItem('board-on', data.enabled ? '1' : '')
    const badge = link.querySelector('.review-count')
    badge.hidden = !n
    badge.textContent = n || ''
    link.setAttribute('aria-label', n ? `Board, ${plural(n, 'question waits', 'questions wait')} for you` : 'Board')
  }
  if (!visible()) { drawn = false; return }
  const usable = data.enabled && data.cards.length
  for (const part of ['.b-cols', '.b-tabs']) $(part).hidden = !usable
  none.hidden = usable
  replayButton.hidden = !usable
  if (!usable) {
    heading.textContent = data.enabled ? 'The board is empty.' : 'No board here yet.'
    set(last, '')
    rail.hidden = asks.hidden = true
    set(none, data.enabled
      ? `<div class="wait">${puffin('1', esc)}</div><p>The first card shows up here by itself.</p>`
      : `<div class="sleep">${puffin('1', esc)}</div><p>Add the path of a board file to boxdeck's config file, then restart boxdeck:</p><code>"board": "~/work/board.db"</code>`)
    return
  }
  const at = places()
  const working = data.cards.filter(c => c.state === 'working').length
  const move = data.cards.reduce((a, b) => b.since > a.since ? b : a)
  heading.textContent = replay ? 'Replay' : n ? `${plural(n, 'question waits', 'questions wait')} for you.`
    : working ? `${working} at work. Nothing waits for you.` : 'Nobody is at work. Nothing waits for you.'
  last.classList.toggle('b-back', !!trouble)
  const slow = data.cards.filter(c => c.state === 'working' && now() - c.since > slowAfter).sort((a, b) => a.since - b.since)
  if (!replay) set(last, trouble ? esc(trouble) : `#${move.id} ${moved[move.state]} ${past(move.since)}.` + (slow.length
    ? ` <button data-card="${slow[0].id}">${esc(person(slow[0].worker))} has had #${slow[0].id} for ${span(now() - slow[0].since)}${slow.length > 1 ? `, and ${slow.length - 1} more over 2 h` : ''}.</button>` : ''))
  const moving = animate && drawn && !calm.matches
  const before = moving ? snapshot() : null
  asks.hidden = !n || !!replay
  set(asks, data.questions.map(q => {
    const held = data.cards.filter(c => c.waitsFor?.includes('q' + q.id))
    return `<article>${flag('ask')}<div class="b-ask"><p>${esc(q.text)}</p><small>${esc(person(q.from))} asked ${past(q.asked)}.
      ${held.length ? `${plural(held.length, 'card waits', 'cards wait')} for it: ${held.map(c => `<button data-card="${c.id}">#${c.id}</button>`).join(' ')}.` : 'No card waits for it.'} Answer in the chat.</small></div><span class="b-crew" data-ask="${q.id}"></span></article>`
  }).join(''))
  for (const column of columns) {
    const section = $(`[data-col="${column.id}"]`)
    const mine = data.cards.filter(c => column.states.includes(c.state))
    const count = column.id === 'merged' ? data.merged : mine.length
    for (const b of [section.querySelector('h2 b'), $(`[data-tab="${column.id}"] b`)]) b.textContent = count
    if (column.id === 'todo') {
      const held = mine.filter(c => c.state === 'waiting')
      fill(section.querySelector('[data-held]'), held, 'waiting', at)
      section.querySelector('h3').hidden = !held.length
      section.querySelector('h3 b').textContent = held.length
      fill(section.querySelector('.b-list'), mine.filter(c => c.state === 'todo'), 'todo', at, column.none)
    } else {
      // The newest is on top, where a card that just moved can be seen. A review line runs oldest first.
      if (column.id === 'review') mine.sort((a, b) => (b.state === 'approved') - (a.state === 'approved') || a.since - b.since)
      else mine.sort((a, b) => b.since - a.since)
      fill(section.querySelector('.b-list'), mine, column.id, at, column.none)
    }
  }
  for (const [id, element] of cards) if (!element.isConnected) cards.delete(id)
  seatCrew(at)
  if (before) fly(before)
  drawn = true
}
function set(element, html) {
  if (element.shown === html) return
  element.shown = html
  element.innerHTML = html
}
function fill(list, rows, kind, at, empty) {
  const crewed = new Set([...at.values()].map(p => p.card))
  const limit = open.has(kind) ? Infinity : fold[kind] || Infinity
  const show = rows.length <= limit + 1 ? rows : rows.filter((c, i) => i < limit || crewed.has(c.id))
  const wanted = show.map(c => {
    let element = cards.get(c.id)
    if (!element) {
      element = document.createElement('button')
      element.className = 'b-card'
      element.dataset.card = c.id
      element.setAttribute('aria-haspopup', 'dialog')
      element.innerHTML = '<span class="b-face"></span><span class="b-crew"></span>'
      cards.set(c.id, element)
    }
    element.dataset.state = c.state
    element.style.setProperty('--scarf', scarf(c.worker || '0'))
    set(element.firstChild, face(c, at))
    return element
  })
  const hidden = rows.length - show.length
  if (hidden || open.has(kind) && rows.length > fold[kind] + 1) {
    const more = list.querySelector('.b-more') || Object.assign(document.createElement('button'), { className: 'b-more' })
    more.dataset.more = kind
    more.textContent = hidden ? `Show ${hidden} more` : 'Show fewer'
    wanted.push(more)
  }
  if (!wanted.length && empty) {
    const text = list.querySelector('.b-empty') || Object.assign(document.createElement('p'), { className: 'b-empty' })
    text.textContent = empty
    wanted.push(text)
  }
  // Move only what is out of place, so focus and running animations survive a refresh.
  wanted.forEach((element, i) => { if (list.children[i] !== element) list.insertBefore(element, list.children[i] || null) })
  while (list.children.length > wanted.length) list.lastChild.remove()
}
function seatCrew(at) {
  for (const [id, seat] of at) {
    let element = crew.get(id)
    if (!element) {
      element = document.createElement('span')
      element.innerHTML = puffin(id, esc)
      crew.set(id, element)
    }
    element.pose = seat.pose
    if (!element.flying) element.className = 'b-hand ' + seat.pose
    element.title = `${person(id)}: ${{ work: 'at work', look: 'reviewing', wait: 'waiting', sleep: 'nothing in hand' }[seat.pose]}`
    const home = cards.get(seat.card)?.querySelector('.b-crew') || asks.querySelector(`[data-ask="${seat.ask}"]`) || rail.lastElementChild
    if (element.parentElement !== home) home.append(element)
  }
  for (const [id, element] of crew) if (!at.has(id)) { element.remove(); crew.delete(id) }
  const free = rail.lastElementChild.children.length
  rail.hidden = !free
  rail.firstElementChild.textContent = `${free} free`
  for (const card of cards.values()) card.dataset.crew = card.lastChild.children.length
}

// Movement: note where everything is, change the page, then bring each thing from its old place.
const box = element => { const r = element.getBoundingClientRect(); return r.width ? { x: r.x, y: r.y, w: r.width, h: r.height } : null }
function snapshot() {
  const all = { cards: new Map(), crew: new Map(), more: new Map() }
  for (const [id, element] of cards) all.cards.set(id, { box: box(element), col: element.closest('.b-col')?.dataset.col, copy: element })
  for (const [id, element] of crew) all.crew.set(id, { box: box(element), home: element.parentElement })
  for (const c of columns) all.more.set(c.id, box($(`[data-col="${c.id}"] .b-more`) || $(`[data-col="${c.id}"] h2`)))
  for (const [id, was] of all.cards) if (was.box && narrow.matches) was.html = was.copy.outerHTML
  return all
}
const ease = 'cubic-bezier(.45,.05,.2,1)'
const shift = (from, to) => ({ x: from.x - to.x, y: from.y - to.y })
function fly(before) {
  const shifts = new Map()
  const trips = []
  for (const [id, element] of cards) {
    const was = before.cards.get(id)
    const col = element.closest('.b-col').dataset.col
    const to = box(element)
    const changed = was ? was.col !== col : false
    if (!to) {
      if (changed && was.box) toTab(was, col)
      continue
    }
    let from = was?.box
    if (!from && was && changed) from = box($(`[data-tab="${was.col}"]`)) || before.more.get(was.col)
    if (!from) {
      const c = data.cards.find(c => c.id === id)
      const source = c.state === 'working' ? 'todo' : ''
      if (source) from = box($(`[data-tab="${source}"]`)) || before.more.get(source)
      if (!from) { element.animate([{ opacity: 0 }, { opacity: 1 }], 300); continue }
    }
    const d = shift(from, to)
    if (Math.abs(d.x) + Math.abs(d.y) < 2) continue
    shifts.set(element, d)
    trips.push({ element, d, col, far: changed || !was })
  }
  // A worker who takes a card goes to it first and then carries it over.
  const carried = new Set()
  for (const [id, element] of crew) {
    const was = before.crew.get(id)
    const card = element.closest('.b-card')
    const to = box(element)
    if (!was || !to || was.home === element.parentElement) continue
    const base = shifts.get(card) || { x: 0, y: 0 }
    const from = was.box || box($('[data-tab="review"]')) || to
    const d = { x: from.x - to.x - base.x, y: from.y - to.y - base.y }
    if (Math.abs(d.x) + Math.abs(d.y) < 4) continue
    const trip = trips.find(t => t.element === card && t.far)
    if (trip) { carried.add(card); trip.by = element }
    const lift = Math.min(70, 20 + Math.abs(d.x) / 8)
    const go = element.animate([
      { transform: `translate(${d.x}px,${d.y}px)` },
      { transform: `translate(${d.x * .5}px,${d.y * .5 - lift}px)`, offset: .5 },
      { transform: 'none' }
    ], { duration: 800, easing: ease, fill: 'backwards' })
    wings(element, d.x < -30, trip ? 1900 : 800)
    ;(card || rail).classList.add('b-above')
    go.finished.catch(() => {}).then(() => { if (!trip) (card || rail).classList.remove('b-above') })
  }
  for (const { element, d, col, far } of trips) {
    if (!far) {
      element.animate([{ transform: `translate(${d.x}px,${d.y}px)` }, { transform: 'none' }], { duration: 480, delay: 260, easing: ease, fill: 'backwards' })
      continue
    }
    const wait = carried.has(element) ? 760 : 0
    const tilt = d.x < 0 ? 4 : -4
    element.classList.add('b-above', 'b-fly')
    element.animate([
      { transform: `translate(${d.x}px,${d.y}px)` },
      { transform: `translate(${d.x * .55}px,${d.y * .55 - 34}px) rotate(${tilt}deg) scale(1.03)`, offset: .45 },
      { transform: 'none' }
    ], { duration: 1100, delay: wait, easing: ease, fill: 'backwards' }).finished.catch(() => {}).then(() => {
      element.classList.remove('b-above', 'b-fly')
      element.classList.add('b-landed')
      setTimeout(() => element.classList.remove('b-landed'), 1600)
      if (col === 'merged') bunting(element)
    })
    for (const rider of element.lastChild.children) if (!carried.has(element)) wings(rider, d.x < -30, 1100)
  }
}
function wings(element, right, ms) {
  element.flying = (element.flying || 0) + 1
  element.className = 'b-hand fly' + (right ? ' b-right' : '')
  setTimeout(() => { if (!--element.flying) element.className = 'b-hand ' + element.pose }, ms)
}
// On a phone the other columns are behind tabs, so the card goes into the tab.
function toTab(was, col) {
  const goal = $(`[data-tab="${col}"]`)
  const to = box(goal)
  if (!to || !was.html || ghosts > 3) return
  const holder = document.createElement('div')
  holder.innerHTML = was.html
  const ghost = holder.firstChild
  ghost.classList.add('b-ghost')
  ghost.inert = true
  ghost.removeAttribute('data-card')
  Object.assign(ghost.style, { left: was.box.x + 'px', top: was.box.y + 'px', width: was.box.w + 'px', height: was.box.h + 'px' })
  for (const hand of ghost.querySelectorAll('.b-hand')) hand.className = 'b-hand fly'
  root.append(ghost)
  ghosts++
  const x = to.x + to.w / 2 - was.box.x - was.box.w / 2, y = to.y + to.h / 2 - was.box.y - was.box.h / 2
  ghost.animate([
    { transform: 'none', opacity: 1 }, { transform: 'translateY(-14px) rotate(-3deg)', opacity: 1, offset: .3 },
    { transform: `translate(${x}px,${y}px) scale(.12)`, opacity: .3 }
  ], { duration: 950, easing: ease }).finished.catch(() => {}).then(() => {
    ghost.remove()
    ghosts--
    goal.classList.add('b-landed')
    setTimeout(() => goal.classList.remove('b-landed'), 1600)
  })
}
function bunting(card) {
  const fly = ['ask', 'merged', 'working', 'todo', 'ask', 'merged', 'review', 'working']
  const line = document.createElement('span')
  line.className = 'b-bunting'
  line.innerHTML = fly.map((name, i) => `<i style="--i:${i};--drop:${Math.round(Math.sin((i + .5) / fly.length * Math.PI) * 9)}px"><svg viewBox="0 0 24 18">${flags[name][1]}</svg></i>`).join('')
  card.append(line)
  setTimeout(() => line.remove(), 3000)
}

// The board changes every few minutes. A replay shows the same moves in half a minute.
const after = { take: 'working', done: 'review', pass: 'approved', fail: 'todo', merged: 'merged', free: 'todo', block: 'waiting', unblock: 'todo' }
const prior = { take: 'todo', done: 'working', pass: 'review', fail: 'review', merged: 'approved', free: 'working', block: 'todo', unblock: 'waiting' }
const verbs = { take: 'took', done: 'sent for review', pass: 'passed', fail: 'sent back', merged: 'merged', free: 'put back', block: 'put on hold', unblock: 'took off hold' }
const moved = { todo: 'came back to the list', waiting: 'was put on hold', working: 'was taken', review: 'went to review', approved: 'passed its review', merged: 'was merged' }
const pause = ms => new Promise(done => setTimeout(done, ms))
async function play() {
  const run = replay = Date.now()
  buttons()
  try {
    const { events } = await (await fetch('/api/board/history')).json()
    const truth = structuredClone(data)
    const moves = events.reverse().filter(e => truth.cards.some(c => c.id === e.card)).slice(-24)
    if (!moves.length) throw 0
    data = structuredClone(truth)
    const find = id => data.cards.find(c => c.id === id)
    for (const e of [...moves].reverse()) {
      const c = find(e.card)
      Object.assign(c, { state: prior[e.what], since: e.at - 60000, sentBack: '' })
      if (e.what === 'merged') data.merged--
    }
    clock = moves[0].at
    said.textContent = `The last ${moves.length} moves, from ${time(moves[0].at)}`
    set(last, 'Starting…')
    render(false)
    await pause(900)
    for (const e of moves) {
      if (replay !== run) return
      if (!visible()) break
      const c = find(e.card)
      if (e.what === 'merged') data.merged++
      Object.assign(c, { state: after[e.what], since: e.at, sentBack: e.what === 'fail' ? e.text : '' })
      if (e.what === 'take') c.worker = e.who
      clock = e.at
      set(last, esc(`${time(e.at)}: ${person(e.who)} ${verbs[e.what]} #${e.card} ${clean(c.title)}`))
      render()
      await pause(calm.matches ? 1400 : 1900)
    }
  } catch { said.textContent = 'There are no moves to replay yet.' }
  if (replay === run) stop()
}
function stop() {
  replay = clock = 0
  tag = ''
  said.textContent = ''
  buttons()
  load()
}
function buttons() {
  const light = document.body.hasAttribute('data-board-light')
  set(replayButton, (replay ? icon('stop') : icon('play')) + `<span>${replay ? 'Stop' : 'Replay'}</span>`)
  replayButton.setAttribute('aria-label', replay ? 'Stop the replay' : 'Replay the last moves')
  set(lightButton, icon(light ? 'moon' : 'sun'))
  lightButton.title = light ? 'Use the dark board' : 'Use the light board'
  lightButton.setAttribute('aria-label', lightButton.title)
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', light && !root.hidden ? '#e9edf2' : '#101011')
}
function pick(id) {
  tab = id
  for (const c of columns) {
    $(`[data-tab="${c.id}"]`).setAttribute('aria-selected', String(c.id === id))
    $(`[data-tab="${c.id}"]`).tabIndex = c.id === id ? 0 : -1
    $(`[data-col="${c.id}"]`).classList.toggle('b-shown', c.id === id)
  }
}

async function load() {
  if (loading || replay) return
  loading = true
  try {
    const response = await fetch('/api/board', tag ? { headers: { 'If-None-Match': tag } } : {})
    const date = Date.parse(response.headers.get('Date'))
    if (date && Math.abs(date - Date.now()) > 5000) skew = date - Date.now()
    if (!replay) {
      if (response.status !== 304) {
        const next = await response.json()
        if (!response.ok) throw new Error(next.error)
        tag = response.headers.get('ETag')
        data = next
      }
      trouble = ''
    }
  } catch (error) {
    trouble = (error instanceof TypeError || error instanceof SyntaxError ? 'Boxdeck does not answer.' : error.message + '.') + (data ? ` This is how it was at ${time(load.good)}.` : ' Trying again.')
    if (!data && visible()) { heading.textContent = 'Board'; set(last, esc(trouble)) }
  }
  if (!trouble) load.good = Date.now()
  loading = false
  if (!replay) render()
}
function tick() {
  clearTimeout(timer)
  if (!document.hidden) load()
  timer = setTimeout(tick, visible() ? 3000 : 60000)
}

const what = { add: 'added this card', take: 'took it', done: 'sent it for review', pass: 'passed it', fail: 'sent it back', merged: 'merged it', free: 'put it back', block: 'put it on hold', unblock: 'took it off hold', ask: 'asked', answer: 'answered', drop: 'dropped it' }
async function show(id) {
  const c = data?.cards.find(c => c.id === id)
  if (!c) return
  const hash = c.merge || c.commit
  const [say, mood = ''] = status(c, places())
  sheet.innerHTML = `<header><span>#${c.id} ${esc(c.area)}</span><button class="bd-button" data-close aria-label="Close">${icon('close')}</button></header>
    <h2 id="board-card-name">${esc(c.title)}</h2>
    <div class="b-who">${c.worker ? `<span class="${{ working: 'work', review: 'wait', approved: 'wait', waiting: 'wait' }[c.state] || 'sleep'}">${puffin(c.worker, esc)}</span>` : ''}
      <p><strong>${columns.find(k => k.id === columnOf(c.state)).name}</strong><span class="b-say ${mood}">${esc(say)}</span></p></div>
    ${c.note ? `<p class="b-note">${esc(c.note)}</p>` : ''}
    <dl>${c.waitsFor ? `<dt>Waits for</dt><dd>${c.waitsFor.map(r => data.cards.some(o => String(o.id) === r) ? `<button data-card="${r}">#${r}</button>` : r[0] === 'q' ? 'question ' + esc(r.slice(1)) : '#' + esc(r)).join(' ')}</dd>` : ''}
      ${hash ? `<dt>Commit</dt><dd><code>${esc(hash.slice(0, 10))}</code></dd>` : ''}
      ${c.features ? `<dt>${plural(c.features.length, 'feature')}</dt><dd>${esc(c.features.join(', '))}</dd>` : ''}</dl>
    ${c.proof ? `<a class="bd-button" target="_blank" rel="noopener noreferrer" href="${esc(c.proof)}">Open the proof ${icon('external')}</a>` : ''}
    <h3>What happened</h3><ol class="b-story"><li>Reading…</li></ol>`
  if (!sheet.open) sheet.showModal()
  sheet.scrollTop = 0
  const story = sheet.querySelector('ol')
  try {
    const response = await fetch('/api/board/history?id=' + id)
    const { events } = await response.json()
    story.innerHTML = events.map(e => `<li><time>${new Date(e.at).toLocaleString([], { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' })}</time>
      <p>${esc(person(e.who))} ${what[e.what] || esc(e.what)}${e.text && !/^[0-9a-f]{7,40}$/.test(e.text) ? `<span>${esc(e.what === 'block' ? 'Waits for ' + (e.text[0] === 'q' ? 'question ' + e.text.slice(1) : '#' + e.text) : e.text)}</span>` : ''}</p></li>`).join('')
  } catch { story.innerHTML = '<li>The story could not be read. Close this card and open it again.</li>' }
}
sheet.onclick = e => {
  const card = e.target.closest('[data-card]')
  if (card) show(Number(card.dataset.card))
  else if (e.target === sheet || e.target.closest('[data-close]')) sheet.close()
}
root.onclick = e => {
  const button = e.target.closest('button')
  if (!button) return
  if (button.dataset.card) show(Number(button.dataset.card))
  if (button.dataset.tab) { pick(button.dataset.tab); render(false) }
  if (button.dataset.more) { open.has(button.dataset.more) ? open.delete(button.dataset.more) : open.add(button.dataset.more); render(false) }
  if (button === replayButton) replay ? stop() : play()
  if (button === lightButton) {
    document.body.toggleAttribute('data-board-light')
    localStorage.setItem('board-light', document.body.hasAttribute('data-board-light') ? '1' : '')
    buttons()
  }
}
$('.b-tabs').onkeydown = e => {
  const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
  if (!step) return
  pick(columns[(columns.findIndex(c => c.id === tab) + step + columns.length) % columns.length].id)
  render(false)
  $(`[data-tab="${tab}"]`).focus()
}

const links = [...document.querySelectorAll('[data-nav="board"],[data-group="board"]')]
for (const link of links) link.insertAdjacentHTML('beforeend', '<span class="review-count" hidden></span>')
// No menu entry for a deck without a board. Remembered, so the menu does not jump on every load.
for (const link of links) link.hidden = !localStorage.getItem('board-on')
if (localStorage.getItem('board-light')) document.body.setAttribute('data-board-light', '')
pick(tab)
buttons()
const arrive = () => { buttons(); if (replay && root.hidden) stop(); drawn = false; render(false); tick() }
addEventListener('hashchange', arrive)
document.addEventListener('visibilitychange', tick)
setInterval(() => { if (visible() && !replay && data) render() }, 20000)
arrive()
