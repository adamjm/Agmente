# ACP Code

ACP Code is an iOS client for coding agents. It connects to servers that speak ACP (Agent Client Protocol) or the Codex app-server protocol and shows tool calls, results, and conversation history on device.

![ACP Code screenshot](docs/app-preview-wide.jpg)

**Download**
- [ACP Code on the App Store](https://apps.apple.com/us/app/agmente/id6756249477)

**Key capabilities**
- Connect to ACP agents (Copilot CLI, Gemini CLI, Claude Code adapters, Qwen, Mistral Vibe, and others)
- Connect to Codex app-server endpoints
- View tool calls and results in the transcript
- Optional Cloudflare Tunnel + Access credentials for remote access

**Remote agents**
- Start an ACP or Codex app-server agent on a remote host and expose it over `wss://`.
- Use bearer tokens and/or Cloudflare Access service tokens when the endpoint is protected.
- Full setup: `setup.md` (local: `Agents.md`)

**Quick start: remote ACP agent with stdio-to-ws**
- Run these on your remote host (start/stop as separate commands):
```bash
npx -y @rebornix/stdio-to-ws --persist --grace-period 604800 "copilot --acp" --port 8765
```
```bash
pkill -9 -f "stdio-to-ws.*8765"
```
- Expose the port behind TLS and connect from ACP Code using `wss://<your-host>` (see `docs/remote-agent.md`).

## Repository layout
- `ACPCode/` iOS app source
- `ACPClient/` Swift package used by the app
- `AppServerClient/` Codex app-server client support

## Requirements
- Xcode (latest stable recommended)
- macOS for iOS builds

## Build (iOS)
Open `ACPCode.xcodeproj` in Xcode and run the `ACPCode` scheme on a simulator or device.

CLI build example:
```bash
xcodebuild -project ACPCode.xcodeproj -scheme ACPCode -destination 'platform=iOS Simulator,name=iPhone 16'
```

### 8 GB Macs
`scripts/app-lowmem.sh` builds, and `scripts/app-lowmem.sh test` runs the `ACPCodeTests` unit tests, with 3 compile jobs, no parallel simulator clones and no index store. It skips the UI tests. Override with `JOBS=2` or `SIM="iPhone 17 Pro"`. Close other heavy apps and keep one simulator booted.

## Tests
App tests:
```bash
xcodebuild -project ACPCode.xcodeproj \
  -scheme ACPCode \
  -destination "platform=iOS Simulator,id=<SIMULATOR_UDID>" \
  test
```

ACPClient package tests:
```bash
swift test --package-path ACPClient
```

## License
MIT. See `LICENSE`.
