# Combined web address

This opt-in listener is for a single owner who trusts **every full standard browser session on the local server** with the same machine. Leave it off for a shared host or an environment with a different owner. Use a dedicated HTTPS hostname. Keep the app port private. Only a trusted local TLS terminator may forward to it, preserving Host and Origin.

Set these variables before starting the binary.

| Variable | Value |
| --- | --- |
| BOXDECK_APP_DIR | Absolute path to the trusted web build or its current symlink |
| BOXDECK_APP_ORIGIN | Exact public origin, for example `https://deck.example`, without a trailing slash. HTTP is limited to localhost for development. |
| BOXDECK_APP_PORT | Loopback port, default 8110 |
| BOXDECK_T3_PORT | Official local server port, default 3773 |

The normal boxdeck listener still uses its own password, cookies and tokens. Native clients, TV and the lightweight site stay there. The web listener serves only the build and the routes below. A fresh device needs a one-time pairing token from the official server. Paste it on the app pairing screen. The server checks the token and issues its usual browser cookie. A separate host needs separate pairing.

* The server handles its HTTP and WebSocket routes under `/api`, `/ws`, `/oauth`, `/.well-known` and `/mcp`. The proxy pins Host, checks Origin, requires it for upgrades and writes, and replaces forwarding headers from the incoming connection. Session metadata sees the local TLS peer when one is used.
* On every allowed `/boxdeck/api/` request the Go process checks the current cookie through the server's session endpoint. It requires the exact browser session method, session ID and every standard permission. Revocation takes effect on the next request. The app receives no second credential. An internal context value authorizes only that request. Jarvis uses the session identity to bind speech and pending decisions.
* Restricted grants continue to work in Work with the server's own permissions. They cannot use the machine or voice bridge. No terminal, file, token administration or arbitrary proxy routes are bridged. No microphone is available on insecure remote origins.
