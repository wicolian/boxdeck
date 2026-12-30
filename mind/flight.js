// How things move on the Board: one loop, springs, and goals that may move while something flies to them.
// A place is { x, y, w, h, s }: the middle of a card, its size and its scale. For a puffin y is the ground.
export const calm = matchMedia('(prefers-reduced-motion: reduce)')
export const sky = Object.assign(document.createElement('div'), { className: 'b-sky' })
sky.setAttribute('aria-hidden', 'true')
const wide = 64, tall = 74 // a puffin at scale 1
const things = new Set()
let frame = 0, before = 0
export const busy = () => things.size > 0

function step(t) {
  const dt = Math.min(.034, Math.max(.001, (t - before) / 1000))
  before = t
  const all = [...things].sort((a, b) => a.order - b.order)
  for (const thing of all) thing.look?.() // every measure first, every change after
  for (const thing of all) if (things.has(thing)) thing.step(dt)
  frame = things.size ? requestAnimationFrame(step) : 0
}
function join(thing) {
  things.add(thing)
  if (!frame) { before = performance.now(); frame = requestAnimationFrame(step) }
}
const clamp = (n, low, high) => Math.min(high, Math.max(low, n))
const mix = (a, b, e) => a + (b - a) * e
const ease = p => { const s = p ** .78; return s * s * (3 - 2 * s) } // leaves softly, arrives more softly
class Spring {
  constructor(k, c) { Object.assign(this, { k, c, at: 0, v: 0 }) }
  step(goal, dt) {
    for (let i = 0; i < 2; i++) { this.v += (-this.k * (this.at - goal) - this.c * this.v) * dt / 2; this.at += this.v * dt / 2 }
    return this.at
  }
  still(goal = 0) { return Math.abs(this.at - goal) < .004 && Math.abs(this.v) < .05 }
}
// The speed something already has carries over into its next trip, so a change of plan has no jerk.
function along(trip, goal, p) {
  const e = ease(p), t = trip.t / 1000, drift = t * Math.exp(-9 * t) * (1 - e)
  return { e, x: mix(trip.from.x, goal.x, e) + trip.vx * drift, y: mix(trip.from.y, goal.y, e) + trip.vy * drift - Math.sin(Math.PI * e) * trip.lift }
}

