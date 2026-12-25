// The host displays this beside the microphone before the first recording.
export const jarvisPrivacy = "ElevenLabs receives your recording and the words to speak. TypeSafe receives your question and matching names. Boxdeck doesn't save recordings."

// A small pass-through-free worklet keeps recording independent of frame rate.
// Post 32 ms blocks, then flush the final partial block before disconnecting.
const recorder = `
class VoiceRecorder extends AudioWorkletProcessor {
  constructor() {
    super()
    this.samples = new Float32Array(512)
    this.count = 0
    this.port.onmessage = () => {
      this.port.postMessage(this.samples.slice(0, this.count))
      this.port.postMessage(null)
      this.done = true
    }
  }
  process(inputs) {
    if (this.done) return false
    const channel = inputs[0][0]
    if (channel) for (const value of channel) {
      this.samples[this.count++] = value
      if (this.count === this.samples.length) {
        this.port.postMessage(this.samples)
        this.count = 0
      }
    }
    return true
  }
}
registerProcessor('voice-recorder', VoiceRecorder)`

export function createJarvis({ tv = false, device = tv ? 'tv' : '', onState = () => {}, onLevel = () => {}, onAnswer = () => {} }) {
  if (!/^[a-zA-Z0-9_-]{1,96}$/.test(device || '')) throw new Error('Choose a device ID.')
  const controller = new AbortController()
  const { signal } = controller
  const audio = new Audio()
  let state = 'idle', level = 0, pending, expiry, events
  let context, meter, frame, capture, limit, loaded = false, operation = 0

  function change(next, detail = '') {
    if (signal.aborted) return
    state = next
    onState(next, detail)
  }
  function setLevel(value) {
    level = value
    if (!signal.aborted) onLevel(value)
  }
  function silence() {
    cancelAnimationFrame(frame)
    audio.onended = audio.onerror = audio.onplaying = null
    audio.pause()
    audio.removeAttribute('src')
    audio.load()
    setLevel(0)
  }
  function measure(samples) {
    let sum = 0
    for (const value of samples) sum += value * value
    if (samples.length) setLevel(Math.min(1, Math.sqrt(sum / samples.length) * 4))
  }
  function ready() {
    if (!context) {
      context = new AudioContext()
      meter = context.createAnalyser()
      meter.fftSize = 1024
      context.createMediaElementSource(audio).connect(meter).connect(context.destination)
    }
    return context.resume()
  }
  function rest() {
    change(pending ? 'confirming' : 'idle')
  }
  function failed(error) {
    if (!signal.aborted) change('error', error.message || 'Try a text question.')
  }

  async function request(path, body, headers = {}) {
    const pcm = body instanceof Int16Array
    const response = await fetch('/api/jarvis/' + path, {
      signal, method: body == null ? 'GET' : 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': pcm ? 'audio/pcm' : 'application/json', 'X-Jarvis-Device': device, ...headers },
      body: pcm ? body : JSON.stringify(body)
    })
    const data = await response.json()
    if (!response.ok) throw new Error(data.error || 'Check your connection and try again.')
    return data
  }

  async function play(answer) {
    if (signal.aborted || capture) return
    silence()
    if (!answer.audio) return rest()
    const current = operation
    try {
      await ready()
      if (signal.aborted || current !== operation) return
      const samples = new Float32Array(meter.fftSize)
      function sample() {
        meter.getFloatTimeDomainData(samples)
        measure(samples)
        frame = requestAnimationFrame(sample)
      }
      audio.onplaying = () => {
        change('speaking')
        cancelAnimationFrame(frame)
        sample()
      }
      audio.onended = () => { silence(); rest() }
      audio.onerror = () => { silence(); change('error', 'Audio is unavailable. Read the answer instead.') }
      audio.src = '/api/jarvis/say/' + encodeURIComponent(answer.id)
      await audio.play()
    } catch {
      if (current !== operation || signal.aborted) return
      silence()
      change('error', 'Allow audio playback or read the answer.')
    }
  }

  async function submit(path, body, headers) {
    if (signal.aborted || capture || ['thinking', 'requesting'].includes(state)) return
    const current = ++operation
    // Unlock output during the gesture, before awaiting the network.
    try { void ready().catch(() => {}) } catch { /* Text still works without Web Audio. */ }
    silence()
    const prompt = pending
    clearTimeout(expiry)
    pending = null
    change('thinking')
    try {
      let answer = await request(path, body, headers)
      // Only the exact answer to the prompt shown on this device can confirm.
      // No model decision or agent text can ever manufacture a yes.
      if (path === 'ask' && prompt && !signal.aborted && current === operation) {
        const word = answer.heard.trim().toLowerCase().replace(/[.!]$/, '')
        if (word === 'yes' || word === 'no') {
          answer = await request('confirm', { id: prompt.id, device, yes: word === 'yes' })
          answer.heard = word
        }
      }
      if (signal.aborted || current !== operation) return
      pending = answer.confirm
      if (pending) expiry = setTimeout(() => {
        pending = null
        if (state === 'confirming') change('idle', 'Confirmation expired. Ask again.')
      }, Math.max(0, pending.expiresAt - Date.now()))
      onAnswer(answer)
      await play(answer)
      return answer
    } catch (error) {
      if (current === operation) failed(error)
    }
  }

  function release() {
    clearTimeout(limit)
    if (!capture) return
    capture.stream.getTracks().forEach(track => track.stop())
    capture.source?.disconnect()
    capture.node?.disconnect()
    if (capture.node) capture.node.port.close()
    capture.resolve?.()
    capture = null
    setLevel(0)
  }
  // Keep the final fragment for commit. A slow uplink never stalls Stop.
  // The server verifies the prefix against the final recording before use.
  function streamInput(c) {
    if (!c.ticket || c.sending || c.resolve || c.used - c.sent < 4096) return
    const end = Math.min(c.used - 512, c.sent + 16000)
    c.sending = true
    request('listen', c.samples.subarray(c.sent, end), {
      'X-Jarvis-Stream': c.ticket, 'X-Jarvis-Offset': String(c.sent * 2)
    }).then(() => { c.sent = end; c.sending = false }).catch(() => { c.ticket = null })
  }
  async function start() {
    if (signal.aborted || capture || ['requesting', 'thinking'].includes(state)) return
    const current = ++operation
    silence()
    change('requesting')
    try {
      await ready()
      if (signal.aborted || current !== operation) return
      const stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true } })
      if (signal.aborted || current !== operation) {
        stream.getTracks().forEach(track => track.stop())
        return
      }
      const c = capture = { stream, samples: new Int16Array(320000), used: 0, phase: 0, sent: 0 }
      if (!loaded) {
        const url = URL.createObjectURL(new Blob([recorder], { type: 'text/javascript' }))
        try { await context.audioWorklet.addModule(url) } finally { URL.revokeObjectURL(url) }
        loaded = true
      }
      if (signal.aborted || c !== capture) return
      c.source = context.createMediaStreamSource(stream)
      c.node = new AudioWorkletNode(context, 'voice-recorder', { numberOfOutputs: 0 })
      c.node.port.onmessage = ({ data }) => {
        if (c !== capture) return
        if (!data) return c.resolve?.()
        measure(data)
        for (const value of data) {
          c.phase += 16000
          if (c.phase >= context.sampleRate && c.used < c.samples.length) {
            c.phase -= context.sampleRate
            c.samples[c.used++] = Math.round(Math.max(-1, Math.min(1, value)) * 32767)
          }
        }
        streamInput(c)
      }
      c.source.connect(c.node)
      limit = setTimeout(stop, 20000)
      change('listening')
      // A direct audio upload still works if the warm-up is unavailable.
      void request('listen', {}).then(({ stream }) => { c.ticket = stream }).catch(() => {})
    } catch (error) {
      release()
      change('error', error.name === 'NotAllowedError' ? 'Microphone blocked. Allow access or type a question.' : 'Microphone unavailable. Type a question.')
    }
  }
  async function stop() {
    const c = capture
    if (state === 'requesting') {
      operation++
      release()
      return rest()
    }
    if (!c?.node || c.resolve) return
    clearTimeout(limit)
    await new Promise(resolve => {
      c.resolve = resolve
      c.node.port.postMessage('stop')
      limit = setTimeout(resolve, 150)
    })
    if (signal.aborted || capture !== c) return
    release()
    if (c.used < 1600) return change('error', 'Try a longer question.')
    return submit('ask', c.samples.subarray(0, c.used), c.ticket ? { 'X-Jarvis-Stream': c.ticket } : {})
  }
  function listen() {
    if (signal.aborted || events) return
    events = new EventSource('/api/stream?device=' + encodeURIComponent(device))
    events.addEventListener('jarvis', event => {
      if (signal.aborted || state !== 'idle' || pending) return
      const answer = JSON.parse(event.data)
      onAnswer(answer)
      void play(answer)
    })
  }
  function dispose() {
    if (signal.aborted) return
    operation++
    clearTimeout(expiry)
    events?.close()
    controller.abort()
    release()
    silence()
    void context?.close()
  }
  const speaker = {
    play, listen, dispose,
    get state() { return state },
    get level() { return level }
  }
  if (tv) return speaker
  return Object.assign(speaker, {
    start, stop,
    ask: text => submit('ask', { text, device, reply: 'audio' }),
    confirm: (id, yes) => submit('confirm', { id, yes, device, reply: 'audio' }),
    devices: () => request('devices'),
    configure: settings => request('devices', settings)
  })
}
