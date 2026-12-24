# Measure a Linux PC or Mac from the hub

Each peer serves one authenticated machine summary over Tailscale. It has no web page, terminal, editor, file access, cleanup, usage or process listing. Both ends need a build with peer support. Leave the hub running in normal mode.

## On each peer

1. From the same revision build `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o boxdeck-peer .` for Linux x86-64. For an Apple Silicon Mac use `GOOS=darwin GOARCH=arm64`, or `GOOS=darwin GOARCH=amd64` for Intel. Copy the matching executable to the target user's `~/.local/bin/boxdeck-peer` with mode 0700. Skip the normal dashboard installer.
2. Sign in to Tailscale and run [`tailscale ip -4`](https://tailscale.com/docs/reference/tailscale-cli#ip). Limit tailnet access to the hub on TCP 8100. Substitute that peer's IPv4 address for the example below. The server verifies it with the local Tailscale CLI before binding.
3. In a private shell, create a separate config and mint one read token per peer. The following commands assume a fresh peer config. Keep the token out of logs, command arguments, service files and source control.

```sh
umask 077
mkdir -p "$HOME/.config/boxdeck"
export BOXDECK_CONFIG="$HOME/.config/boxdeck/peer.json"
( set -C
  printf '%s\n' '{"peerOnly":true,"bind":"100.90.8.7","port":8100}' > "$BOXDECK_CONFIG"
) && "$HOME/.local/bin/boxdeck-peer" token new --read-only hub
```

The command prints the token once and stores it in `readOnlyTokens` in the mode 0600 config. Transfer it privately to the hub. Use the appropriate user service below.

### Linux

Save this [systemd user unit](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html) as `~/.config/systemd/user/boxdeck-peer.service`. Create the parent directory if needed.

```ini
[Unit]
Description=Boxdeck machine totals
[Service]
ExecStart=%h/.local/bin/boxdeck-peer serve
Environment=BOXDECK_CONFIG=%h/.config/boxdeck/peer.json
Restart=on-failure
RestartSec=15
[Install]
WantedBy=default.target
```

Run `systemctl --user daemon-reload` and `systemctl --user enable --now boxdeck-peer.service`. Check `systemctl --user status boxdeck-peer.service`. The user manager must remain running for measurements after logout.

### Mac

Save this [LaunchAgent](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html) as `~/Library/LaunchAgents/dev.boxdeck.peer.plist`. Create the directory if needed. Replace both occurrences of `/Users/example` with the absolute home directory.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>Label</key><string>dev.boxdeck.peer</string>
  <key>ProgramArguments</key><array>
    <string>/Users/example/.local/bin/boxdeck-peer</string><string>serve</string>
  </array>
  <key>EnvironmentVariables</key><dict>
    <key>BOXDECK_CONFIG</key><string>/Users/example/.config/boxdeck/peer.json</string>
  </dict>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>15</integer>
</dict></plist>
```

From the signed-in desktop session, run [launchctl](https://manp.gs/mac/1/launchctl) after checking the plist.

```sh
plist="$HOME/Library/LaunchAgents/dev.boxdeck.peer.plist"
plutil -lint "$plist" && launchctl bootstrap "gui/$(id -u)" "$plist"
launchctl print "gui/$(id -u)/dev.boxdeck.peer"
```

## On the hub

Append one object per peer to the existing `boxes` array in the private hub config (mode 0600). Give each a distinct label. Replace the address and token placeholder. Keep any existing entries. No shared fleet token is required.

```json
{"name":"Fern","url":"http://100.90.8.7:8100","summaryOnly":true,"token":"<that peer's bdr_ token>"}
```

Restart the hub when ready. Wait for pending TV pairings to finish first. In Machines, check for memory and disk totals. CPU and network rates may need a second sample. A sleeping or unreachable peer has no current measurements. An unauthenticated GET to `/api/mind/machines/local?summary=1` returns 401. Other routes including `/api/health` return 404.

## Undo

1. Stop the peer. On Linux run `systemctl --user disable --now boxdeck-peer.service`, remove that unit and run `systemctl --user daemon-reload`. On Mac run `launchctl bootout "gui/$(id -u)" "$HOME/Library/LaunchAgents/dev.boxdeck.peer.plist"` and remove that plist.
2. With the same `BOXDECK_CONFIG` set to the peer file, run `~/.local/bin/boxdeck-peer token list` and `~/.local/bin/boxdeck-peer token revoke PREFIX` using the matching prefix. Stop or restart a running peer for token changes to take effect. Remove only the dedicated peer file and executable if retiring it.
3. Remove that peer's entry from the hub and restart the hub when ready. Retire the matching tailnet rule if it was added solely for this peer.
