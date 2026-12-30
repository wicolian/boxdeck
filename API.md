# Boxdeck API

The API is on the same origin as the deck. All endpoints except `/api/health`
need either the deck cookie, Basic authentication, or a bearer token. Create a
token with `boxdeck token new`, keep it in an environment variable, and send it
as `Authorization: Bearer $TOKEN`.

Current toolchain and platform compatibility details are maintained in
[docs/stack.md](docs/stack.md).

The additive config fields are:

```json
{
  "tokens": [],
  "readOnlyTokens": [],
  "fleetToken": "same-private-token-on-every-box",
  "boxes": [{"name":"old-thinkpad","url":"http://thinkpad:8100","token":"..."}],
  "allowRun": false,
  "apps": []
}
```

`boxdeck token list` shows only token prefixes. `boxdeck token revoke PREFIX`
removes one matching token. A token is printed in full only by `token new`.
`boxdeck token new [LABEL]` can store a label that `token list` shows.

### Read-only tokens

`boxdeck token new --read-only [LABEL]` makes a read-only token for a wall
screen, a TV or any other device that only shows status. It starts with `bdr_`
and is stored in `readOnlyTokens`, not in `tokens`. `token list` marks it
`read-only`, and `token revoke PREFIX` removes it.

A read-only token can only send `GET` or `HEAD` to exactly these paths:

- `/api/boxes`
- `/api/agents`
- `/api/usage`
- `/api/usage/all`
- `/api/health`
- `/api/github`
- `/api/mind`, `/api/mind/live`, `/api/limits`, `/api/ontology`
- `/api/history`, `/api/events` (machine JSON only), `/api/cost`, `/api/mind/machines`

Every other request with a read-only token gets `403`. This includes `/api/run`, all `POST`,
`PUT` and `DELETE` requests, websocket upgrades, `/api/pair*`, `/api/connect`,
alerts and alert actions, `/mcp`, `/cdp` (also `?token=`), files, the terminal
and the HTML pages. A binary older than this feature does not know
`readOnlyTokens`, so it rejects these tokens instead of giving them full power.

```sh
curl -sS -H "Authorization: Bearer $READ_ONLY_TOKEN" "$BOXDECK_TO/api/agents"
```

## Mind

These reads return JSON with Unix millisecond timestamps. GET is sufficient.
The Mind endpoints use the same owner credentials as other deck reads.
A TV can read the summary, live feed, limits, history, machine events, cost
and ontology counts. Thread detail, search and individual objects require
owner access. Read-only tokens keep their original restrictions on the
general stream. A paired TV receives only Mind events on that stream.

| Request | Answer |
|---|---|
| `GET /api/mind` | Snapshot time `t`, `titlesHidden`, `source` (t3, none or demo), `counts` for threads, runs, steps and subagents, `projects` and `threads`. Supports gzip and conditional GET with the returned ETag. |
| `GET /api/mind/live` | `t`, `stale`, `titlesHidden`, active `agents`, input requests in `needsYou`, and up to eight recent completions in `finished`. Poll every two seconds or listen for the `mind` event on `/api/stream`. |
| `GET /api/mind/thread?id=t0` | Thread fields plus `parent`, `children`, `stepsRecent` (up to 20 newest first), `pullRequests` and `openUrl`. An empty URL means no T3 deep link is available. |
| `GET /api/limits` | `t` and `accounts` with ID, label, provider, plan, state, source, last successful `checkedAt` and windows. Each window gives `id`, `label`, `usedPct`, `resetsAt` and `durationMs`. |
| `GET /api/history` | Up to 4,096 in-memory samples across machines, oldest first. Each has `at`, `box`, `online`, `latencyMs`, `cpuPct`, `memPct` and `diskPct`. Missing measurements are null. Latency measures the HTTP probe from this deck. |
| `GET /api/events?limit=50` | Newest machine events first, up to 500. Each has `at`, `box`, `severity` and `message`. Include the limit parameter or request JSON explicitly. The bare route remains the alert stream for existing clients. |
| `GET /api/cost` | Estimated USD for 30 days, grouped into `rows` by `machine` and `model`, plus `unavailable` machines. Uses the same session logs and pricing as usage. |
| `GET /api/ontology` | Counts by object and link type. |
| `GET /api/ontology/search?q=running` | Up to 30 matching objects in `results`. Search by ID, name or state. |
| `GET /api/ontology/object?id=thread:t0` | One object with its links. Pass the ID from a search result. Matching accounts also include limits. |

Projects have an ID, name and thread count. A thread carries its ID, title,
projectId, parentId, account, model, createdAt, updatedAt, state, run and step
counts, and a breakdown of step kinds. A live agent includes its threadId,
projectId, parentId, title, account, model, machine, startedAt and activity.
The activity contains a kind, a fixed label and a start time called `since`.
Neither activities nor recent steps contain command text, prompts or output.

Set `t3Path` in the deck config to override `~/.t3/userdata/statev2.sqlite`.
The server opens it read-only and checks thread timestamps and step counts
every 15 seconds after the initial scan. The initial source is `none` until
a compatible snapshot loads. The live reader runs independently. If a read
fails, it retains the last good time and marks the response stale.

`GET /api/board` and `GET /api/board/history` read the shared work list set as `board`
in the deck config. See [Board](docs/board.md) for the fields and the file.

The graph connects projects, threads, runs, agents, accounts, models, machines
and PRs. Follow `fromId` and `toId` on the contains, spawned, ran, usedAccount,
usedModel, runsOn and opened links. The read-only MCP tools `ontology`,
`ontology_search` (argument `q`) and `ontology_object` (argument `id`) return
the same answers. MCP still requires owner access.

