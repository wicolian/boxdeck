import { puffin, scarf } from './crew.js'
import { Bird, Carried, burst, busy, calm, rush, sky, slide } from './flight.js'

const root = document.getElementById('board-view')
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
  <aside class="b-roll" aria-label="Crew" hidden><h2>Crew<b></b></h2><div></div></aside>
  <div class="b-deck">
    <header class="b-head">
      <div><h1 tabindex="-1">Board</h1><p class="b-last">Reading the board…</p></div>
      <p class="b-meter" hidden><span aria-hidden="true"></span><b></b></p>
      <button class="bd-button" data-replay hidden></button>
      <button class="bd-button" data-light></button>
    </header>
    <section class="b-asks" aria-label="For you" hidden></section>
    <div class="b-tabs" hidden role="tablist" aria-label="Columns">${columns.map(c =>
      `<button role="tab" data-tab="${c.id}" id="b-tab-${c.id}" aria-controls="b-col-${c.id}">${c.name}<b></b></button>`).join('')}</div>
    <div class="b-cols" hidden>${columns.map(c => `
      <section class="b-col" id="b-col-${c.id}" data-col="${c.id}" aria-label="${c.name}">
        <h2>${flag(c.id)}${c.name}<b></b></h2>
        <div class="b-scroll"><div class="b-list"></div>
        ${c.id === 'todo' ? '<h3>Held by other work<b></b></h3><div class="b-list" data-held></div>' : ''}</div>
      </section>`).join('')}</div>
    <div class="b-none" hidden></div>
  </div>`
root.append(sky)
const $ = selector => root.querySelector(selector)
const heading = $('h1'), last = $('.b-last'), asks = $('.b-asks'), roll = $('.b-roll'), meter = $('.b-meter'), none = $('.b-none')
const replayButton = $('[data-replay]'), lightButton = $('[data-light]')

// truth is what the board says. data is what the page shows: it follows, one carried card at a time.
let truth, data, tag, skew = 0, timer, loading, trouble = '', mode = '', run = 0, jobs = 0, clock = 0, tab = 'working', drawn = false, quiet = 0
let doing = new Map() // worker to what T3 Code says they do now
const extra = new Set() // whoever carried a card without being on the list of workers
const rows = new Map() // worker to a row of the crew list
const tails = new Map() // a card or a worker to the last thing planned for it
const open = new Set()
const cards = new Map() // card id to its element
const crew = new Map() // worker to a Bird
const visible = () => !root.hidden && !document.hidden
const now = () => clock || Date.now() + skew
function span(ms) {
  const mins = Math.floor(Math.max(0, ms) / 60000)
  if (mins < 1) return 'a minute'
  if (mins < 60) return mins + ' min'
  if (mins < 1440) return Math.floor(mins / 60) + ' h' + (mins % 60 && mins < 600 ? ' ' + mins % 60 + ' min' : '')
  return plural(Math.floor(mins / 1440), 'day')
}
const past = (at, t = now()) => t - at < 60000 ? 'just now' : span(t - at) + ' ago'
const time = at => new Date(at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })

// Everyone is in one place: on the card in hand or under review, next to their own question, else at home in the crew list.
function places() {
  const at = new Map()
  const first = (states, mine) => data.cards.filter(c => states.includes(c.state) && mine(c)).sort((a, b) => a.since - b.since)
  const queue = first(['review'], () => true)
  const ids = new Set([...data.workers.map(w => w.id), ...extra])
  if (data.reviewer) ids.add(data.reviewer)
  for (const c of data.cards) if (c.state === 'working') ids.add(c.worker)
  for (const id of ids) {
    const mine = c => c.worker === id
    const hand = first(['working'], mine).pop()
    const review = !hand && id === data.reviewer && queue.find(c => c.worker !== id)
    const asked = !hand && !review && data.questions.find(q => q.from === id)
    const held = first(['approved', 'review'], mine).pop() || first(['waiting'], c => mine(c) && !data.cards.some(o => o.state === 'todo' && mine(o))).pop()
    at.set(id, hand ? { key: 'c' + hand.id, card: hand, pose: 'work' } : review ? { key: 'c' + review.id, card: review, pose: 'look' }
      : asked ? { key: 'q' + asked.id, pose: 'wait' } : held ? { key: 'home', card: held, pose: 'wait' } : { key: 'home', pose: 'sleep' })
  }
  return at
}
function duty(id, seat) {
  const c = seat.card, now = doing.get(id)
  if (seat.pose === 'work') return `#${c.id} · ${now || 'At work'}`
  if (seat.pose === 'look') return `#${c.id} · ${now ? 'Review: ' + now.toLowerCase() : 'Reviewing'}`
  if (seat.key[0] === 'q') return 'Waits for your answer'
  if (c) return c.state === 'approved' ? `#${c.id} passed` : c.state === 'review' ? `#${c.id} is in review` : `#${c.id} is on hold`
  const next = data.cards.find(c => c.state === 'todo' && c.worker === id)
  return next ? `Next is #${next.id}` : 'Nothing in hand'
}

