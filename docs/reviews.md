# Reviews

The Reviews API combines review requests, the local reviewer's state, live T3 activity and GitHub review results. It does not run a second reviewer.

## Setup

In server configuration, set all four fields under `reviews`. Use the private review output directory for `root`, the watcher's queue directory for `state`, the GitHub organization for `org`, and the reviewing account for `login`. Paths can be absolute or start with `~/`. With any field missing, the feature stays off. The optional `watcher` names the systemd user unit. It defaults to `pr-review-watch`.

The server uses the existing GitHub CLI credentials. The authenticated viewer must match the configured login. The list refreshes GitHub about once per minute in one GraphQL request and backs off after failures. The host must have read access to the configured folders. Actions also require write access. Keep those directories outside any publicly served web root.

Choose **Reviews** in navigation or search for it in the command menu. Its count shows reviews needing your decision. Choose a row for the findings, review thread and permitted actions. On an approval, check the selected version and edit the message before submitting.

## Reading the list

- `GET /api/mind/reviews` returns `t`, `enabled`, `checkedAt`, `stale`, `reviewerRunning`, `needsYou` and `reviews`. Times are Unix milliseconds. The last successful check stays visible during an outage. A null count means it is unknown. The watcher state can also be unknown.
- `GET /api/mind/reviews/{id}` returns one row. Use the opaque id supplied by the list.
- A row contains the PR title, author, requester (`requestedBy` when the request event identifies the actor), repository, number, link, head, push time when available, draft flag, state, reason, time in state, round, verdict, summary sentence, findings, T3 thread id, priority and permitted actions. Missing observations are null. Findings have a number, severity, file and text.
- `needsYou` means an approval, a decision, a reviewer failure or an interrupted review. A posted change request is the author's turn unless disputed or paused. `reviewing` requires a live T3 run. `waiting` gives the reason. `done` covers today in server time. `skipped` covers individual skip markers. A closed or merged PR never enters the waiting queue.
- Only a signed-in owner can read details. Legacy paired TVs and read-only tokens can get the count alone. Requests with the separate display cookie have no access, including count reads. A full bearer cannot read review data or perform review actions. “What is waiting for my review?” answers with counts only.

The engine checks recent author comments and unresolved threads for explicit objections. It cannot infer an unspoken dispute. The batch covers up to 100 open requests and 150 local references. If that limit is exceeded, the list becomes stale and the client can see the last successful check.

## Owner actions

Use same-origin JSON POSTs with a verified owner browser session. Basic credentials, general tokens, read-only tokens, TV credentials, voice and Shortcut tokens cannot authorize an action. A stale result has no enabled actions. `approvalEligible` preserves the last known status so a client can explain why approval is disabled.

- `/api/mind/reviews/{id}/approve` takes the displayed full `head`, `confirm: true` and a required `note` of 1 to 1,500 characters. Show the commit before asking for confirmation. The server checks GitHub again, rejects a changed head, draft, own PR or ineligible PR, pins the write to that commit and verifies the response. If approval is unclear, inspect GitHub before retrying.
- `/api/mind/reviews/{id}/skip`, `/resume` and `/next` take an empty object. They update the existing watcher's markers. The watcher retains control of capacity and dependencies.
- `/api/mind/reviews/order` takes `ids`, an ordered array of 1 to 35 distinct eligible waiting ids. A successful save clears the previous priority.

Refresh after success. A 409 means the queue changed or is busy. A 503 means a fresh answer or approval could not be verified. There is no merge operation. With `BOXDECK_DEMO=1`, only invented data is returned. GitHub and the real state directories are unused.

## Queue controls

These controls require a compatible watcher. Install its adapter before enabling them. Set `reviews.t3McpUrl` to the local HTTP MCP endpoint and `reviews.t3McpEnv` to a private file with the authorized `T3_MCP_TOKEN`. The service and watcher must see the same T3 instance and CLI. Keep the review directories, token file and run artifacts private. They contain the owner's notes.

T3's `/mcp` endpoint rejects bearer tokens from `t3 auth session issue` and requires an OAuth token from T3's MCP approval page using the authorization code flow with PKCE. In a signed-in browser, the owner must approve the `orchestration:read` and `orchestration:operate` scopes and select **Full access** to steer full-access reviewers.

The adapter initializes `review-control.json` in the configured state directory with version 1, `automatic` set to true, a verified `defaults` selection and empty `repos` and `prs` objects. Missing or malformed configuration leaves the legacy reviewer in charge. Removing this file can therefore restore automatic review. To pause automatic starts, use **Automatic off**.

- **Automatic off** keeps showing requests and lets active reviews finish. Choose **Start review** on an individual request. Holds survive a change of automatic mode. Queue order and priority do not bypass capacity, dependencies or holds.
- **Reviewer settings** sets the account, model, effort, depth and standing note. A repository can have its own defaults. The queue note, repository note and PR context are combined in that order. Each note or message is limited to 2,000 characters. Keep secrets out of notes.
- **Review options** changes one PR across commits. Choose **Use default** and save to clear its overrides. Open **Queue position and holds** to move a request. **Add PR** verifies an open, ready GitHub PR in the configured organization.
- **Message reviewer** steers the active run. **Stop** blocks the draft from posting and puts the PR on hold. **Restart** queues a replacement with the selected settings once the original run ends. Once posting has begun the stop is refused. Check the thread before retrying an unconfirmed action.
- **Review again** also works for a paused round or the same commit. A private assessment of an already reviewed head does not post another GitHub review. The previous GitHub verdict remains separate from that assessment. Approval still requires its own commit confirmation.

The owner-only settings endpoint returns available models from T3, advertised effort values and account availability. Use `GET /api/mind/reviews/settings?search=...` to find models outside the initial list. The watcher can run `boxdeck review-models MODEL` with the same configuration to recheck a selection at launch. A missing account, unavailable choice, unknown limit or exhausted quota leaves the request waiting. There is no model fallback.

Queue POSTs accept `/automatic` with a boolean `automatic`, `/add` with `url`, and `/settings` with `settings` and optional `repo`. A setting has `provider`, `model`, `effort`, optional `depth` (empty, `quick`, `deep`, `local`) and optional `note`. Use a repository name and `clear: true` to remove its default. On a row, `/edit` and `/start` take the full `head` and only the overrides in `settings`. An empty settings object restores defaults. `/hold` and `/release` take an empty object. Supply the displayed `threadId` and `runId` for `/message` with `note`, `/stop` with `confirm: true`, or `/restart` with confirmation, head and settings. Only launch receipts from the compatible runner enable live actions. A matching thread title alone never authorizes control.