Boxdeck discovers the default Claude and Codex homes, CODEX_HOME, additional
login folders matching `~/.claude*` and `~/.codex*`, and matching T3 provider
IDs. To name another account, add an entry to the config and restart the deck.

```json
{"accounts":[{"id":"studio","label":"Studio","provider":"claude","path":"~/.claude-studio"}]}
```

Use `claude` or `codex` and a unique ID per folder. Boxdeck reads existing
logins and asks each provider for usage at most once every five minutes.
It waits 30 minutes after a rate limit response. It never refreshes credentials.
States are `ok`, `stale`, `signedOut` and `error`. A previous good sample can
remain visible during a failure. Check its time before relying on it.
For a pace marker, compare the used fraction with the elapsed fraction of the
window, clamped to zero through one.

### Machines

`GET /api/mind/machines` returns `{t,machines}`. The first machine has ID
`local`. Use the other IDs as opaque values. Each row contains the following
fields.

| Fields | Meaning |
|---|---|
| `id`, `name`, `os`, `online`, `lastSeen`, `measured` | Identity, reachability, last known contact in Unix milliseconds and availability of machine readings |
| `cores`, `cpuPct`, `uptime` | Logical processors, utilization in percent and seconds since boot |
| `memUsed`, `memTotal`, `diskUsed`, `diskTotal` | Memory and root disk in bytes |
| `netRx`, `netTx` | Receive and send rates in bytes per second |
| `counts` | Counts of processes, agents, ports, containers and failedServices |
| `topMem`, `topCpu`, `failedServices` | Up to five processes per ranking and the names of failed services |

`GET /api/mind/machines/{id}` returns `{t,machine,processes,ports,containers,failedServices}`.
A process has `pid`, `startTicks`, `name`, `kind` (agent, server, browser,
container or other), `mem` in bytes, `cpu` in percent, `age` in seconds,
`folder` and `threadId`. Only the final folder name can appear. Linux can
attribute a process when its launch marker matches a known T3 thread and
the process start counter still matches. The API omits command arguments.
Join TCP listeners to their process by `pid`. Each listener has a port,
protocol, PID and name. Running Docker containers have an ID, name and state.

On macOS the machine list and history count a stopped launchd job only when
its last exit status was positive and its label belongs to a plist in
`~/Library/LaunchAgents`, `/Library/LaunchAgents` or `/Library/LaunchDaemons`.
Apple jobs (`com.apple.*`) and signal stops are excluded. Boxdeck refreshes
the installed labels once a minute.

A missing measurement is null, including a rate waiting for a second sample.
An empty list means the collector succeeded and found nothing. Phones, TVs,
older servers and peers without authorized state access can still appear with
`measured: false`. Both the TV cookie and read-only bearer can read totals.
They receive null rankings and service lists, and detail requests return 403.

The deck caches samples for four seconds on demand. It contacts only configured
boxes and authenticated discovered peers for detail. The server-to-server
request uses the target's `local` path with its existing bearer and a two-second
timeout. Summary requests add `?summary=1` to avoid transferring the full list.
These routes accept reads only. Never send a remote PID to the local stop route.

### Local disk cleanup

All routes below require the signed-in owner browser cookie on the local
deck. Bearer tokens, Basic auth, paired TVs, voice, Shortcuts and demo mode
cannot use them. The MCP server has no cleanup tools. Send same-origin JSON.
The server chooses the targets and commands. It rejects paths and commands
in request bodies.

| Request | Result |
|---|---|
| `GET /api/mind/cleanup/preview` | A single-use preview with `id`, `t`, `expiresAt`, `machine`, `freeBytes`, `totalBytes`, `smallCacheCount` and `items`. The scan has a 15-second budget, with at most three seconds per folder walk. The five-minute lifetime begins when the scan finishes. |
| `POST /api/mind/cleanup/run` | Submit `{"previewId":"…","itemIds":["…"]}` to act on the selected items. Returns one run. Refresh after every run or a 409 response. |
| `GET /api/mind/cleanup/history` | The most recent 100 runs in `runs`, newest first. |
| `GET /api/mind/cleanup/auto` | The saved `enabled` boolean. |
| `PUT /api/mind/cleanup/auto` | Submit `{"enabled":false}` to turn off automatic changes. Returns the saved setting. |

Each item has an opaque ID, a name, `bytes`, `why`, `tier`, `lastUsed`,
`eligible` and a `reason` when blocked. Null means unknown. Folder times
estimate activity from file metadata. Sizes are estimates, which can include
shared files and layers. The pnpm store total includes packages still in use.
The scan prioritizes likely large caches using a short directory sample.
It measures blocked folders too, within the same budget. A cache with
`sizePending: true` has no complete size and cannot be selected. The preview
omits measured tier 3 caches smaller than 50 MB and reports their number as
`smallCacheCount`. Fixed tier 1 caches always retain their rows when present.

Each run reports `id`, `at`, `source` (button or auto), `dryRun`, `freeBefore`,
`freeAfter`, `freedBytes` and item results. Status is `removed`, `stopped`,
`skipped` or `wouldRemove`. Check the reason on skipped items. Freed bytes are
the nonnegative change in available space on the home filesystem, which other
activity may affect. Only one operation can run at a time. The server checks
each target again before acting and skips changed or unverifiable items.

Automatic changes start **off**. Under disk pressure the server records a
dry run at most once per day while disabled. There is no startup sweep.
A dry run waits while Linux IO pressure (some avg60) exceeds 20%. The server
checks every five minutes, runs enabled cleanup at most once per hour
and stops at 15% free. A run that changes something
raises one alert through the existing delivery settings.