export class Bird {
  order = 1
  x = 0; y = 0; k = 1; vx = 0; vy = 0; face = 1; flip = 1
  lean = new Spring(170, 15)
  stretch = new Spring(300, 13)
  constructor(html) {
    this.el = document.createElement('span')
    this.el.innerHTML = html
    this.show('sleep')
  }
  show(pose) {
    this.pose = pose
    const name = `b-hand ${this.aloft ? 'b-aloft ' : ''}${pose}${this.flip < 0 ? ' b-right' : ''}`
    if (this.el.className !== name) this.el.className = name
  }
  // Out of the seat and into the sky, at the same spot.
  rise(from) {
    if (this.aloft) return
    this.aloft = true
    Object.assign(this, { x: from.x, y: from.y, k: from.w / wide, vx: 0, vy: 0 })
    sky.append(this.el)
    this.stretch.v += 2
    this.draw()
    join(this)
  }
  fly(goal, { lift, ms } = {}) {
    this.trip?.done(false)
    this.card = null
    const to = goal(), far = Math.hypot(to.x - this.x, to.y - this.y)
    this.show('fly')
    return new Promise(done => {
      this.trip = { goal, from: { x: this.x, y: this.y }, k: this.k, vx: this.vx, vy: this.vy, t: 0, done, ms: ms || clamp(400 + far * .62, 440, 980), lift: lift ?? clamp(16 + far * .1, 18, 84) }
      join(this)
    })
  }
  ride(card) { this.card = card; this.goal = null; this.show('fly') }
  look() { this.to = (this.trip?.goal || this.goal)?.() || this.to }
  step(dt) {
    let x = this.x, y = this.y, tilt = 0
    const trip = this.trip
    if (this.aloft) {
      if (trip) {
        trip.t += dt * 1000
        const p = Math.min(1, trip.t / trip.ms), at = along(trip, this.to, p)
        ;({ x, y } = at)
        this.k = mix(trip.k, this.to.w / wide, at.e)
        if (p === 1) { this.trip = null; this.goal = trip.goal; this.stretch.v -= 4.6; trip.done(true) }
      } else if (this.card) {
        ({ x, y } = this.card.edge())
        tilt = this.card.turn.at
      } else if (this.to) ({ x, y } = this.to)
      this.vx = mix(this.vx, (x - this.x) / dt, .5)
      this.vy = mix(this.vy, (y - this.y) / dt, .5)
      Object.assign(this, { x, y })
      if (!this.card) tilt = trip ? clamp(this.vx * .02, -17, 17) : 0
    }
    const speed = trip ? Math.min(.13, Math.hypot(this.vx, this.vy) / 9000) : 0
    this.lean.step(tilt, dt)
    this.stretch.step(speed, dt)
    if (!this.aloft) this.flip = 1
    else if (Math.abs(this.vx) > 90) this.flip = this.vx > 0 ? -1 : 1
    this.face += (this.flip - this.face) * Math.min(1, dt * 15)
    if (!this.aloft && this.stretch.still() && this.lean.still() && Math.abs(this.face - 1) < .02) {
      things.delete(this)
      this.el.style.transform = ''
      this.face = 1
      return
    }
    this.draw()
  }
  draw() {
    const s = clamp(this.stretch.at, -.3, .3), k = this.aloft ? this.k : 1
    this.el.style.transform = (this.aloft ? `translate3d(${this.x - wide / 2}px,${this.y - tall}px,0) ` : '') +
      `rotate(${this.lean.at}deg) scale(${k * (1 - s * .7) * this.face},${k * (1 + s)})`
    this.el.classList.toggle('b-right', this.face < 0)
  }
  hop(force = 3.4) { this.stretch.v += force; join(this) }
  // Into a seat of the page. The last bounce plays on there.
  sit(seat, pose) {
    this.trip?.done(false)
    this.trip = this.card = this.goal = this.to = null
    this.aloft = false
    this.flip = 1
    if (this.el.parentElement !== seat) seat.append(this.el)
    this.show(pose)
    if (!things.has(this)) this.el.style.transform = ''
  }
  rush() { this.stretch.at = this.stretch.v = this.lean.at = this.lean.v = 0; this.face = 1; this.trip?.done(false); this.trip = null; if (!this.aloft) { this.el.style.transform = ''; things.delete(this) } }
  leave() { this.trip?.done(false); things.delete(this); this.el.remove() }
}

