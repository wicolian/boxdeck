// The deck's crew: one puffin per worker. The number on the chest is the worker's own.
// The pose is only a class on the element (work, look, wait, sleep, fly), see board.css.

const scarves = ['#e8483f', '#2f7de1', '#f2b01e', '#2ba66a', '#9a5be0', '#f0742b', '#14a3b8', '#e0559b']
const hats = [
  // sailor cap
  c => `<path fill="#eef1f6" d="M26 9c0-4 6-6.500 13-5.200 6.500 1.200 10 4.600 9 8.200l-1 2-21-3z"/>
    <path fill="#dfe5ee" d="M24.500 10.500c7 .4 15 1.800 23.200 4.700l-1.200 4.300c-7.500-2.900-15.200-4.300-22.800-4.500z"/><path fill="${c}" d="M24 13.200c7.700.2 15.300 1.600 22.900 4.500l-.4 1.500c-7.500-2.900-15.200-4.300-22.800-4.500z"/>`,
  // knitted watch cap
  c => `<path fill="${c}" d="M24.500 13C25 4.500 32 .8 39 2.200c7 1.400 11 7 9.500 15.300z"/><path fill="#0003" d="M31 3.500l-1 9M37 2l-.6 12M43 4l-.6 11.500" stroke="#0002" stroke-width="1.300"/>
    <path fill="${c}" stroke="#0002" stroke-width=".8" d="M23.500 11.600c8.600-.2 17.600 1.500 26 5.300l-1.300 4.700c-8.200-3.700-17-5.400-25.500-5.200z"/>`,
  // sou'wester
  () => `<path fill="#ffc93c" d="M27 12c0-6.500 5.500-10.200 12-9 6 1 9.800 5.600 9 12.500z"/><path fill="#eda81a" d="M20.500 14.200c-1.800-.6-1.600-2.800.4-3.200 10-1.700 21 .4 30.600 6.200 4.800 3 6.400 7.400 4.300 9-9.600-7.400-22-11.500-35.300-12z"/>
    <path fill="none" stroke="#fff6" stroke-width="1.400" stroke-linecap="round" d="M31 8c1.300-1.900 3.300-2.700 5.500-2.700"/>`,
  // captain's cap
  c => `<path fill="#eef1f6" d="M23 7.500c2-4.700 9.400-7 17.500-5.300C48 3.800 53 8.200 51.500 12.500l-3.300 3.200-23.700-4.400z"/><path fill="#1d2c4c" d="M24.500 10c8 .3 16 1.900 24 4.800l-1 4c-7.800-3-15.600-4.500-23.600-4.700z"/>
    <path fill="#101a30" d="M24 13.800c-4.300.2-7.300 1.800-8.300 4.300 5-1.200 10-1.200 15.300-.4z"/><circle cx="30.500" cy="12.700" r="2" fill="#f2b01e"/>`,
  // ear-tied headscarf
  c => `<path fill="${c}" d="M22.800 15.500C24 6 31.500 1.600 39 3.200c7.500 1.600 11.500 8 10.500 16.500-8.500-3.600-17.500-5-26.700-4.200z"/><path fill="${c}" d="M48.500 18c3.500-1.800 7.600-.6 9 2.400-2.800 1.400-6.300 1.400-9-.4zm0 1.500c2.800 1.200 4.300 4.200 3.600 7.200-2.600-1.200-4.200-3.900-4.400-6.700z"/>
    <g fill="#fff9"><circle cx="31" cy="9.500" r="1.300"/><circle cx="38" cy="7.500" r="1.300"/><circle cx="44" cy="12" r="1.300"/><circle cx="36" cy="13" r="1.300"/></g>`
]
const seat = id => /^\d+$/.test(id) ? Number(id) : [...id].reduce((n, c) => n + c.charCodeAt(0), 0)
export const scarf = id => scarves[seat(id) % scarves.length]