- Below 10% free, tier 1 considers the local Docker builder cache when idle,
  unused dangling images and fixed Go, npm and pnpm caches. Package tools
  perform the cleanup.
- Below 5% free, tier 2 also checks linked Git worktrees and orphaned
  development servers or headless browsers. Worktrees need a matching
  merged GitHub head, no open PR, a clean checkout,
  no open T3 thread and an idle checkout. Git removes the checkout without
  force and leaves the branch alone. A process needs a finished T3 run,
  explicit run and thread markers, a missing parent and age over two hours.
  Linux checks the start counter and sends only SIGTERM using a pidfd.
- Tier 3 is always manual. Unused tagged images, unused local volumes and
  large unknown cache folders require an individual confirmation. Send just
  one item and add `confirmId` matching that item ID. A volume may contain
  the only copy of a database. Inspect it and verify backups first.

The tier 2 **Old builds of** row has `buttonOnly: true`. Submit its ID in
`itemIds` for a manual run. Its `members` show the tags included and cannot
be submitted separately. Automatic runs and dry runs exclude these groups.
An image must be over 72 hours old. Each tag must have three newer, distinct
builds in its exact repository. A `latest` tag protects the whole image.
Running and stopped containers protect their images and ancestors. Boxdeck
checks each tag again and asks Docker to remove it without force or parent
pruning. The result reports how many tags were removed.

A folder is in use if any file changed within 24 hours or a process references
it in its working directory, executable, open files, arguments or environment.
Unreadable owner processes block folder cleanup except for permission
denials on verified systemd user helpers, SSH session helpers and key agents.
Their command lines still protect referenced paths. Go must be idle.
npm and pnpm writers and the pnpm store server block cache cleanup.
For exec, dlx and npx launchers, the guard treats the first ten minutes
and unknown ages as possible installations. With an npm reader present
Boxdeck uses cache verification instead of clearing the cache. Managed
cache roots must remain stable. Package tools handle their internal links. Other folders retain full fingerprints. Git permits ignored files only
inside node_modules, dist, .next, .turbo, target or coverage and blocks secrets
such as .env. Cleanup skips protected folders, profiles and unverified paths.
Tier 3 image groups require confirmation of one member ID at a time.
Their group IDs cannot authorize deletion. Filesystem and process actions require Linux. The
server never attempts to free memory by stopping a high-memory process.

The **Finished proofs and scratch folders** group is for inspection only.
On Linux, name a temporary folder with a proof or scratch segment and a
`pidNNN` segment, or record the owner PID in `.owner-pid`, `.owner.pid` or
`owner.pid`. Only owner folders older than a day with a verifiably gone
owner, no process references, no recent files, no private profiles and no
uncommitted or unpushed Git work can appear. Missing evidence excludes the
folder. Neither the group nor its members can be submitted to the run route.

### Pair a TV

Use HTTPS and same-origin JSON requests. Only the first two routes are public.
The other routes require a signed-in deck browser cookie. Start and approval
are limited to six starts and ten guesses per minute per server.

1. POST `{}` to `/api/tv/start`. Display the six-character `code` until
   `expiresAt` (five minutes). Keep the independent `ticket` on the TV.
2. On the TV, POST `{"ticket":"..."}` to `/api/tv/poll` every three seconds.
   Continue while `state` is `pending`. On `expired`, start again.
3. On the signed-in phone, POST `{"code":"ABC234","name":"Living room"}`
   to `/api/tv/approve`. The next poll returns `paired` and sets an HttpOnly
   read-only cookie. Each ticket can be redeemed once.
4. GET `/api/tv/devices` for `showTitles` and `devices` with id, name and
   pairedAt. POST `{"id":"..."}` to `/api/tv/revoke` to remove a device.
   POST `{"showTitles":false}` to `/api/tv/settings` to hide titles.
   Successful owner writes return `{"ok":true}`.

The default is to hide thread titles. The server blanks the title and sets
`titlesHidden` on Mind snapshots and live data, including completions and
input requests. Enabling titles does not grant thread or graph detail access.

### Shared display at `/tv`

Open `/tv` on the screen. In a signed-in deck browser, open Settings,
enter the code and a screen name, and choose Approve TV. Use Revoke access
to disconnect a screen. The remote switches views with Left, Right or Select.
The default view follows requests for input, then machine warnings.
Back belongs to the host app. A hidden WebView pauses drawing, the slow
drift and polling. On return it checks the map and current state. To measure
slower displays, open `/tv?dots=6000`. The default is 12,000 particles
and the low quality renderer accepts a budget from 2,000 to 12,000.

This display has a separate session. Its response never includes thread titles
or project names, even when the older TV API has titles enabled. The existing
Android client and its read-only token use the API above.

| Route | Purpose |
| --- | --- |
| POST `/tv/start` | Get a six-character code, five-minute expiry and private single-use ticket. |
| POST `/tv/poll` | Exchange the ticket after owner approval. Use the same poll body and interval as above. |
| GET `/tv/map` | Anonymous thread and project keys, timestamps, counts and provider. Supports conditional requests. |
| GET `/tv/state` | Anonymous work relationships, waiting status, provider limits and machine readings. |
| GET `/tv/film.json` | Paired display only. Metadata for the current complete silent film set. |
| GET `/tv/film/{version}/{key}.mp4` | Paired display only. Current keys are `home`, `in`, `agents`, `back`. Supports HTTP byte ranges. |

