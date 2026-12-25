import { createJarvis, jarvisPrivacy } from './jarvis.js'
import { openMindResult } from './views-mind.js'

const trigger = document.getElementById('voice-open')
const dialog = document.createElement('dialog')
dialog.className = 'bd-sheet voice-sheet'
dialog.id = 'voice-dialog'
dialog.setAttribute('aria-labelledby', 'voice-title')
const icon = path => `<svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="${path}"/></svg>`
const mic = icon('M9 5a3 3 0 0 1 6 0v7a3 3 0 0 1-6 0zM5 11v1a7 7 0 0 0 14 0v-1M12 19v3')
const send = icon('M12 20V4M5 11l7-7 7 7')
const stop = icon('M6 6h12v12H6z')
dialog.innerHTML = `
  <header>
    <h2 id="voice-title">Ask Jarvis</h2>
    <button class="bd-button" data-options aria-label="Voice settings" aria-expanded="false" aria-controls="voice-options">${icon('M3 7h4m4 0h10M3 17h10m4 0h4M7 5h4v4H7zM13 15h4v4h-4z')}</button>
    <button class="bd-button" data-close aria-label="Close Jarvis">${icon('M5 5l14 14M5 19L19 5')}</button>
  </header>
  <section id="voice-options" hidden></section>
  <div id="voice-main">
    <p id="voice-heard" hidden></p>
    <div id="voice-answer" role="status"></div>
    <div id="voice-steps"></div>
    <form class="voice-input">
      <input id="voice-question" type="text" autocomplete="off" maxlength="500" placeholder="Ask about your work" aria-label="Question or request">
      <button class="bd-button primary" type="submit" aria-label="Send question">${send}</button>
      <button class="bd-button" type="button" data-talk aria-label="Start recording">${mic}</button>
    </form>
    <p id="voice-secure" hidden></p>
    <p id="voice-privacy"></p>
  </div>
  <p class="voice-note" role="status"></p>`