function status(c, at) {
  const long = now() - c.since
  if (c.state === 'working') return [doing.get(c.worker) || person(c.worker) + ' is on it']
  if (c.state === 'approved') return ['Passed. Merges next.', 'b-yes']
  if (c.state === 'merged') return [person(c.worker)]
  if (c.state === 'review')
    return at.get(data.reviewer)?.key === 'c' + c.id && at.get(data.reviewer).pose === 'look'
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
  const since = c.state === 'working' ? span(now() - c.since) : c.state === 'merged' ? past(c.since) : ''
  return `<span class="b-top"><span>#${c.id}</span><span>${esc(c.area)}</span><time class="${c.state === 'working' && now() - c.since > slowAfter ? 'b-slow' : ''}">${since}</time></span>
    <strong>${esc(c.title)}</strong><span class="b-say ${mood}">${esc(say)}</span>${c.state === 'working' ? `<span class="b-wake${doing.has(c.worker) ? ' b-live' : ''}"></span>` : ''}`
}

function render(animate = true, carried) {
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
  for (const part of ['.b-cols', '.b-tabs', '.b-roll', '.b-meter']) $(part).hidden = !usable
  none.hidden = usable
  replayButton.hidden = !usable
  root.classList.toggle('b-bare', !usable)
  if (!usable) {
    heading.textContent = data.enabled ? 'The board is empty.' : 'No board here yet.'
    set(last, '')
    asks.hidden = true
    set(none, data.enabled
      ? `<div class="wait">${puffin('1', esc)}</div><p>The first card shows up here by itself.</p>`
      : `<div class="sleep">${puffin('1', esc)}</div><p>Add the path of a board file to boxdeck's config file, then restart boxdeck:</p><code>"board": "~/work/board.db"</code>`)
    return
  }
  const moving = animate && drawn && !calm.matches
  const was = new Map()
  if (moving) for (const [id, element] of cards) { const r = element.getBoundingClientRect(); if (r.width) was.set(id, { x: r.x, y: r.y, list: element.parentElement }) }
  const at = places()
  const working = truth.cards.filter(c => c.state === 'working').length
  heading.textContent = n ? `${plural(n, 'question waits', 'questions wait')} for you.` : working ? 'Nothing waits for you.' : 'Nobody is at work. Nothing waits for you.'
  if (!mode) headline()
  asks.hidden = !n
  set(asks, data.questions.map(q => {
    const held = data.cards.filter(c => c.waitsFor?.includes('q' + q.id))
    return `<article>${flag('ask')}<div class="b-ask"><p>${esc(q.text)}</p><small>${esc(person(q.from))} asked ${past(q.asked, Date.now() + skew)}.
      ${held.length ? `${plural(held.length, 'card waits', 'cards wait')} for it: ${held.map(c => `<button data-card="${c.id}">#${c.id}</button>`).join(' ')}.` : 'No card waits for it.'} Answer in the chat.</small></div><span class="b-crew" data-ask="${q.id}"></span></article>`
  }).join(''))
  for (const column of columns) {
    const section = $(`[data-col="${column.id}"]`)
    const mine = data.cards.filter(c => column.states.includes(c.state))
    const count = String(column.id === 'merged' ? data.merged : mine.length)
    for (const b of [section.querySelector('h2 b'), $(`[data-tab="${column.id}"] b`)]) {
      if (b.textContent === count) continue
      b.textContent = count
      if (moving) b.animate([{ transform: 'translateY(-.5em)', opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 320, easing: 'ease-out' })
    }
    if (column.id === 'todo') {
      const held = mine.filter(c => c.state === 'waiting')
      fill(section.querySelector('[data-held]'), held, 'waiting', at)
      section.querySelector('h3').hidden = !held.length
      section.querySelector('h3 b').textContent = held.length
      fill(section.querySelector('.b-list'), mine.filter(c => c.state === 'todo'), 'todo', at, column.none)
    } else {
      // The newest is on top, where the eye is and where a carried card lands.
      mine.sort((a, b) => b.since - a.since)
      fill(section.querySelector('.b-list'), mine, column.id, at, column.none)
    }
  }
  for (const [id, element] of cards) if (!element.isConnected) cards.delete(id)
  if (moving) {
    for (const element of cards.values()) element.sliding?.cancel()
    for (const [id, element] of cards) {
      if (id === carried) continue
      const from = was.get(id)
      if (from) slide(element, from)
      else element.animate([{ opacity: 0, transform: 'scale(.94)' }, { opacity: 1, transform: 'none' }], { duration: 320, easing: 'ease-out' })
    }
  }
  seatCrew(at, moving)
  drawn = true
}
function headline() {
  const move = truth.cards.reduce((a, b) => b.since > a.since ? b : a)
  const slow = truth.cards.filter(c => c.state === 'working' && now() - c.since > slowAfter).sort((a, b) => a.since - b.since)
  last.classList.toggle('b-back', !!trouble)
  set(last, trouble ? esc(trouble) : `#${move.id} ${moved[move.state]} ${past(move.since)}.` + (slow.length
    ? ` <button data-card="${slow[0].id}">${esc(person(slow[0].worker))} has had #${slow[0].id} for ${span(now() - slow[0].since)}${slow.length > 1 ? `, and ${slow.length - 1} more over 2 h` : ''}.</button>` : ''))
}
function set(element, html) {
  if (element.shown === html) return
  element.shown = html
  element.innerHTML = html
}
function fill(list, rows, kind, at, empty) {
  const crewed = new Map([...at].filter(([, p]) => p.key[0] === 'c').map(([id, p]) => [p.card.id, id]))
  // A desktop column scrolls by itself. On a phone the page scrolls, so a long list folds.
  const limit = open.has(kind) || !narrow.matches ? Infinity : fold[kind] || Infinity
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
    element.toggleAttribute('data-crew', crewed.has(c.id))
    element.style.setProperty('--scarf', scarf(crewed.get(c.id) || c.worker || '0'))
    const html = face(c, at), line = status(c, at)[0]
    set(element.firstChild, html)
    if (element.line !== line && element.line && drawn && !calm.matches) fresh(element.querySelector('.b-say'))
    element.line = line
    return element
  })
  const hidden = rows.length - show.length
  if (hidden || narrow.matches && open.has(kind) && rows.length > fold[kind] + 1) {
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
const fresh = element => element?.animate([{ opacity: 0, transform: 'translateY(6px)', filter: 'blur(3px)' }, { opacity: 1, transform: 'none', filter: 'none' }], { duration: 340, easing: 'cubic-bezier(.2,.8,.3,1)' })

function seatOf(id, key) {
  if (key[0] === 'c') return cards.get(Number(key.slice(1)))?.lastChild
  if (key[0] === 'q') return asks.querySelector(`[data-ask="${key.slice(1)}"]`)
  return rows.get(id).querySelector('.b-seat')
}
function seatCrew(at, moving) {
  const order = [...at.keys()].sort((a, b) => (Number(a) || 1e9) - (Number(b) || 1e9) || a.localeCompare(b))
  let out = 0
  order.forEach((id, i) => {
    const seat = at.get(id)
    let bird = crew.get(id), row = rows.get(id)
    if (!row) {
      row = document.createElement('button')
      row.innerHTML = `<span class="b-berth"><span class="b-gone sleep">${puffin(id, esc)}</span><span class="b-seat"></span></span><span class="b-name">${esc(person(id))}</span><span class="b-duty"></span>`
      rows.set(id, row)
      crew.set(id, bird = new Bird(puffin(id, esc)))
      bird.key = ''
    }
    const list = roll.lastElementChild
    if (list.children[i] !== row) list.insertBefore(row, list.children[i] || null)
    const say = duty(id, seat), line = row.lastElementChild
    if (line.textContent !== say) {
      line.textContent = say
      row.setAttribute('aria-label', `${person(id)}: ${say}`)
      if (moving) fresh(line)
    }
    if (seat.card) row.dataset.card = seat.card.id; else delete row.dataset.card
    row.dataset.pose = seat.pose
    if (seat.pose === 'work' || seat.pose === 'look') out++
    bird.duty = seat.pose
    if (bird.job) return
    place(id, bird, seat, moving)
  })
  for (const [id, bird] of crew) if (!at.has(id)) { bird.leave(); rows.get(id).remove(); rows.delete(id); crew.delete(id) }
  roll.querySelector('h2 b').textContent = at.size
  set(meter.firstElementChild, order.map(id => `<i class="${['work', 'look'].includes(at.get(id).pose) ? 'on' : ''}" style="--scarf:${scarf(id)}"></i>`).join(''))
  meter.lastElementChild.textContent = `${out} of ${at.size} at work`
}
function place(id, bird, seat, moving) {
  const home = seatOf(id, seat.key)
  if (!home) return
  if (bird.key === seat.key && !bird.visit && (bird.aloft ? moving : bird.el.parentElement === home)) { if (!bird.aloft) bird.show(seat.pose); return }
  // The seat was drawn again around it: sit down in the new one.
  if (bird.key === seat.key && !bird.visit && !bird.aloft) return bird.sit(home, seat.pose)
  bird.key = seat.key
  bird.visit = false
  if (!moving) return bird.sit(home, seat.pose)
  bird.rise(ground(bird.el) || tabGround(bird.last) || ground(rows.get(id).querySelector('.b-seat')) || { x: 0, y: 0, w: 40 })
  const goal = () => ground(seatOf(id, seat.key)) || tabGround(columnOf(seat.card?.state)) || ground(rows.get(id)?.querySelector('.b-seat'))
  bird.last = seat.key[0] === 'c' ? columnOf(seat.card.state) : ''
  bird.fly(goal).then(ok => {
    const now = ok && bird.key === seat.key && !bird.job && seatOf(id, seat.key)
    if (now) bird.sit(now, bird.duty)
  })
}

// Places. A card that is behind a phone tab, or scrolled away, is found where the eye can still follow it.
const clamp = (n, low, high) => Math.max(low, Math.min(high, n))
function inside(element, y, half) {
  const frame = !narrow.matches && element.closest('.b-scroll')?.getBoundingClientRect()
  return frame ? clamp(y, frame.top + Math.min(half, 30), frame.bottom - Math.min(half, 30)) : clamp(y, 40, innerHeight - 40)
}
function middle(element) {
  const r = element?.getBoundingClientRect()
  return r?.width ? { x: r.x + r.width / 2, y: inside(element, r.y + r.height / 2, r.height / 2), w: r.width, h: r.height, s: 1 } : null
}
function tabMiddle(col) {
  const r = $(`[data-tab="${col}"]`)?.getBoundingClientRect(), w = $('.b-cols').getBoundingClientRect().width
  return r?.width ? { x: r.x + r.width / 2, y: r.y + r.height / 2, w, h: 104, s: .16 } : null
}
function ground(element) {
  const r = element?.getBoundingClientRect()
  return r?.width ? { x: r.x + r.width / 2, y: inside(element, r.bottom, 0), w: r.width } : null
}
function tabGround(col) {
  const r = col && $(`[data-tab="${col}"]`)?.getBoundingClientRect()
  return r?.width ? { x: r.x + r.width / 2, y: r.y + 8, w: 30 } : null
}
// On the top edge of a card, a little right of the middle.
function perch(id) {
  const r = middle(cards.get(id))
  return r ? { x: r.x + r.w * .27, y: r.y - r.h / 2 + 7, w: 60 } : tabGround(columnOf(data.cards.find(c => c.id === id)?.state))
}

// One move: the puffin flies to the card, the card goes up with it, and it lands in its new column.
async function act(move, mine) {
  const c = data.cards.find(c => c.id === move.card)
  if (!c) return
  const far = columnOf(c.state) !== columnOf(move.to.state)
  const bird = (far || move.to.state === 'approved') && crew.get(move.who)
  if (bird) {
    bird.job = (bird.job || 0) + 1
    const from = ground(bird.el) || tabGround(bird.last) || ground(rows.get(move.who).querySelector('.b-seat'))
    const goal = () => perch(move.card) || from
    if (from && goal()) {
      bird.rise(from)
      await bird.fly(goal)
    }
  }
  if (mine === run) {
    move.said && set(last, move.said)
    const from = far && (middle(cards.get(move.card)) || tabMiddle(columnOf(c.state)))
    Object.assign(c, move.to)
    if (move.to.state === 'merged') data.merged++
    if (move.at) clock = move.at
    render(true, from && move.card)
    const card = cards.get(move.card)
    const col = columnOf(c.state)
    const goal = () => middle(cards.get(move.card)) || tabMiddle(col)
    if (from && card && goal()) {
      const trip = new Carried(card, from, goal)
      if (bird?.aloft) { bird.ride(trip); bird.last = col }
      trip.landed.then(() => { if (mine === run) land(cards.get(move.card), col, move) })
      await trip.near
    } else {
      bird?.hop()
      land(card, col, move)
      await pause(260)
    }
  }
  if (mine !== run) return
  if (bird) { bird.job--; bird.key = '' }
  seatCrew(places(), !calm.matches)
}
function land(card, col, move) {
  const target = card?.offsetParent ? card : $(`[data-tab="${col}"]`)
  target.classList.remove('b-landed')
  void target.offsetWidth
  target.classList.add('b-landed')
  setTimeout(() => target.classList.remove('b-landed'), 1500)
  if (move.to.state === 'merged') burst(middle(card) || tabMiddle(col), ['ask', 'merged', 'working', 'todo', 'review'].map(name => flags[name][1]))
}
// Moves overlap, but a card or a puffin does one thing at a time.
let started = 0
function plan(move, gap) {
  const mine = run, keys = ['c' + move.card, 'w' + (move.who || move.card + '?')]
  jobs++
  const job = Promise.all(keys.map(key => tails.get(key))).then(() => {
    const now = performance.now()
    started = Math.max(now, started + gap)
    return pause(started - now)
  }).then(() => mine === run && act(move, mine)).catch(() => {}).then(() => {
    if (mine === run && !--jobs) finish()
  })
  for (const key of keys) tails.set(key, job)
}
// Everything back to what is true, at once or on its way.
function finish(animate = true) {
  run++
  jobs = clock = 0
  mode = ''
  quiet = performance.now()
  if (!animate) rush()
  for (const bird of crew.values()) if (bird.job) { bird.job = 0; bird.key = '' }
  buttons()
  if (animate) return follow()
  data = structuredClone(truth)
  render(false)
}

const parts = ['state', 'since', 'worker', 'sentBack', 'waitsFor']
const take = c => Object.fromEntries(parts.map(key => [key, c[key]]))
// The board changed: work out who moved what, and let them do it.
async function follow() {
  if (jobs || mode) return
  if (!data || !drawn || calm.matches || !visible()) { data = structuredClone(truth); render(false); return seen() }
  const old = new Map(data.cards.map(c => [c.id, c]))
  const moves = truth.cards.filter(c => old.has(c.id) && old.get(c.id).state !== c.state).map(c => ({ card: c.id, was: old.get(c.id), to: take(c) }))
  if (moves.length > 14) { data = structuredClone(truth); render(); return seen() }
  data = structuredClone(truth)
  for (const move of moves) {
    Object.assign(data.cards.find(c => c.id === move.card), take(move.was))
    if (move.to.state === 'merged') data.merged--
  }
  render()
  if (!moves.length) return seen()
  jobs++
  const mine = run
  const events = await history().catch(() => [])
  if (mine !== run) return
  jobs--
  for (const move of moves) {
    const { was, to } = move
    move.who = events.find(e => e.card === move.card && after[e.what] === to.state)?.who || (to.state === 'approved' ? truth.reviewer : to.worker || was.worker)
    if (to.state === 'waiting' || was.state === 'waiting' && to.state === 'todo') move.who = ''
    if (move.who && !crew.has(move.who)) extra.add(move.who)
  }
  if (extra.size) render()
  moves.sort((a, b) => a.to.since - b.to.since).forEach(move => plan(move, 420))
  seen()
}
const seen = () => { if (visible()) localStorage.setItem('board-seen', String(Date.now() + skew)) }
const history = async () => (await (await fetch('/api/board/history')).json()).events

// Somebody who waits looks at the card they wait for, now and then.
setInterval(() => {
  if (!drawn || !visible() || calm.matches || jobs || mode || busy() || sheet.open || performance.now() - quiet < 5000) return
  quiet = performance.now()
  const waiting = [...places()].filter(([id, seat]) => seat.key === 'home' && seat.card && !crew.get(id).job && perch(seat.card.id))
  if (!waiting.length) return
  const [id, seat] = waiting[Math.floor(Math.random() * waiting.length)], bird = crew.get(id), from = ground(bird.el)
  if (!from) return
  bird.rise(from)
  bird.visit = true
  bird.fly(() => perch(seat.card.id) || from).then(async ok => {
    if (!ok) return
    bird.show('wait')
    await pause(2800)
    if (bird.visit && !bird.job) place(id, bird, places().get(id), true)
  })
}, 1000)

const after = { take: 'working', done: 'review', pass: 'approved', fail: 'todo', merged: 'merged', free: 'todo', block: 'waiting', unblock: 'todo' }
const prior = { take: 'todo', done: 'working', pass: 'review', fail: 'review', merged: 'approved', free: 'working', block: 'todo', unblock: 'waiting' }
const verbs = { take: 'took #', done: 'sent # for review', pass: 'passed #', fail: 'sent # back', merged: 'merged #', free: 'put # back', block: 'put # on hold', unblock: 'took # off hold' }
const moved = { todo: 'came back to the list', waiting: 'was put on hold', working: 'was taken', review: 'went to review', approved: 'passed its review', merged: 'was merged' }
const pause = ms => new Promise(done => setTimeout(done, ms))
// Real moves again, faster than they happened: the last ones, or the ones since the last visit.
async function relive(kind) {
  const events = (await history().catch(() => [])).reverse()
  const from = kind === 'away' ? Number(localStorage.getItem('board-seen')) || 0 : 0
  const states = new Map()
  const all = events.filter(e => truth.cards.some(c => c.id === e.card)).map(e => {
    const [before, since] = states.get(e.card) || [prior[e.what], e.at - 900000]
    const move = { ...e, before, since }
    states.set(e.card, [after[e.what], e.at])
    return move
  })
  const missed = all.filter(e => e.at > from)
  // A page that just opened always shows how the board got here. Coming back to the tab shows only what is new.
  const moves = kind === 'replay' ? all.slice(-24) : missed.length ? missed.slice(-10) : first ? all.slice(-6) : []
  first = false
  if (!moves.length || jobs || !visible() || calm.matches && kind === 'away') return follow()
  finish(false)
  mode = kind
  buttons()
  const find = id => data.cards.find(c => c.id === id)
  for (const e of [...moves].reverse()) {
    Object.assign(find(e.card), { state: e.before, since: e.since, sentBack: '' })
    if (e.what === 'merged') data.merged--
    if (e.who && !crew.has(e.who)) extra.add(e.who)
  }
  clock = moves[0].at
  const label = kind === 'away' && from && missed.length ? 'While you were away' : 'The last moves'
  set(last, `<em>${label}</em>`)
  render(false)
  const mine = run
  await pause(500)
  if (mine !== run) return
  for (const e of moves) {
    const to = { state: after[e.what], since: e.at, sentBack: e.what === 'fail' ? e.text : '' }
    if (e.what === 'take') to.worker = e.who
    plan({ card: e.card, who: e.who, to, at: e.at, said: `<em>${label}</em> ${time(e.at)}: ${esc(person(e.who))} ${verbs[e.what].replace('#', '#' + e.card)}` }, calm.matches ? 1300 : 560)
  }
  seen()
}
function buttons() {
  const light = document.body.hasAttribute('data-board-light')
  set(replayButton, (mode ? icon('stop') : icon('play')) + `<span>${mode === 'away' ? 'Skip' : mode ? 'Stop' : 'Replay'}</span>`)
  replayButton.setAttribute('aria-label', mode ? 'Go to now' : 'Replay the last moves')
  set(lightButton, icon(light ? 'moon' : 'sun'))
  lightButton.title = light ? 'Use the dark board' : 'Use the light board'
  lightButton.setAttribute('aria-label', lightButton.title)
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', light && !root.hidden ? '#e9edf2' : '#101011')
}
// The other light spreads from the button.
function relight() {
  const change = () => {
    document.body.toggleAttribute('data-board-light')
    localStorage.setItem('board-light', document.body.hasAttribute('data-board-light') ? '1' : '')
    buttons()
  }
  if (!document.startViewTransition || calm.matches) return change()
  const r = lightButton.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2
  document.documentElement.classList.add('b-relight')
  const wipe = document.startViewTransition(change)
  wipe.ready.then(() => document.documentElement.animate(
    { clipPath: [`circle(0 at ${x}px ${y}px)`, `circle(${Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y))}px at ${x}px ${y}px)`] },
    { duration: 620, easing: 'cubic-bezier(.6,0,.2,1)', pseudoElement: '::view-transition-new(root)' })).catch(() => {})
  wipe.finished.finally(() => document.documentElement.classList.remove('b-relight'))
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
  if (loading) return
  loading = true
  let fetched = false
  try {
    const [response] = await Promise.all([fetch('/api/board', tag ? { headers: { 'If-None-Match': tag } } : {}), listen()])
    const date = Date.parse(response.headers.get('Date'))
    if (date && Math.abs(date - Date.now()) > 5000) skew = date - Date.now()
    if (response.status !== 304) {
      const next = await response.json()
      if (!response.ok) throw new Error(next.error)
      tag = response.headers.get('ETag')
      fetched = !truth
      truth = next
    }
    trouble = ''
  } catch (error) {
    trouble = (error instanceof TypeError || error instanceof SyntaxError ? 'Boxdeck does not answer.' : error.message + '.') + (data ? ` This is how it was at ${time(load.good)}.` : ' Trying again.')
    if (!data && visible()) { heading.textContent = 'Board'; set(last, esc(trouble)) }
  }
  if (!trouble) load.good = Date.now()
  loading = false
  if (!truth) return
  if (fetched) {
    data = structuredClone(truth)
    render(false)
  }
  if (arrived && visible() && truth.cards.length) { arrived = false; return relive('away') }
  if (jobs || mode) { if (visible()) render() } else follow()
}
// What each worker does this second, if T3 Code runs them: a thread called "Worker 7: ..." or "App 7: ...".
async function listen() {
  if (!visible()) return
  try {
    const { agents } = await (await fetch('/api/mind/live')).json()
    doing = new Map()
    for (const { title, parentId, activity } of agents) {
      const id = !parentId && /\b(?:worker|app) (\d+):/i.exec(title)?.[1]
      if (id && activity?.label) doing.set(id, activity.label)
    }
  } catch {}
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
  if (button === replayButton) mode ? finish(false) : relive('replay')
  if (button === lightButton) relight()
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
let arrived = true, first = true
const arrive = () => { buttons(); drawn = false; arrived = true; if (data) finish(false); tick() }
addEventListener('hashchange', arrive)
document.addEventListener('visibilitychange', () => { if (data) finish(false); arrived = !document.hidden; tick() })
narrow.addEventListener('change', () => { if (data) finish(false) })
setInterval(() => { if (visible() && !jobs && !mode && data) render() }, 20000)
arrive()