The owner still approves and revokes devices through `/api/tv/approve`
and `/api/tv/revoke`. A successful display poll sets an HttpOnly, SameSite
Strict cookie scoped to `/tv`. With that cookie, only reads of the display
page, its static dependencies and the display data and film routes are allowed.
The page cannot issue actions. An unpaired or revoked display receives 401
on its data requests and returns to pairing. Treat missing samples as
unknown and never render them as zero. Keep the ticket out of logs and URLs.

### Native display playback

Set `BOXDECK_TV_FILMS` to the private directory containing `film.json`
and a subdirectory named by its version. If any clip is missing, the display
gets 404 for the set and an empty `filmVersion` in `/tv/state`. A manifest
has schema 1, version, width, height, fps and a clips object. Each clip
contains frames, bytes, sha256 and places. A place is an [x, y, depth] triple,
in pixels from the top left with depth 0 far to 1 near. Stationary clips
have one row of places. Flights have one row per frame.

Use the zero-based `place` on each active agent and input request only
when the display's downloaded version matches `filmVersion`. Overlapping
lights share a point and the request takes priority. Verify all sizes,
hashes and playback before replacing a working version. Each provider's
`left` percentage and `resetAt` (Unix milliseconds) can be null.
The tightest current session or weekly window on the main usable account
wins. No account name or ID is sent.

## Read endpoints

```sh
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/state"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/ports"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/procs?sort=cpu&n=20"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/agents"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/tmux"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/docker"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/boxes"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/usage?days=7"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/usage/all"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/github"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/files?path=reports"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/git/repos"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/git/status?repo=$REPO"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/git/log?repo=$REPO&n=60"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/git/diff?repo=$REPO&path=README.md"
curl -sS "$BOXDECK_TO/api/health"
```

`state` is the deck payload: health, history, ports, agents, tmux, browsers,
Docker, reports, mirror status, terminal status, and the configured shortcuts.
`ports` includes exact port numbers, process, PID, working directory, title, and
URL. `procs` accepts `sort=cpu`, `sort=mem`, `sort=age`, or `sort=pid`, and `n`
from 1 to 200. The default is the top 20 by CPU.

`agents` is the process view merged with tmux and herdr. `tmux` is a compact
session list. `docker` is the cached Docker process list.

`files` returns JSON for a directory:

```json
{"path":"/reports","entries":[{"name":"latest.md","dir":false,"size":1234,"modTime":"2026-09-17T21:00:00Z"}]}
```

For a regular file it returns the file bytes with a matching content type.
Paths are lexical descendants of `filesRoot`; symlinks are allowed in the same
way as the deck file viewer. Hidden entries and `node_modules` are omitted from
directory listings.

`github` is a small GitHub summary for status screens. boxdeck runs `gh` on
the host with the auth that the host already has, so the screen never holds a
GitHub token. It returns the open pull requests that the host's gh account
authored, the CI rollup of the last commit of each one, and the failed workflow
runs by that account in the last 24 hours in the repositories of those pull
requests:

```json
{"ok":true,"login":"octo","prs":{"open":2,"failing":1,"pending":0,"passing":1,
 "items":[{"repo":"o/a","number":12,"title":"Fix the thing","ci":"failing","url":"https://github.com/o/a/pull/12","draft":false}]},
 "runs":{"failed":1,"items":[{"repo":"o/a","name":"CI","branch":"fix","url":"https://github.com/o/a/actions/runs/9","createdAt":"2026-10-20T08:00:00Z"}]},
 "fetchedAt":"2026-10-20T09:00:00Z"}
```

`ci` is `failing` (FAILURE or ERROR), `pending` (PENDING or EXPECTED),
`passing` (SUCCESS) or `none` (no checks). `open` counts `items` (at most 50).
A PR with `ci` `none` is in `open` but in none of the three counts. `runs` is
best-effort: if that part fails, `runs` is empty and `ok` stays true.

The reply is always `200`. When gh is missing or not signed in, it is
`{"ok":false,"error":"gh not authenticated on this host",...}`; a timeout or
another gh failure also gives `ok:false` with a short `error`. `prs.items` and
`runs.items` are always lists, never `null`. A good result is cached for 5
minutes and a failed one for 30 seconds. Concurrent requests share one fetch,
and the gh calls have a 20 second limit in total. A read-only token may read it.

`health` is unauthenticated and returns only `{"ok":true,"version":"dev"}`.
It is suitable for a load balancer probe.

## Building a mobile app or a watch complication

Alerts are available to a phone or watch client through the same authenticated
origin:

```sh
curl -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/alerts?state=open"
curl -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/alerts/ALERT_ID"
curl -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/alerts/ALERT_ID/ack"
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"until":"2h"}' "$BOXDECK_TO/api/alerts/ALERT_ID/snooze"
```

Each alert contains `id`, `box`, `rule`, `severity`, `title`, `body`, `at`,
`state`, `link`, `count`, `group` and `actions`. Group is an opaque identifier
derived from the machine, rule and subject with the server secret. The raw
subject field is private. Repeats share one unresolved record. Monitored
conditions resolve when the corresponding observation recovers.

POST `/api/alerts/resolve` with `{"ids":["a1","a2"]}` to close 1 to 2,000
explicit IDs. The result is `{"resolved":1,"alreadyResolved":0,"unknown":1}`.
Each distinct ID counts once. No filters or query parameters are accepted.
Use the same signed-in origin as the individual resolve route. TVs, read-only
bearers and single-alert action tokens cannot perform a batch.

An action is portable UI metadata:

```json
{"label":"Approve","method":"POST","path":"/api/herd/keys","body":{"pane":"w8:p1","keys":"Enter"}}
```

