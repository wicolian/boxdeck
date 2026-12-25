# Ask Boxdeck out loud

Ask “Who needs me?” or “What's running?” The server builds short answers from Mind, usage and the machine sampler. “Show the galaxy” returns a shape for the current screen. “Tell the Check search 0 agent to run the tests” returns a question. Nothing goes to T3 until you confirm it on the same device.

Choose **Jarvis** in the top bar or the voice icon beside the map controls on a phone. Type a question, or tap the microphone to start and tap stop to finish. Under Voice settings, choose your voice, announcements and quiet hours.

## Before you use the microphone

ElevenLabs receives the recording and the sentence to speak. TypeSafe receives the words of the question. Names from the search index stay on the server during matching. The spoken answer or confirmation can include the title and project. Boxdeck keeps audio in memory and saves no recordings. Each service has its own retention policy. Apple handles dictation when you use the Shortcut.

Use HTTPS on the device. Set `jarvis.httpsUrl` to the secure deck origin, including a nonstandard port if needed. The HTTP page offers that address instead of recording. Only an HTTPS origin without credentials, query, path or fragment is accepted. Typing still works over HTTP. Set the following fields under `jarvis` in the server configuration as needed. These paths and the daily budget are the defaults.

```json
{
  "jarvis": {
    "elevenLabsEnv": "~/.config/elevenlabs.env",
    "typeSafeEnv": "~/.config/typesafe.env",
    "dailyUsd": 1,
    "tokens": []
  }
}
```

