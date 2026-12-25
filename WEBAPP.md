# Combined web address

This opt-in listener is for a single owner who trusts **every full standard browser session on the local server** with the same machine. Leave it off for a shared host or an environment with a different owner. Use a dedicated HTTPS hostname. Keep the app port private. Only a trusted local TLS terminator may forward to it, preserving Host and Origin.

The web listener is off when `BOXDECK_APP_DIR` is unset. To enable it, set both `BOXDECK_APP_DIR` and `BOXDECK_APP_ORIGIN` before starting the binary. The two port settings are optional. A missing entry file or invalid origin stops startup.

| Variable | Value |
| --- | --- |
| BOXDECK_APP_DIR | Absolute path to the trusted web build or its current symlink |
| BOXDECK_APP_ORIGIN | Exact public origin, for example `https://deck.example`, without a trailing slash. HTTP is limited to localhost for development. |
| BOXDECK_APP_PORT | Loopback port, default 8110 |
| BOXDECK_T3_PORT | Official local server port, default 3773 |

The normal boxdeck listener still uses its own password, cookies and tokens. Native clients and the lightweight site keep using that listener. The web listener serves only the build and the routes below. A fresh device needs a one-time pairing token from the official server. Paste it on the app pairing screen. The server checks the token and issues its usual browser cookie. A separate host needs separate pairing.

* The server handles its HTTP and WebSocket routes under `/api`, `/ws`, `/oauth`, `/.well-known` and `/mcp`. The proxy pins Host, checks Origin, requires it for upgrades and writes, and replaces forwarding headers from the incoming connection. Session metadata sees the local TLS peer when one is used.
* On every allowed `/boxdeck/api/` request the Go process checks the current cookie through the server's session endpoint. It requires the exact browser session method, session ID and every standard permission. Revocation takes effect on the next request. The app receives no second credential. An internal context value authorizes only that request. Jarvis uses the session identity to bind speech and pending decisions.
* Restricted grants continue to work in Work with the server's own permissions. They cannot use the machine or voice bridge. No terminal, file, token administration or arbitrary proxy routes are bridged. No microphone is available on insecure remote origins.

## Display and owner boundaries

The display gate handles `/tv` and `/tv/*` before the proxy. A request carrying the display cookie is refused outside those routes, even if it includes a valid owner session. The legacy TV cookie cannot authorize web actions. Use the normal owner interface for screen approval.

The browser bridge rejects bearer credentials. On the normal listener, a read-only token or legacy TV session can still read just `needsYou` from the review list. A full bearer gets 403 on review routes. The browser bridge forwards only these review operations to the existing owner handlers.

| Method | Path under `/boxdeck/api/mind/reviews` |
| --- | --- |
| GET | The list or `/{id}` |
| POST | `/order`, `/{id}/approve`, `/{id}/skip`, `/{id}/resume`, `/{id}/next` |

Cleanup accepts GET for preview, history and auto, PUT for auto, and POST for run. A preview belongs to the verified session that requested it. A second session cannot use it, even if both have full permissions. Voice confirmations and audio also stay bound to the issuing session. Demo mode keeps machine, cleanup and review writes disabled.