The stream at `GET /api/events` is Server Sent Events. Every alert, alert state
change, agent status flip and box reachability change is an event. Send the last
received event id as `Last-Event-ID` to resume from the persisted event log.
The event `data` field is JSON. Actions are ordinary existing boxdeck endpoints,
so a watch can render their labels without knowing alert rule internals.

`GET /api/alerts/rules` returns rule settings, quiet hours, sink status and the
disarm state. `PUT /api/alerts/rules` persists rule thresholds and switches.
The bar also shows up to eight open alerts under Needs you and can acknowledge
or run the first action with the configured box token.

## Native push registration

When APNs is configured, the deck sends directly to Apple. Register an iOS or
watchOS token with the normal authenticated origin:

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"platform":"ios","token":"DEVICE_TOKEN","name":"phone","bundleId":"dev.wicolian.boxdeck"}' \
  "$BOXDECK_TO/api/push/register"
curl -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/push"
curl -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/push/test"
curl -X DELETE -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"id":"REGISTERED_DEVICE_ID"}' "$BOXDECK_TO/api/push/register"
```

`GET /api/push` returns the non-secret APNs settings, registered device
platforms and names, a short token suffix, and each device's last delivery
result. The full token is never returned. Settings accepts APNs ids and the
environment at `POST /api/push/config`; the `.p8` upload is a multipart field
named `key` at `POST /api/push/key`. The key and token store are mode 0600.

## Browser push

The deck is also a Web Push application server. `GET /api/push/web` returns the
VAPID public key, the deck URL, and every browser subscription as an id, a
label such as `Chrome on macOS`, the push service host, and the last delivery
result. Endpoints and keys are never returned.

```sh
curl -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/push/web"
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"subscription":{"endpoint":"https://...","keys":{"p256dh":"...","auth":"..."}},"name":"Laptop"}' \
  "$BOXDECK_TO/api/push/web/subscribe"