document.body.append(dialog)
const get = selector => dialog.querySelector(selector)
const question = get('input')
const talk = get('[data-talk]')
const form = get('form')
const submit = get('[type=submit]')
const options = get('#voice-options')
const settings = get('[data-options]')
const main = get('#voice-main')
const title = get('h2')
const answer = get('#voice-answer')
const steps = get('#voice-steps')
const heard = get('#voice-heard')
const note = get('.voice-note')
const secure = get('#voice-secure')
const privacy = get('#voice-privacy')
const https = location.protocol === 'https:'
const canRecord = https && !!navigator.mediaDevices?.getUserMedia && typeof AudioWorkletNode !== 'undefined'
let client, prefs, pending, expiry, notice, listening = false, following = false
function deviceID() {
  const key = 'boxdeck.voiceDevice'
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
  try {
    const stored = localStorage.getItem(key)
    if (stored && /^[\da-f]{32}$/.test(stored)) return stored
    localStorage.setItem(key, id)
  } catch {}
  return id
}
const device = deviceID()
function disclosure() {
  privacy.textContent = prefs?.demo ? 'Demo mode. No audio leaves this device and no actions run.' : jarvisPrivacy
  secure.hidden = canRecord
  if (canRecord) return
  secure.replaceChildren()
  if (!https && prefs?.httpsUrl) {
    const url = new URL(prefs.httpsUrl)
    if (url.protocol === 'https:' && !url.username && !url.password) {
      const link = document.createElement('a')
      link.href = url.origin + '/' + (location.hash || '#/mind')
      link.textContent = url.host
      secure.append('For voice, open ', link)
      return
    }
  }
  secure.textContent = https ? 'Microphone unavailable. Type your question.' : 'Voice needs HTTPS. You can still type.'
}
function controls(state = client?.state) {
  const capture = state === 'listening' || state === 'requesting'
  const thinking = state === 'thinking'
  question.disabled = capture || thinking
  submit.hidden = capture || (canRecord && !question.value.trim())
  submit.disabled = thinking || !question.value.trim()
  talk.hidden = !canRecord || !!question.value.trim() && !capture
  talk.disabled = thinking
  talk.innerHTML = capture ? stop : mic
  talk.setAttribute('aria-label', state === 'requesting' ? 'Cancel recording' : capture ? 'Finish recording' : 'Start recording')
  form.dataset.state = state || 'idle'
  question.placeholder = capture ? (state === 'requesting' ? 'Waiting for microphone…' : 'Listening…') : pending ? 'Type yes or no' : 'Ask about your work'
  settings.disabled = capture || thinking || !!pending
  for (const button of steps.querySelectorAll('button')) button.disabled = capture || thinking
}
function onState(state, detail) {
  trigger.dataset.state = state
  if (!dialog.open) return
  controls(state)
  const activity = { requesting: 'Allow microphone access to speak.', listening: 'Tap stop when you finish.', thinking: 'Checking…', speaking: 'Speaking…' }
  note.toggleAttribute('data-warning', state === 'error' || !!detail || !!notice)
  note.textContent = detail || activity[state] || notice || ''
}
function action(label, click, primary = false) {
  const button = document.createElement('button')
  button.className = 'bd-button' + (primary ? ' primary' : '')
  button.textContent = label
  button.onclick = click
  steps.append(button)
}
function resetSteps() {
  steps.replaceChildren()
  clearTimeout(expiry)
  pending = null
}
function openResult(result) {
  following = true
  dialog.close()
  if (result.intent === 'reviews_waiting') location.hash = '/reviews'
  else openMindResult(result.open?.id, result.shape)
}
function showReply(result) {
  if (!dialog.open) return
  resetSteps()
  notice = result.notice || ''
  heard.hidden = !result.heard
  heard.textContent = result.heard
  answer.textContent = result.say
  pending = result.confirm
  if (pending) {
    const { id, expiresAt } = pending
    function confirm(yes) {
      if (pending?.id !== id || Date.now() >= expiresAt) return
      resetSteps()
      client.confirm(id, yes)
    }
    action('Yes', () => confirm(true), true)
    action('Cancel', () => confirm(false))
    expiry = setTimeout(() => {
      resetSteps()
      note.textContent = 'Confirmation expired. Ask again.'
      controls()
    }, Math.max(0, expiresAt - Date.now()))
  } else if (result.choices?.length) {
    result.choices.forEach((label, i) => action(String(i + 1), () => ask(String(i + 1))))
  } else if (result.intent === 'reviews_waiting') {
    action('Open reviews', () => openResult(result))
  } else if (result.shape || result.intent === 'open_object') {
    if (result.shape || /^(thread|machine|project):/.test(result.open?.id)) openResult(result)
  } else if (/^(thread|machine|project):/.test(result.open?.id)) {
    action('Open ' + result.open.id.split(':')[0], () => openResult(result))
  }
}
function ask(text) {
  if (!text.trim()) return
  question.value = ''
  resetSteps()
  client.ask(text.trim())
}
function setup() {
  client = createJarvis({
    device, onState, onAnswer: showReply,
    onLevel: value => form.style.setProperty('--speech-level', value.toFixed(3))
  })
  listening = false
  if (prefs?.devices.some(d => d.id === device && d.speak)) {
    client.listen()
    listening = true
  }
}
function connect() {
  client?.dispose()
  setup()
}
async function preferences() {
  const instance = client
  try {
    const data = await instance.devices()
    if (client !== instance) return
    prefs = data
    const enabled = prefs.devices.some(d => d.id === device && d.speak)
    if (enabled && !listening) { instance.listen(); listening = true }
    if (!enabled && listening && !dialog.open) connect()
    if (dialog.open) {
      disclosure()
      if (!options.hidden && !options.querySelector('form')) showOptions(true)
    }
  } catch {
    if (client === instance && dialog.open) note.textContent = 'Could not load voice settings. Try again.'
  }
}
function showOptions(open) {
  settings.setAttribute('aria-expanded', String(open))
  main.hidden = open
  options.hidden = !open
  title.textContent = open ? 'Voice settings' : 'Ask Jarvis'
  note.textContent = ''
  note.removeAttribute('data-warning')
  if (!open) return
  if (!prefs) {
    options.textContent = 'Voice settings unavailable. Close and reopen Jarvis.'
    return
  }
  const speaker = prefs.devices.find(d => d.id === device)
  options.innerHTML = `
    <form>
      <label>Voice<select name="voice" class="bd-field">${['George','Daniel','Aoife','Eldrin'].map(name => `<option>${name}</option>`).join('')}</select></label>
      <label><input role="switch" type="checkbox" name="speak"> Announce on this device</label>
      <label><input role="switch" type="checkbox" name="all"> Speak on all enabled devices</label>
      <fieldset><legend>Quiet hours on the server</legend>
        <label>From <input class="bd-field" name="start" type="time" step="3600" required></label>
        <label>Until <input class="bd-field" name="end" type="time" step="3600" required></label>
      </fieldset>
      <footer><button class="bd-button" type="button">Back</button><button class="bd-button primary" type="submit">Save settings</button></footer>
    </form>`
  const editor = options.querySelector('form')
  const fields = editor.elements
  const hour = h => String(h).padStart(2, '0') + ':00'
  fields.voice.value = prefs.voice
  fields.speak.checked = !!speaker?.speak
  fields.all.checked = prefs.all
  fields.start.value = hour(prefs.quietStart)
  fields.end.value = hour(prefs.quietEnd)
  editor.querySelector('[type=button]').onclick = () => showOptions(false)
  editor.onsubmit = async e => {
    e.preventDefault()
    const instance = client
    const save = editor.querySelector('[type=submit]')
    save.disabled = true
    note.textContent = 'Saving…'
    try {
      const next = await instance.configure({
        id: device, name: speaker?.name || 'This browser', speak: fields.speak.checked,
        all: fields.all.checked, voice: fields.voice.value,
        quietStart: parseInt(fields.start.value, 10), quietEnd: parseInt(fields.end.value, 10)
      })
      if (instance !== client) return
      prefs = next
      connect()
      showOptions(false)
      note.textContent = 'Voice settings saved.'
    } catch { note.textContent = 'Could not save settings. Try again.' }
    finally { save.disabled = false }
  }
}
trigger.onclick = () => {
  resetSteps()
  showOptions(false)
  question.value = ''
  notice = ''
  heard.hidden = true
  answer.textContent = ''
  action('Who needs me?', () => ask('Who needs me?'))
  action('What’s running?', () => ask("What's running?"))
  disclosure()
  controls()
  dialog.showModal()
  if (matchMedia('(pointer: fine)').matches) question.focus()
  preferences()
}
form.onsubmit = e => { e.preventDefault(); ask(question.value) }
question.oninput = () => controls()
talk.onclick = () => {
  if (['requesting', 'listening'].includes(client.state)) {
    client.stop()
    return
  }
  if (!pending) steps.replaceChildren()
  client.start()
}
settings.onclick = () => showOptions(options.hidden)
get('[data-close]').onclick = () => dialog.close()
dialog.addEventListener('click', e => {
  if (e.target !== dialog) return
  const bounds = dialog.getBoundingClientRect()
  if (e.clientX < bounds.left || e.clientX > bounds.right || e.clientY < bounds.top || e.clientY > bounds.bottom) dialog.close()
})
dialog.addEventListener('close', () => {
  resetSteps()
  if (!following) connect()
  following = false
})
window.addEventListener('hashchange', () => { if (dialog.open) dialog.close() })
window.addEventListener('pagehide', () => { client.dispose(); resetSteps() })
window.addEventListener('pageshow', e => { if (e.persisted) connect() })
setup()
preferences()