Use private files readable only by the server account. Put `ELEVENLABS_API_KEY` and `TYPESAFE_API_KEY` in their respective files as single `NAME=value` lines. Changes to this configuration apply at server startup. No provider key belongs in a client. The server uses [Scribe v2 Realtime](https://elevenlabs.io/docs/api-reference/speech-to-text/v-1-speech-to-text-realtime), batch Scribe if realtime permission is missing, [Flash v2.5 streaming speech](https://elevenlabs.io/docs/api-reference/text-to-speech/stream) and [Jev System One](https://api.typesafe.ai/docs) with `jev-latest`.

The daily limit is a local estimate in US dollars. The server reserves the cost before each call and saves the total with speaker preferences in `jarvis.json` beside the configuration. It includes failed and abandoned requests. At the next local midnight the allowance resets. A value of zero turns off paid calls. When a request would exceed the allowance, the answer explains the limit. Type a basic question to get a local text answer. The server cannot transcribe an unheard question or authorize new actions without the decision service.

For budgeting, a prepared recording reserves 30 seconds of Scribe, a decision request reserves $0.0002, and Flash reserves $0.04 per thousand characters. The first listen also reserves $0.0004 once to classify common read phrases. A typical 50-character answer with one decision reserves about $0.004. Longer answers and announcements on several devices use more. This estimate cannot enforce a provider invoice limit. See [ElevenLabs pricing](https://elevenlabs.io/pricing/api) and [Jev pricing](https://typesafe.ai/pricing).

## What you can ask

| Say | Intent |
| --- | --- |
| Who needs me? | `who_needs_me` |
| What is waiting for my review? | `reviews_waiting` (counts only) |
| What is running? | `whats_running` |
| How is Check search 0 doing? | `thread_status` |
| How much quota is left? | `limits_left` |
| How healthy is the machine? | `machine_health` |
| What finished? | `what_finished` |
| What did usage cost? | `cost`, past 30 days |
| Find Atlas | `find` |
| Open Atlas | `open_object` |
| Show the black hole | `show_shape` |
| Tell the Check search 0 agent to run the tests | `tell_agent` |
| Start an agent in Atlas called Review to review the changes | `start_agent` |
| Stop the Check search 0 agent | `stop_agent` |

Say distinctive words from the title in order. Punctuation becomes spaces. Include the project to narrow the search. For two or three close results, say “the second one” or another listed number within 20 seconds on the same device. Selection never confirms a task. A new readback gives you 20 seconds to say yes. With more matches, add another word.

Jev classifies the question, while the server matches names to IDs. The probability threshold is 0.60 for reads and 0.85 for actions. The owner can say “Tell the calendar agent to compare the last two reports” or “Start an agent in Atlas to investigate the flicker”. Messages can contain up to 300 characters. T3 gets a voice-message label followed by the exact message in the readback. Merge, push, deploy, delete, settle, payments, contacting people and settings changes are refused. Custom tasks also need a positive safety decision from Jev. Check the project, title and message before you confirm.

By default, a Shortcut can read and request preset tasks. The presets are “run tests”, “run the tests”, “review the changes”, “report status”, “summarize progress”, “reply with ready” and “reply with done”. An owner can explicitly allow custom messages and interrupts for one token by moving it from `jarvis.tokens` to `jarvis.shortcuts` as an object with `token` and `act: true`. Keep the preset-only scope on shared devices.

Ask “How is Notebook?”, “Which disk is full?”, “What is eating memory?” or “What is running on Studio?”. When the Mind machines API is installed, Jarvis uses its owner summary, including per-machine process counts and top memory consumers. On earlier decks it can only read sampled percentages. An offline machine or unavailable reading is named explicitly.

Start and send use the local `t3` CLI, with the task on standard input. New agents inherit the project's model unless both `jarvis.provider` and `jarvis.model` are set. Use the same T3 environment for Mind and the CLI. Resolve pending input in T3.

Stop uses the T3 MCP tool `t3_thread_interrupt` with a specific top-level run ID. It needs a local HTTP `jarvis.t3McpUrl` ending in `/mcp` and a private `jarvis.t3McpEnv` file containing an authorized `T3_MCP_TOKEN` bearer value. Without this connection, stop directs you to T3. If T3 gives no receipt, check the thread before retrying. The first request may already have reached it.

## Client and API

Import `createJarvis` and `jarvisPrivacy` from `/assets/mind/jarvis.js`. Display `jarvisPrivacy` next to the microphone before its first use. Give each browser a stable random device ID. Bind `start()` and `stop()` to recording controls, `ask(text)` to text input, and `confirm(id, yes)` to explicit confirmation. An exact spoken “yes” or “no” in the next recording also answers the pending prompt. Call `dispose()` on unmount.

```js
const voice = createJarvis({ device, onState, onAnswer, onLevel })
voice.listen() // optional announcements through the existing stream
```

`onState(state, detail)` reports `idle`, `requesting`, `listening`, `thinking`, `speaking`, `confirming` (waiting for yes) or `error`. `onLevel(value)` reports the microphone or playback level from 0 to 1, with zero at rest. Read `state` and `level` directly if needed. `onAnswer(reply)` receives the text before playback, including any fallback notice. Show that text when audio is blocked. `devices()` reads settings and `configure(settings)` updates them. Legacy paired speakers use `createJarvis({tv:true, onState, onAnswer, onLevel})` for playback only. A display cookie cannot use any voice route, even alongside an owner session.

All paths below start with `/api/jarvis/`. Use same-origin owner credentials. Browser device IDs use 1 to 96 letters, digits, underscores or hyphens.

| Method and path | Contract |
| --- | --- |
| `POST listen` | Optional, at recording start. Send `X-Jarvis-Device` and an empty JSON object. Returns `{ready,stream}`. While recording, send PCM chunks here with `X-Jarvis-Stream` and `X-Jarvis-Offset` (byte position). Leave the last fragment for ask. Up to four private Scribe connections, unused ones close after 22 seconds. |
| `POST ask` | JSON `{text,device,reply}` or raw `audio/pcm` with `X-Jarvis-Device`. Mono signed 16-bit little endian at 16 kHz, 0.1 to 20 seconds. Send the complete recording even after streaming, with the same stream header. The server verifies the prefix and commits only the remaining bytes. Reply is `audio` by default or `text`. |
| `GET say/{id}` | Single-use, session-bound MP3 stream, available for 60 seconds when `audio` is true. |
| `POST confirm` | JSON `{id,yes,device,reply}`. Use the confirmation ID, a boolean, and the original device or matching device header. Valid for 20 seconds once. A new proposal replaces the old one. Wrong, expired and replayed confirmations return 409. |
| `GET devices` | Returns `{devices:[{id,name,speak}],all,voice,quietStart,quietEnd,day,estimatedUsd,demo}` and optional `httpsUrl` with the configured HTTPS origin. |
| `POST devices` | Update `{id,name,speak}` or any global preferences `{all,voice,quietStart,quietEnd}`. Returns updated settings. |

Ask and confirm return `{id,heard,intent,confidence,say,audio,timings}`. Optional fields are `notice`, `open:{id,url}`, `shape` (`brain`, `galaxy`, `helix` or `blackHole`) `choices` (numbered labels in order) and `confirm:{id,summary,project,message,expiresAt}`. Expiry is Unix milliseconds. Timings include the applicable `speechMs`, `decisionMs`, `answerMs` and `totalMs`. Synthesis starts on the separate GET.

To reduce latency, Jev classifies ten common read phrases while the first microphone connects. Each request still reads current data. The server can reuse the same session’s read classification for five minutes and identical spoken read replies in the same voice for two minutes. It never reuses action decisions or confirmation audio. These bounded caches stay in memory. Your browser and network add their own playback delay.

Announcements are off until enabled. The most recently enabled connected speaker gets new requests for input and finishes of work asked about in the last 24 hours. Set `all` to true for one stream per enabled device. Quiet hours default to midnight through 08:00 server time. Set equal start and end hours to disable quiet hours. Select George (default), Eldrin, Daniel or Aoife in `voice`. Daniel has a steady British delivery. Aoife is an Irish professional voice from the ElevenLabs library. Availability depends on your account. Clients that already read `/api/stream?device=...` can pass each `jarvis` event's parsed JSON to `play(reply)` directly. A TV uses its paired ID. Announcements say only the project and event. TVs cannot ask or confirm. Read-only tokens have no voice access.

## iPhone Shortcut

1. Make a separate random secret in a password manager with the prefix `bdj_` and at least 32 random bytes encoded as hex. Add it only to `jarvis.tokens` on the server. Use a different token per phone. Remove it there to revoke it and reload the server configuration at the next planned restart. Anyone holding this token can propose and confirm its allowed agent actions.
2. In Shortcuts, create **Jarvis**. Add **Dictate Text**. Add **Get Contents of URL** with your private HTTPS deck address and `/api/jarvis/ask`. Choose POST, set the Authorization header to `Bearer ` followed by that phone's secret, and use a JSON body. Set `text` to Dictated Text, `device` to a stable ID such as `my-phone` and `reply` to `audio`.
3. Save the dictionary as **Answer**. If **audio** is true, use **Get Dictionary Value** for **id**, then **Get Contents of URL** on `/api/jarvis/say/` followed by that ID with the same Authorization header. Add **Play Sound**. Otherwise show **say** and **notice** with **Show Result**.
4. If **Answer** contains **choices**, repeat the ask step with the spoken number from this phone. If **Answer** contains **confirm**, get the nested **id**. After playback, dictate once more. Only for an exact “yes” send JSON to `/api/jarvis/confirm` with that ID, the same device, boolean `yes` set to true and the same header. Send false to cancel. Repeat step 3 with this response. An expired prompt requires a new request.
5. Say “Hey Siri, Jarvis” or select **Shortcut** under **Settings > Action Button** and choose **Jarvis**. Keep this shortcut private. See [Apple's guide to Get Contents of URL](https://support.apple.com/guide/shortcuts/apd58d46713f/ios).

## Offline demo

Set `BOXDECK_DEMO=1` with a scratch configuration. Voice uses invented Mind data. An audio upload stands for “Who needs me?” and text uses local rules. Playback is off and confirmation never contacts T3. No speech or decision service is called.