// A card on its way: a copy flies, the real one keeps its new place open.
export class Carried {
  order = 0
  turn = new Spring(110, 11)
  vx = 0; vy = 0
  constructor(card, from, goal) {
    const to = goal(), far = Math.hypot(to.x - from.x, to.y - from.y)
    this.w = to.s === 1 ? to.w : from.w
    this.h = to.s === 1 ? to.h : from.h
    this.goal = goal
    this.to = to
    this.s = from.s * from.w / this.w
    Object.assign(this, { x: from.x, y: from.y })
    this.trip = { from: { x: from.x, y: from.y }, s: this.s, vx: 0, vy: 0, t: 0, ms: clamp(620 + far * .4, 740, 1060), lift: clamp(12 + far * .06, 14, 46) }
    this.small = this.s < .5 && to.s < .5
    this.card = card
    this.el = card.cloneNode(true)
    this.el.removeAttribute('data-card')
    this.el.lastChild.replaceChildren()
    this.el.className = 'b-card b-lifted'
    Object.assign(this.el.style, { width: this.w + 'px', height: this.h + 'px' })
    card.classList.add('b-away')
    sky.append(this.el)
    this.near = new Promise(done => { this.close = done }) // low enough to jump off
    this.landed = new Promise(done => { this.done = done })
    this.draw()
    join(this)
  }
  look() { this.to = this.goal() || this.to }
  step(dt) {
    const trip = this.trip
    trip.t += dt * 1000
    const p = Math.min(1, trip.t / trip.ms), at = along(trip, this.to, p)
    this.vx = mix(this.vx, (at.x - this.x) / dt, .4)
    Object.assign(this, { x: at.x, y: at.y })
    this.s = mix(trip.s, this.to.s, at.e) * (1 + .025 * Math.sin(Math.PI * at.e)) + (this.small ? .3 * Math.sin(Math.PI * at.e) : 0)
    this.turn.step(p < .74 ? clamp(-this.vx / 105, -6, 6) : 0, dt)
    if (p > .8) this.el.classList.add('b-down')
    if (p > .9) this.close()
    this.draw()
    if (p === 1 && (Math.abs(this.turn.at) < .3 && Math.abs(this.turn.v) < 8 || trip.t > trip.ms + 260)) this.rush()
  }
  draw() { this.el.style.transform = `translate3d(${this.x - this.w / 2}px,${this.y - this.h / 2}px,0) rotate(${this.turn.at}deg) scale(${this.s})` }
  // Where a puffin stands on the top edge.
  edge() {
    const a = this.turn.at * Math.PI / 180, x = this.w * .27 * this.s, y = (-this.h / 2 + 7) * this.s
    return { x: this.x + x * Math.cos(a) - y * Math.sin(a), y: this.y + x * Math.sin(a) + y * Math.cos(a) }
  }
  rush() {
    things.delete(this)
    this.card.classList.remove('b-away')
    this.el.remove()
    this.close()
    this.done()
  }
}
// Nobody looks, or someone pressed Stop: everything is where it belongs at once.
export function rush() { for (const thing of [...things]) thing.rush() }

// The other cards make room on the same kind of spring.
const settle = CSS.supports('transition-timing-function', 'linear(0, 1)')
  ? (() => {
    const spring = new Spring(130, 17), points = [0]
    for (let i = 1; i <= 44; i++) points.push(+spring.step(1, .72 / 44).toFixed(4))
    points[44] = 1
    return `linear(${points.join(',')})`
  })() : 'cubic-bezier(.3,1.15,.4,1)'
export function slide(element, from) {
  element.sliding?.cancel()
  const to = element.getBoundingClientRect()
  if (!to.width) return
  const x = from.x - to.x, y = from.y - to.y
  if (Math.abs(x) + Math.abs(y) < 1) return
  element.sliding = element.animate([{ transform: `translate(${x}px,${y}px)` }, { transform: 'none' }], { duration: 720, easing: settle })
}

// A merge lets a handful of signal flags fly.
export function burst(from, flags) {
  if (calm.matches) return
  for (let i = 0; i < 18; i++) {
    const bit = document.createElement('i')
    bit.className = 'b-bit'
    bit.innerHTML = `<svg viewBox="0 0 24 18">${flags[i % flags.length]}</svg>`
    sky.append(bit)
    const angle = -Math.PI * (.1 + .8 * Math.random()), force = 130 + Math.random() * 210, spin = Math.random() * 700 - 350, ms = 1100 + Math.random() * 700, size = .55 + Math.random() * .6
    const x0 = from.x + (Math.random() - .5) * from.w * .6, y0 = from.y - from.h / 2
    const path = Array.from({ length: 13 }, (_, n) => {
      const t = n / 12 * ms / 1000, drag = (1 - Math.exp(-2.2 * t)) / 2.2
      return { transform: `translate(${x0 + Math.cos(angle) * force * 1.5 * drag}px,${y0 + Math.sin(angle) * force * 1.9 * drag + 190 * t * t}px) rotate(${spin * t}deg) scale(${size})`, opacity: n < 9 ? 1 : (12 - n) / 4 }
    })
    bit.animate(path, { duration: ms, fill: 'both' }).finished.catch(() => {}).then(() => bit.remove())
  }
}