curl -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/push/web/test"
curl -X DELETE -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"id":"SUBSCRIPTION_ID"}' "$BOXDECK_TO/api/push/web/subscribe"
```

`POST /api/push/web/subscribe` takes the `PushSubscription.toJSON()` value from
the browser. The endpoint must be https, `p256dh` must be a 65 byte P-256 point
and `auth` must be 16 bytes. `DELETE` accepts an `id` or an `endpoint`. The
service worker is `/sw.js`, the manifest is `/manifest.webmanifest`, and both
sit behind the normal deck authentication.

Each send is one `POST` to the subscription endpoint with `Content-Encoding:
aes128gcm` (RFC 8291), a `vapid` Authorization header signed with the deck's
own ES256 key (RFC 8292), `TTL: 86400`, `Urgency` mapped from severity, and a
`Topic` derived from the alert id so repeats collapse. The encrypted payload is
JSON with the alert id, title, body, severity, rule, box, link, deck URL, action
token, and actions, capped at 3993 bytes. A 404 or 410 from the push service
removes that subscription.

The APNs alert payload uses category `BOXDECK_ALERT`, includes the alert JSON,
deck URL, action token, and actions, and is capped at 4096 bytes. Critical
alerts use the default sound. Critical and warning alerts use the time-sensitive
interruption level. A 410 `Unregistered` response removes that device.

`boxes` is fetched server-side. The local box is first. Each configured remote
box is queried in parallel with its token kept on the server, a 3 second
per-box timeout, and a 5 second cache. A failed box has `ok:false` and `since`
set to the RFC3339 time of its first failure. Its card also includes `name`,
`url`, `health`, `agents`, `ports`, and a `usage` object with today's provider
tokens, cost, and quota.

`usage` reads the Claude and Codex JSONL session ledgers already stored on the
device. It returns up to 30 UTC daily rows, a local-day label, per-model token
breakdowns, session counts, and cost estimates labeled `estimate at list price`.
Claude quota comes from the OAuth usage endpoint when `~/.claude/.credentials.json`
is present. Codex quota comes from recent session rate limits when available;
null rate limits are treated as an API-key account. `usage.json` is private,
written atomically under the local data directory, and never contains prompts,
credentials, or access tokens.

```json
{
  "providers": {
    "claude": {
      "quota": {"fiveHour": {"pct": 20, "resetsAt": "2026-09-17T23:10:00.471440+00:00"}, "sevenDay": {"pct": 68, "resetsAt": "2026-09-19T18:59:59.471461+00:00"}, "models": null, "sampledAt": "2026-09-17T22:39:52Z"},
      "today": {"tokens": {"in": 3062, "cachedIn": 508593677, "cacheWrite": 5809401, "out": 1247876}, "costUsd": 0},
      "localDay": "2026-09-17",
      "days": [{"day": "2026-09-17", "tokens": {"in": 3062, "cachedIn": 508593677, "cacheWrite": 5809401, "out": 1247876}, "costUsd": 0, "models": {"claude-opus-5": {"tokens": {"in": 2942, "cachedIn": 500597247, "cacheWrite": 5631266, "out": 1218313}, "costUsd": 0, "priceSet": false}, "claude-sonnet-5": {"tokens": {"in": 120, "cachedIn": 7996430, "cacheWrite": 178135, "out": 29563}, "costUsd": 0, "priceSet": false}}}],
      "sessions": 124
    },
    "codex": {
      "quota": null,
      "today": {"tokens": {"in": 726500094, "cachedIn": 718548248, "cacheWrite": 7938929, "out": 1288237}, "costUsd": 636.2414239300001},
      "localDay": "2026-09-17",
      "days": [{"day": "2026-09-17", "tokens": {"in": 726500094, "cachedIn": 718548248, "cacheWrite": 7938929, "out": 1288237}, "costUsd": 636.2414239300001, "models": {"gpt-5.6-luna": {"tokens": {"in": 684986724, "cachedIn": 678294694, "cacheWrite": 6683693, "out": 1054965}, "costUsd": 153.50011993000004, "priceSet": true}, "gpt-6-astra": {"tokens": {"in": 41513370, "cachedIn": 40253554, "cacheWrite": 1255236, "out": 233272}, "costUsd": 482.74130399999996, "priceSet": true}}}],
      "sessions": 115
    },
  },
  "device": "box",
  "updatedAt": "2026-09-17T22:39:52Z"
}
```

The JSON above is a trimmed real response from the isolated port 8103 QA run on
2026-09-17. It shows provider totals and the latest daily row while omitting
older daily rows.

`usage/all` returns the same provider shape with sums from the local box and
reachable configured boxes, plus a `boxes` array containing each box's
provider breakdown. Unreachable boxes remain in that array with `ok:false` and
are not included in sums.

The authenticated editor uses `GET /api/edit?path=`, `PUT /api/edit?path=` with
an `If-Match` mtime, `POST /api/edit/new?path=`, `POST /api/edit/rename` with
`{"path":"old.md","newPath":"new.md"}`, and `DELETE /api/edit?path=`.
Saves are atomic, files over 1 MB are read-only, and deletes move files under
`~/.local/share/boxdeck/trash/` instead of unlinking them. Paths stay inside
`filesRoot`.

`apps` returns the embedded and user recipes in running, detected, then
missing order. Each item includes `id`, `name`, `tag`, `status`, `detected`,
`running`, `pid`, `port`, `url`, `health`, a 20 line `log` tail, install hint,
docs, and the open target. A managed app survives a page reload but is stopped
when boxdeck itself shuts down.

Recipes load in this order: embedded `apps/*.json`, the config `apps` array,
then `~/.config/boxdeck/apps/*.json`. A later recipe with the same id overrides
the earlier recipe. See [apps/README.md](apps/README.md) for the shape and
contribution guide.

## Actions

```sh
curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"pid":1234,"signal":15}' \
  "$BOXDECK_TO/api/proc/kill"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"pane_id":"w1:p1"}' \
  "$BOXDECK_TO/api/herdr/focus"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"pane_id":"w1:p1","text":"check the failing test"}' \
  "$BOXDECK_TO/api/herdr/prompt"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"cmd":"go test ./...","cwd":"~/src/app","timeoutMs":60000}' \
  "$BOXDECK_TO/api/run"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps/t3code/start"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps/t3code/stop"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps/t3code/restart"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps/t3code/log?lines=200"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/apps/reload"
```

`proc/kill` accepts a PID and signal. The live stream and process guard are
implemented by the UI worker against this contract.

`herdr/focus` sends herdr's `agent.focus` request. `herdr/prompt` validates the
pane and runs `herdr agent prompt PANE TEXT` without a shell.

`run` is disabled unless the config contains `"allowRun": true`. When enabled,
it gives an authenticated caller arbitrary command execution as the boxdeck
service user through `bash -lc`, with an optional working directory, captured
stdout and stderr, an exit code, and a hard 60 second timeout. This opens the
same authority as the service account, including access to its files, sockets,
credentials, and network. Keep it false unless the bearer token is restricted
to a trusted private network.

The live endpoint is `GET /api/stream`. It is an authenticated SSE stream with
one event per second while connected: per-core and total CPU, memory, swap,
load, network receive and transmit bytes per second, disk read and write bytes
per second, and the top eight processes by CPU and memory. `POST /api/proc/kill`
is the process-page action endpoint.

## Herd controls

The Herd endpoints read and steer an agent pane. `pane` accepts a herdr pane ID
or a tmux target. When herdr is unavailable, boxdeck uses tmux directly.

```sh
curl -sS -H "Authorization: Bearer $TOKEN" \
  "$BOXDECK_TO/api/herd/read?pane=w1:p1&lines=80"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"pane":"w1:p1"}' "$BOXDECK_TO/api/herd/interrupt"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"pane":"w1:p1","keys":"Enter"}' "$BOXDECK_TO/api/herd/keys"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"pane":"w1:p1","text":"check the failing test"}' "$BOXDECK_TO/api/herd/prompt"
```

Pane reads strip ANSI control sequences and return at most 400 lines. The
response includes `source` and `needsYou`. Key values are `Enter`, `y`, `n`,
`Tab` and `Esc`.

## Browser and CDP

Security notes for the CDP tunnel: `/cdp/` accepts `?token=` because CDP clients cannot set
headers. That token is a long-lived bearer token, so it can land in a proxy or shell log; use a
token you can revoke (`boxdeck token revoke PREFIX`) and never put the deck behind a logging
proxy that keeps query strings. Every WebSocket upgrade (terminal, screencast, CDP) also checks
the browser's `Origin` against the deck host, so a cookie session on another site cannot hijack
them.

Boxdeck manages one Chromium or Chrome process per box. It uses a persistent
profile at `~/.local/share/boxdeck/browser`, reads the debugging port from the
browser output, and exposes the page list from `/json/list`.

```sh
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"headless":true}' "$BOXDECK_TO/api/browser/start"
curl -sS -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/browser"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" "$BOXDECK_TO/api/browser/stop"
```

The browser debugging tunnel supports HTTP and WebSocket CDP traffic. A query
token is accepted because CDP clients cannot set an Authorization header. The
returned debugger URLs point back through the deck:

```sh
AGENT_BROWSER_IDLE_TIMEOUT_MS=0 agent-browser \
  --cdp "http://box:8100/cdp?token=$TOKEN" open https://example.com
AGENT_BROWSER_IDLE_TIMEOUT_MS=0 agent-browser \
  --cdp "http://box:8100/cdp?token=$TOKEN" screenshot
```

The Browser view and `boxdeck ctl browser start|stop|pages|shot PAGE OUT.png`
use the same managed process. Keep the token private.

The Browser view also provides a human tab inside the deck. It uses
`/api/browser/screen?page=PAGE` as an authenticated WebSocket for a capped JPEG
screencast and forwards pointer, touch-as-mouse, wheel, keyboard and paste input.
`POST /api/browser/tabs` with `{"url":"https://example.com"}` opens a tab;
`DELETE /api/browser/tabs?page=PAGE` closes one. The interactive tab stops when
the view is hidden.

## Network

`GET /api/net` reports Tailscale self and peer state, Tailscale Serve entries,
non-loopback IPv4 interfaces, boxdeck mirrors and bind errors. Tailscale is
optional. A mirrored port is plain TCP and carries no password, so the private
tailnet is its access boundary.

`GET /api/net/peers` probes online Tailscale peers on port 8100 every 60 seconds
with a one second timeout. A peer that answers the unauthenticated health check
is marked `boxdeck:true` with its version. When `fleetToken` is set, the same
token must be present in every device's `tokens`; discovered devices are then
read through `/api/state` and `/api/usage` and include today's usage.

Git commands are authenticated and limited to repositories discovered under
`repoRoots`, `reportRoots` and `~/codes`. Every command has a 10 second timeout
and `GIT_TERMINAL_PROMPT=0`. Git status is cached for 5 seconds. Diffs are capped
at 500 KB. The phase does not expose push, pull, reset or force operations.

## Remote client

The same binary includes `ctl`. JSON is the default output; add `--table` for a
compact human view. `--to` and `--token` can be replaced by `BOXDECK_TO` and
`BOXDECK_TOKEN`. `--box NAME` selects a configured box and keeps its token in
the local process.

```sh
boxdeck ctl --to "$BOXDECK_TO" --token "$TOKEN" state
boxdeck ctl --to "$BOXDECK_TO" --token "$TOKEN" --table ports
boxdeck ctl --box old-thinkpad agents
boxdeck ctl --box old-thinkpad focus w1:p1
boxdeck ctl --box old-thinkpad prompt w1:p1 "check the failing test"
boxdeck ctl --box old-thinkpad kill 1234
boxdeck ctl --box old-thinkpad files reports/latest.md
boxdeck ctl --box old-thinkpad run "go test ./..."
boxdeck ctl --box old-thinkpad usage --table
```

The standalone command does not need a running deck:

```sh
boxdeck usage --days 7 --table
boxdeck usage --days 30 --json
```

```sh
boxdeck ctl browser start
boxdeck ctl browser pages
boxdeck ctl browser shot PAGE screenshot.png
boxdeck ctl browser stop
```

## Pairing a mobile app

Authenticated `GET /api/pair.json` creates a fresh bearer token labeled `phone` and returns:

```json
{"label":"phone","url":"http://box:8100","token":"bd_..."}
```

The token is added to the normal token list and can be revoked with `boxdeck token revoke PREFIX`.
`GET /api/pair` creates the same kind of token and returns a PNG QR encoding
`boxdeck://add?url=<url>&token=<token>`. Treat both the QR and JSON response as credentials.

A mobile client can use the existing read endpoints with `Authorization: Bearer TOKEN`. The alert
contract is additive: `GET /api/alerts?state=open`, `GET /api/alerts/{id}`, and the action endpoints
return an alert with an `actions` array. Each action has a label, HTTP method, path, and JSON body:

```json
{"label":"Approve","method":"POST","path":"/api/herd/keys","body":{"pane":"w8:p1","keys":"Enter"}}
```

The client may render these buttons without knowing the rule that created the alert. Use
`GET /api/events` as an authenticated SSE stream and send `Last-Event-ID` when reconnecting.

The 8103 QA run produced this real table output (the process and port rows are
machine state at the time of the check):

```text
$ boxdeck ctl --box local --table state
title	Deck
host	127.0.0.1

$ boxdeck ctl --box local --table ports
PORT	PROC	PID	URL
7681	ttyd	314988	http://127.0.0.1:7681
8090	boxdeck	314979	http://127.0.0.1:8090
8100	boxdeck	314979	http://127.0.0.1:8100
8103	boxdeck-phase2-	338699	http://127.0.0.1:8103

$ boxdeck ctl --box local --table run "printf ready"
ready
exit 0
```

## MCP

Boxdeck exposes an authenticated Model Context Protocol endpoint at
`POST /mcp`. The current protocol is `2026-07-28`. The server also accepts
legacy `2025-11-25`, `2025-06-18`, and `2025-03-26` clients. Current requests
are stateless and carry protocol metadata in `params._meta` on every request.
HTTP clients also send `MCP-Protocol-Version` and `Mcp-Method` on every POST.
`tools/call` additionally sends `Mcp-Name` matching `params.name`.

The current flow is:

```sh
curl -sS -X POST http://box:8100/mcp \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Accept: application/json' -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/list' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"example","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}'
```

`tools/list` returns `resultType`, `tools`, `ttlMs`, and `cacheScope`. The list
is private because it depends on the bearer token. `server/discover` reports
the supported versions. Tool execution failures are successful JSON-RPC
responses with `isError:true`; malformed requests and unknown methods are
JSON-RPC errors. Screenshots return an MCP `image` content block with PNG
base64 data.

Legacy clients use `initialize`, receive `Mcp-Session-Id`, send
`notifications/initialized`, and can open `GET /mcp` for an SSE stream of
`notifications/message` events from the alert event log. `DELETE /mcp` ends a
legacy session. A POST with `Accept: text/event-stream` returns the same single
JSON-RPC response as one SSE event. The modern protocol does not use GET,
DELETE, or connection sessions, but the compatibility path remains available.

The Connect section in Settings and `GET /api/connect` provide ready snippets.
`POST /api/connect` with `{"newToken":true}` mints an `agent` token. Send
`{"allowRun":true,"newToken":false}` to change the run setting without a
restart. The same token can be revoked with `boxdeck token revoke PREFIX`.

Examples of every available tool:

```json
{"method":"box_state","arguments":{}}
{"method":"box_ports","arguments":{}}
{"method":"box_processes","arguments":{"sort":"cpu","n":20,"filter":"boxdeck"}}
{"method":"box_process_kill","arguments":{"pid":1234,"signal":"SIGTERM"}}
{"method":"box_agents","arguments":{}}
{"method":"agent_read","arguments":{"pane":"w1:p1","lines":80}}
{"method":"agent_prompt","arguments":{"pane":"w1:p1","text":"check the failing test"}}
{"method":"agent_keys","arguments":{"pane":"w1:p1","keys":"Enter"}}
{"method":"agent_interrupt","arguments":{"pane":"w1:p1"}}
{"method":"agent_focus","arguments":{"pane":"w1:p1"}}
{"method":"alerts_list","arguments":{"state":"open"}}
{"method":"alert_ack","arguments":{"id":"alert-id"}}
{"method":"alert_snooze","arguments":{"id":"alert-id","until":"2h"}}
{"method":"alert_resolve","arguments":{"id":"alert-id"}}
{"method":"alert_create","arguments":{"source":"tests","severity":"critical","title":"Tests failed","body":"Open the log"}}
{"method":"usage","arguments":{"days":7}}
{"method":"usage_all","arguments":{"days":30}}
{"method":"boxes","arguments":{}}
{"method":"devices","arguments":{}}
{"method":"apps_list","arguments":{}}
{"method":"app_start","arguments":{"id":"t3code"}}
{"method":"app_stop","arguments":{"id":"t3code"}}
{"method":"app_log","arguments":{"id":"t3code","lines":100}}
{"method":"files_list","arguments":{"path":"reports"}}
{"method":"file_read","arguments":{"path":"reports/latest.md","max":100000}}
{"method":"file_write","arguments":{"path":"notes.md","content":"hello\n","ifMatch":"mtime-from-file-read"}}
{"method":"git_repos","arguments":{}}
{"method":"git_status","arguments":{"repo":"/home/me/project"}}
{"method":"git_diff","arguments":{"repo":"/home/me/project","path":"README.md"}}
{"method":"git_log","arguments":{"repo":"/home/me/project","n":20}}
{"method":"browser_start","arguments":{"headless":true}}
{"method":"browser_stop","arguments":{}}
{"method":"browser_pages","arguments":{}}
{"method":"browser_navigate","arguments":{"page":"page-id","url":"https://example.com"}}
{"method":"browser_screenshot","arguments":{"page":"page-id"}}
{"method":"browser_click","arguments":{"page":"page-id","x":420,"y":180}}
{"method":"browser_type","arguments":{"page":"page-id","text":"hello"}}
{"method":"run","arguments":{"cmd":"go test ./...","cwd":"~/src/app","timeoutMs":60000}}
```

The `run` tool is omitted from `tools/list` unless `allowRun` is true. It
executes as the boxdeck service user through `bash -lc`, so it should remain
off on shared networks.

The isolated port 8109 QA client returned these trimmed responses:

```text
initialize: {"jsonrpc":"2.0","id":1,"result":{"resultType":"complete","protocolVersion":"2026-07-28","capabilities":{"logging":{},"tools":{"listChanged":false}},"serverInfo":{"name":"boxdeck","version":"dev"}}}
tools/list: {"jsonrpc":"2.0","id":2,"result":{"resultType":"complete","ttlMs":30000,"cacheScope":"private","tools":["agent_focus","agent_interrupt","agent_keys","agent_prompt","agent_read", "...", "usage_all"]}}
tool count: 37 with allowRun false
```

The same QA run used `claude mcp add --transport http boxdeck-qa
http://127.0.0.1:8109/mcp` with the bearer header. `claude mcp list` reported
`boxdeck-qa: http://127.0.0.1:8109/mcp (HTTP) - Connected`, then the entry was
removed with `claude mcp remove boxdeck-qa`.

The stdio bridge is included in the same binary:

```sh
boxdeck mcp --to http://box:8100 --token "$TOKEN"
claude mcp add boxdeck -- boxdeck mcp --to http://box:8100 --token "$TOKEN"
```

### Restricted machine peers

With `peerOnly: true`, the server binds only to its verified Tailscale IPv4 address. It accepts exactly `GET /api/mind/machines/local?summary=1` with a configured `bdr_` bearer. Invalid credentials return 401. All other paths, methods, query strings and upgrades return 404. No dashboard routes or background collectors run. This does not expand the read-only allowlist on a normal dashboard.

The result has `t` in Unix milliseconds and `machine` containing `id: "local"`, `summaryOnly: true`, OS, online and measured flags, cores, CPU percentage, used and total memory and disk bytes, uptime and network rates. Unknown values remain null. The hub uses `boxes[].summaryOnly: true` with a per-peer token and Tailscale IPv4 URL including the port. Both machine list and detail reuse those totals. Process lists, service names, containers, ports and usage are unavailable. See [peer setup and removal](docs/peer.md).