export function puffin(id, esc) {
  const color = scarf(id)
  const name = esc(id.length > 2 ? id[0].toUpperCase() : id)
  return `<svg class="puffin" viewBox="-6 -4 76 88" aria-hidden="true" style="--scarf:${color}">
  <ellipse class="p-shade" cx="36" cy="80" rx="19" ry="2.800"/>
  <g class="p-all">
    <g class="p-foot a"><path d="M28 71v6l-8 2.200c-1.300.4-1 1.900.2 1.900H32c1 0 1.600-.8 1.400-1.700L32 71z"/></g>
    <g class="p-foot b"><path d="M42 71v6l-7 2.200c-1.300.4-1 1.900.2 1.900H46c1 0 1.600-.8 1.400-1.700L46 71z"/></g>
    <g class="p-body">
      <path class="p-coat" d="M55 63l10 8.500c1 .9.200 2.200-1.100 2L49 72z"/>
      <path class="p-coat" d="M37 14c14 0 21.500 15 21.500 34C58.500 66 50 75.500 36 75.500S13.500 66 13.500 50C13.500 30 22 14 37 14z"/>
      <path class="p-rim" d="M44 17.500C53 22 57 34 57 48c0 14-5.500 22.500-14.500 25.300"/>
      <path fill="#fdfcf9" d="M31.500 40C43 40 48 49 48 57.500 48 68 41.500 73.800 32.500 73.800S16.500 68 16.500 57C16.500 48 21 40 31.500 40z"/>
      <text x="32" y="65.500" text-anchor="middle">${name}</text>
      <g class="p-far"><path class="p-wing" d="M19 45c-6 2-11.500 8-12.500 14-.4 2.200 2 3.200 3.800 1.700C15 57 19.500 53 22 49z"/>
        <g class="p-brush"><path fill="none" stroke="#c98a4b" stroke-width="3" stroke-linecap="round" d="M8 59L-.500 71"/><path fill="#cfd8e6" d="M-3 69.500l5 3.600-2.200 3.200-5-3.600z"/><path fill="var(--scarf)" d="M-5.200 72.700l5 3.600c-.8 3-3 4.600-5.600 4.300-.8-2.600-.7-5.400.6-7.900z"/></g>
        <g class="p-watch"><circle cx="5" cy="60" r="7" fill="#e9b949"/><circle cx="5" cy="60" r="5.200" fill="#fffdf6"/><path class="p-hand" d="M5 60V56" stroke="#1b2436" stroke-width="1.300" stroke-linecap="round"/><path d="M5 60h2.600" stroke="#1b2436" stroke-width="1.300" stroke-linecap="round"/><path d="M5 53v-2.600" stroke="#e9b949" stroke-width="2.600" stroke-linecap="round"/></g>
      </g>
      <g class="p-head">
        <path class="p-coat" d="M37 8c10.500 0 17 7.500 17 17.500C54 36 47 42 37 42S21 36 21 26 27 8 37 8z"/>
        <path fill="#f4f5f3" d="M32 14.500c8.500 0 13 5 13 11.500S40 38.500 32.500 38.500 21 33 21 26s4.500-11.500 11-11.500z"/>
        <path fill="#cfd6de" d="M44.800 24c.8 7-4 14.300-12.300 14.500 4.700-1.700 9-6 9.500-13.500z"/>
        <path fill="#46597c" d="M25.500 17C20 16.500 16.500 18 14 20.500l2.500 14c3.500 1.300 7.500 1.300 10.500.2z"/>
        <path fill="#ffd45e" d="M16 19c-1.300.7-2.400 1.600-3.300 2.600l2.300 12.200c1.200.6 2.400 1 3.700 1.200z"/>
        <path fill="#ff6a2b" d="M13.300 21C7.500 23 3.500 27 1.500 32c-.4 1.200.5 2 1.700 1.900 4.300-.2 8.500 0 12.800 1z"/>
        <path fill="#ff8f4a" d="M13.300 21C9 22.500 5.800 25 3.500 28.300c3.500-1.800 7-2.800 10.700-3.100z"/>
        <path fill="none" stroke="#a83a10" stroke-width="1.200" stroke-linecap="round" d="M4 31.800c7-2.600 14-3 21-1.300"/>
        <path fill="#ffb03a" d="M25.500 28.500c1.700-.3 3 .6 3 2s-1.500 2.300-3.200 1.900z"/>
        <g class="p-eye"><path fill="#33435f" d="M33 14.800l3.200 6-6.300-.2zM29 28.200h8l-4 2.200z"/><circle cx="33" cy="24.300" r="4.400" fill="#ff6a2b"/><circle cx="33" cy="24.300" r="3.300" fill="#131b2b"/><circle cx="31.900" cy="23.100" r="1.150" fill="#fff"/></g>
        <path class="p-shut" d="M28.500 24.500c2 2.400 6.500 2.600 9 .2"/>
        <g class="p-hat">${hats[seat(id) % hats.length](color)}</g>
        <g class="p-glass"><g transform="translate(1 -6) rotate(5 20 25)"><path fill="#2a3a58" d="M13 20.500l13-1 .6 8.400-12.600 1z"/><path fill="#e9b949" d="M-1 20l14-1.300.9 11.600-14 1.200z"/><path fill="#b9862a" d="M10.500 18.900l2.700-.2.900 11.600-2.700.2z"/><ellipse cx="-.5" cy="25.700" rx="2" ry="5.800" fill="#bfe6ff"/><path class="p-glint" stroke="#fff" stroke-width="1.300" stroke-linecap="round" d="M-1.300 23l.6 3"/></g></g>
      </g>
      <path fill="var(--scarf)" d="M18.500 38.500c10 5 24 5 35.500-.5l1.200 5c-12 6-27 6-37.500.8z"/><path fill="#0002" d="M17.700 43.800c10.500 5.200 25.500 5.200 37.500-.8l-.4-1.700c-12 5.700-26.500 5.700-37.500.8z"/>
      <path class="p-tail" fill="var(--scarf)" d="M47 43l7.500-2.600 5.500 11-6 1.600z"/>
      <g class="p-near"><path class="p-wing" d="M50 44c5 4 8.500 12 7.500 20-.3 2.600-3 3-4.800 1C48 60 46 52 46 46z"/></g>
    </g>
  </g>
  <g class="p-zz"><text x="50" y="16">z</text><text x="58" y="6">z</text></g>
</svg>`
}
