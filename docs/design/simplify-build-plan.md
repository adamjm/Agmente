# One simple configuration: build contract

Status: the owner asked for the build on 2026-12-27, which approves section 6 of `simplify-plan.md`. Phase 30, D-175 to D-181.
Read `simplify-plan.md` first: it says why. This file says what is built, exactly. Where the two differ, section 9 lists it.

K1 to K8 of `simplify-plan.md` section 2 hold in every stage. A change that weakens one is a defect, whatever else it does.

## 0. Rules for everyone who works on this

- Work only in this worktree. The main checkout's `gateway/bin` is the binary of a **live gateway**. Never write there, never read or write `/Users/adammakarucha/acpt`, never stop a process you did not start, never call `launchctl`.
- Never read `.env`, `*.env`, `*.pem`, `*.key`, `*.p8`, `*.p12` or `Signing.local.xcconfig`. Tests make their own throwaway files in a temp folder.
- No `git commit`, `stash`, `checkout`, `reset` or branch change. The coordinator commits.
- Standard library only in Go and Swift. No new dependency.
- Write the failing test first. Never skip, delete or loosen a test to get green. A test of something this plan removes is deleted with it, and named in your report.
- Delete what you replace in the same change. No dead code, no "legacy" switch other than reading the old config file.
- Comments say why, in simple English, in the style of the file. Cite `D-17x` where a rule comes from one.
- Ports in tests are chosen by the system (0) or are free ones; never 8788 to 8790.
- The machine has 8 GB of memory. One heavy command at a time. Use a simulator only as section 8 says.

## 1. Stage 1: one port, not all (D-175)

Today `allowLocalBinding: true` opens every loopback port to the agent. RESULTS 2026-12-24 shows that `allowedDomains: ["localhost:PORT"]` with no local binding opens only that port, when `NO_PROXY` is empty.

- `config.Runner` gets no new key. A new pure function `config.LocalAccess(command []string) LocalMode` (file `internal/config/local_access.go`) decides per agent, in code: `LocalPorts` for `omp` and for an agent the gateway does not know; `LocalAll` for `bob` and for `claude-agent-acp`, until their probe has passed.
- `LocalPorts` applies only to a version 2 config (section 2). A version 1 config keeps what `allowLocalBinding` says.
- In the `srt` runner, an agent with `LocalPorts` gets `localhost:<port>` for the gateway proxy's port and for each model server on this Mac (a `localhost:<port>` host in its list), `allowLocalBinding` false, and `NO_PROXY` and `no_proxy` set to empty in the `/usr/bin/env` wrapper. It never gets a bare `localhost`.
- "Can reach the proxy" (`runnerReachesLoopback`) is true for such an agent.
- Probe script `gateway/scripts/probe-local-ports.mjs`: for each agent given by `BOB_BIN`, `CLAUDE_ACP_BIN`, `OMP_BIN`: with a scripted model server and a fake MCP server on this Mac, one turn without and one with a gateway tool, under each mode; also two other listeners that must stay unreached. It prints a table. Agents that are not given print `not run`.

## 2. Stage 2: the file, conversion, `setup`, `doctor` (D-176)

### 2.1 The file

`version: 2`. Default path `~/.acpcode/config.json`; `--config <file>` still names another. State folder: `state` next to the config file (links followed), unless `advanced.stateDir` is set.

| Key | Type | Rule |
| --- | --- | --- |
| `version` | 2 | Missing or 1 is the old format |
| `projects` | absolute path | The one root |
| `address` | `host` or `host:port` | Optional. No scheme or path. Set means a proxy stands in front: `trustProxy` is true. Used by `pair` |
| `agents` | object, 1 to 16 | Order counts: the first is the default. Ids as runner ids today |
| `agents.<id>.secrets` | absolute path | The `secretsFile` rules of today |
| `agents.<id>.model` | URL | `assistant` only |
| `agents.<id>.hosts` | list | Added to the known hosts |
| `agents.<id>.isolation` | `"container"` | Podman on Linux, Apple on a Mac. Absent is the sandbox |
| `agents.<id>.command` | list | Required for an id that is not `bob`, `claude` or `assistant`; refused for `assistant` |
| `advanced` | object | Optional, below |

Unknown keys are refused at every level, by name.

`advanced` keys, all optional: `push`, `connector`, `git`, `limits`, `builder` (each the block of today, same checks); `stateDir`; `moreProjects` (more roots); `productivity` (`workspace`, `timezone`, `workingHours`, `earlyBefore`, `refreshSeconds`, `proposalRetentionDays`, `runners`); `ports` (`listen`, `proxy`); `container` (`image`, `dns`, `uid`, `gid`); `agents.<id>` (`name`, `env`: more variable names to pass, `read`: more paths it may read, `image`); `testHost` (true only in tests: runs agents with no sandbox, the old `runner.kind: "host"`, `allowHost: true`).

### 2.2 How it is read

`config.Load` sees `version: 2` and turns the file into the tree of the old format, then calls the same `Validate`. So one set of checks guards both. The code is `internal/config/v2.go` (`expandV2`) and `internal/config/known.go` (what the gateway knows of each agent). Error messages name the version 2 key a person wrote, not the old one.

Known agents: the commands, variables and hosts of `config.mac-srt.example.json` before it is removed. Claude's host comes from `ANTHROPIC_BASE_URL` in its secrets file, else `api.anthropic.com`; only the host is taken, the value is never kept or shown. `assistant` makes two runners, `assistant` and `assistant-shell`, and the `productivity` block. Its model host and the name of its key variable come from `model` and the saved model settings (`internal/ompmodel`).

Fixed values: listen `127.0.0.1:8788`, proxy 8790 (also `mcpProxyPort`), time zone of the machine, 09:00 to 17:00, early before 08:00, refresh 900 s, retention 7 days, limits as today's defaults.

**Programs.** `setup` finds each program once and stores its full path in `<stateDir>/programs.json` (0600): `{"version":1,"programs":{"srt":{"path":"…","read":["…"]}, "bob":…, "claude-agent-acp":…, "claude":…, "omp":…}}`. `read` is what the sandbox must open for it (the rules in `prodsetup/programs.go`). Loading never searches `PATH`. A known agent whose program is not in the file is an error that says to run `setup`. A stored path inside a project root or the state folder is refused.

**Devices.** `<stateDir>/devices.json` (0600): `{"version":1,"devices":[{"id","identity","sha256","scope","name","created"}]}`. New package `internal/devices`: read, add, remove; atomic; one lock file for writers. The gateway loads it at start and again on SIGHUP and after a pairing. A version 2 file has no `tokens`; a version 1 file keeps its `tokens`, and `devices.json` is added to them. An id in both, or twice, stops the start. No device at all is allowed (nobody can connect until one is paired). Every lookup goes through one accessor on the server; removing a device closes its sockets and revokes its key.

### 2.3 Conversion

`config.Convert(old) (Conversion, error)` is pure: the new file's text, the programs, the devices, and a list of plain-language notes for what changes. Rules:

- The three example configs of today are kept as test fixtures in `internal/config/testdata/`. The test converts each, loads old and new, and compares: every runner's command, hosts, readable paths, variables, secrets file, isolation kind; default runner; roots; state folder; limits; ports.
- Runner ids do not change, because stored projects name them. A runner whose id is not a known one becomes an agent with `command`. The two workspace runners become `assistant` when they are called `assistant` and `assistant-shell`; else conversion stops and says so.
- What the short form cannot say goes to `advanced`. What `advanced` cannot say either (for example `weakerNetworkIsolation`, or a runner's own isolation settings that differ) stops the conversion, with the key's name. Nothing is dropped in silence. `files` is dropped with a note.
- An agent that could reach every local port and now reaches two, or the other way round, gets a note.

### 2.4 Commands

| Command | Does |
| --- | --- |
| `setup` | Below |
| `pair` | Section 3 |
| `doctor` | One line per check: `ok`, or what is wrong and how to fix it. Exit 0 when all are ok |
| `devices` | `devices` lists (id, name, paired on, can approve changes); `devices remove <id>` |

`acpcode-gateway [--config <file>]` with no command runs the gateway. `--dry-run` stays. `help` lists the four. The other commands stay and are not listed: `mcp-server`, `tool-rule`, `routine`, `harness`, `new-token`, `enrol-device`, `device-key`, `revoke-token`. `productivity setup` and `productivity status` are removed; their work moves to `setup` and `doctor`, and `internal/prodsetup` becomes `internal/setup`.

`setup`, new: asks for the projects folder; finds the agents on this machine and asks which to use; for Claude Code asks for the secrets file's path (never a value); for the assistant asks for the model server's address, then the model when there are several; asks for the address phones use (may be empty). Shows the file, asks, writes. Offers to start the gateway at login (macOS: a LaunchAgent file, written only on "yes"; it prints the `launchctl` line and does not run it). Flags give each answer for scripts: `--projects`, `--agents a,b`, `--claude-secrets`, `--model-url`, `--model`, `--model-key-env`, `--address`, `--login-item yes|no`, `--dry-run`, `--yes`. Run again: the present values are the defaults.

`setup`, old file present: converts. Shows notes and the new file, asks, backs up to `<file>.backup-<UTC>` (0600, never over a file), writes devices, programs, then the config last by rename. A refusal or failure at any step leaves the old config working, and what this run made is removed. It refuses while the file changed since it was read. It never prints a hash, key or secret value.

All of `prodsetup`'s protections stay: programs outside roots, no key folders, shims refused, `omp` 19.x, one lock, the model list with its limits, the key only by variable name.

### 2.5 Removed

`files` block and `files/url` with the files host and handler (`files.go`, `config/files.go`; an old file may still hold the block: it is ignored with one audit line `config_ignored`); `_acpcode/mcp/list` and `_acpcode/mcp/set` with what only they use; `config.example.json`, `config.mac.example.json`, `config.mac-srt.example.json`, replaced by one `config.example.json` (the file of `simplify-plan.md` 5.1); `deploy/seed-omp-srt-homes.sh`. `"files"` leaves `extensions`; `"files2"` stays.

## 3. Stage 3: `pair` (D-177)

One action: the phone is connected and can approve changes.

**On the Mac.** `acpcode-gateway pair [--name <text>]` talks to the running gateway over a Unix socket `<stateDir>/control.sock` (folder 0700, socket 0600; `srt` lets no agent open it; the peer's uid must be the gateway's own, checked with `LOCAL_PEERCRED` on macOS and `SO_PEERCRED` on Linux). No running gateway: it says so. The path may be too long for a socket (104 bytes): then the socket lives in a new 0700 folder under `os.TempDir()`, whose path is stored in `<stateDir>/control.path`.

1. The CLI asks for a window. The gateway makes a 32-byte secret, keeps only its hash in memory, and answers with it once. One window at a time; a new one replaces the old. It lasts 5 minutes and ends when the CLI goes away.
2. The CLI shows the QR code and the text `acpcode-pair:2?u=wss%3A%2F%2F<address>&s=<secret>&n=<name>`. It is shown only on a terminal, or with `--force`.
3. A phone offers. The CLI shows the phone's name (cleaned, 64 bytes) and six digits: `Does the phone show 482 913? Type yes to connect it:`. Anything but `yes` refuses.
4. On yes: the gateway stores the device and its key in one step, or neither, and sends the phone its token.

**On the wire.** The phone opens a WebSocket at path `/pair` with `Authorization: Bearer <secret>`. The normal checks come first: `Origin`, lock-out. No open window, or a wrong secret: 401, counted as a failed login. The path accepts nothing but the secret, and the secret is accepted nowhere else. Such a socket never reaches `handleMessage`: it can start nothing. At most 4 messages of 8 KiB, one offer, 5 minutes.

| From | Message |
| --- | --- |
| Gateway | `{"type":"hello","commit":"<64 hex>"}`, at once when the socket opens |
| Phone | `{"type":"offer","version":1,"name":"Adam's iPhone","publicKey":"<PEM, P-256>"}` |
| Gateway | `{"type":"check","nonce":"<32 hex>","gatewayId":"<32 hex>"}` |
| Gateway | `{"type":"paired","token":"…","device":"…","identity":"owner","gatewayId":"…"}` then close 1000 |
| Gateway | `{"type":"refused","reason":"declined" \| "expired" \| "used" \| "bad_key" \| "bad_offer"}` then close 1008 |

- The first valid offer takes the window. Every later socket with the secret gets `used`, also after the first one drops. A dropped first socket ends the window.
- Digits: SHA-256 of `acpcode-pair-v2\n<gatewayId>\n<nonce>\n<sha256 hex of the key's SPKI DER>\n<sha256 hex of the secret>`, first 4 bytes as a big-endian number, modulo 1000000, six digits with leading zeros. No newline at the end. "The secret" is its 43-character text, not the decoded bytes. Vector, tested on both sides: gatewayId `0123456789abcdef0123456789abcdef`, nonce `00112233445566778899aabbccddeeff`, SPKI DER `3059301306072a8648ce3d020106082a8648ce3d03010703420004` followed by the bytes 00 to 3f, secret `Ab3_-` followed by 38 times `x`: digits `451904`. The gateway makes a fresh nonce per socket and sends `commit` before it sees any key: the SHA-256 hex of `acpcode-pair-commit-v2\n<gatewayId>\n<nonce>`, no newline at the end. The phone sends its offer only after a valid `hello`, and on `check` it recomputes the commitment from the nonce and gateway id; if it differs it shows no digits, deletes its key and says that the connection is not safe. So someone in the middle must fix the phone's nonce and gateway id before seeing the phone's key, and its own key before seeing the Mac's nonce: matching digits is a guess, 1 in 1,000,000 per window. Vector for the same gatewayId and nonce: `293612cff56eb91c9ffd703618c797281b52858720265f27c116fba5fbcaae4b`.
- **Limit, accepted.** The digits protect the Mac: they stop a wrong phone. They do not protect the phone: someone who can break TLS and has the code could pair the phone with a false gateway, or read the token while relaying. TLS (and the client certificate, where the proxy asks for one) is the protection there. A second tap on the phone would close the first case; it is not built, to keep pairing to one yes.
- The device id is made by the gateway: the name in lowercase `[a-z0-9-]`, at most 40 characters, then `-` and 4 hex. Scope `full`, identity: the one all present full devices share, else `owner`.
- The token is sent once, over that socket only, never logged or shown on the Mac. Audit: `pair_opened`, `pair_offered`, `pair_done` (device), `pair_refused` (reason).
- The old `pair <device> <identity> --url` and version 1 codes are removed, in the CLI and in the app. The app says that a version 1 code needs a newer gateway.

**In the app.** Scan or paste a version 2 code. The app makes a **new** device key for that server, connects to `/pair` (same TLS policy, pins and client certificate as a normal connection), shows the six digits large, with "Check that your Mac shows the same number, then type yes there" and Cancel. On `paired`: the server, token, key, gateway id and device id are saved together, or none is. A server with the same address is updated after a question. On any failure the new key is deleted, and one plain sentence says why. A link that opens the app still never starts a pairing (D-041). The token field by hand stays under Advanced.

## 4. Stage 4: tools (D-178)

### 4.1 Gateway

- **New tools ask.** `toolrules.Effective`: a tool with no review of its present definition, which the owner has not set off, is `asks` (it was off). Owner-off stays off, also after its definition changes. `ModeSession` and `ModeCode` then follow one path: delete `decideCode` when nothing is left of it. In a run such a tool queues a proposal; in a rehearsal it is recorded. It never runs. Migration: stored rows that the owner never set follow the new rule; rows the owner set off stay off. A held call says when the tool is new (as `Unreviewed` does today). Tools of an imported agent follow the same rule.
- **One choice.** `mcp/rules/set` takes `choice: "off" | "ask" | "allow"` and, with `allow`, `because: "reads" | "undoable"`. It replaces `rule`, `class` and `reversible` on the wire; `reviewedHash` and `revision` stay. `allow` + `reads` stores class `read`, reversible, runs. `allow` + `undoable` stores class `change`, reversible, runs. `ask` stores asks and leaves class and reversible as they are. `allow` with no `because`, or for a tool of class `send`, is refused (`-32001`, `needs_reason`, `send_cannot_run`). To take `send` away from a tool the owner uses the host command.
- `rules/get` returns `choice` (what a call gets now), `isNew`, `canAllow`, and keeps `name`, `description`, `inputSchema`, `schemaHash`. `rules/list` counts `allow`, `ask`, `off`, `new`.
- The host's `tool-rule set` keeps its flags and the same checks.
- **The phone's own servers end.** A phone's `mcpServers` in `session/new`, `load` and `resume` is replaced by the gateway's list; when it was not empty, one audit line `mcp_phone_ignored` (a count, no names). The kept list of D-088, `mcp_guard.go` and the stdio and `alwaysAllow` checks for phone entries go. Bob's own `mcp.json` is Bob's; `projects/list` gets `ownMcp: true` for a project that has a `.bob/mcp.json` with at least one server (read by the D-063 rules, never followed out of the project).
- **Containers get no gateway tools.** An agent that cannot reach the proxy gets no gateway server at all; its address and secrets are never sent (K5). `agentServerJSON` and the merging of whole entries go. `initialize` `runners[].mcpProxy` already tells the app.
- `initialize` adds the extension `"toolChoice"`. It is there whenever the proxy is configured; the `mcp/rules/*` methods then work with or without the productivity workspace.
- `_acpcode/mcp/servers/setDefault {id, enabled}` → `{id, defaultEnabled}`: is this server given to new sessions. Full scope, no signature: a phone may already switch any listed server on in one session (`servers/setEnabled`), and tool choices still decide what runs. It changes nothing else of the entry, so it works for programs too.

### 4.2 App

- One Tools screen, reached from Settings and from Productivity: servers with an on/off switch (on = given to new sessions, changed with `servers/setDefault`), a server's tools each Off, Ask or Allow, a "New" mark, a search field when there are more than 10.
- Allow asks once: "Does this tool only read, or can what it does be undone?" with "It only reads", "It can be undone", "Neither: keep asking". The last keeps Ask. The tool's description is shown as untrusted plain text. Saving uses the gate of today.
- The phone's own list, its editor, its Keychain headers and its sending go. On the first open of Tools with entries left, "Move N servers to the gateway" offers each once, by the signed path that exists; what the person does not move is deleted after a confirmation, with its Keychain items. Nothing is sent to any agent from the old list meanwhile.
- A project with `ownMcp` shows "This project has its own MCP servers. Bob starts them itself." on the project screen.

## 5. Stage 5: approvals and sessions (D-179)

- **Gateway.** The project switch ends: `projects/setAutoApprove` is gone (`-32601`); `autoApprove` leaves `projects/list`; a migration clears `projects.auto_approve`, and nothing reads it. A session acts without asking only when its own setting is on. `sessions/setAutoApprove` takes a boolean (null means false). Every stored session setting is cleared by the same migration. Audit as today. The workspace, planning and gateway-tool rules do not change: "act without asking" never answers a held gateway tool.
- `initialize` `runners[]`: `assistant-shell` gets `shellOf: "assistant"`. `defaultRunner` never names it.
- **App.** Session: "Ask me" or "Act without asking", for that session only; the choice is never stored or preselected, and switching it on is confirmed. The project toggle and "inherit" go.
- New session: agent and text; one "Options" row opens model, mode, tools, approval, separate copy. The row's second line says what differs from the default. One sheet for Code and Productivity stays (FR-105).
- One Assistant: a runner with `shellOf` is never listed. In a Productivity session "Allow shell commands" is a switch, off each time, and picks the shell runner. In an ordinary project the assistant is one row.

## 6. Stage 6: tasks (D-180)

- **Own list.** Table `own_tasks` (id 32 hex, title at most 500 characters, due date or none, done time, created, updated, client id); schema version plus one. The source id is `gateway`, which no MCP server can have. It is always a task source, without a server: `today`, `upcoming` and `tasks` hold it; `act` `task_add` goes to it unless a server is used for tasks; `task_done` follows the item's `serverId`. New in `act`: `task_undo` for its own tasks. `clientId` rules of D-157 hold. At most 5,000 open tasks. Done tasks are deleted after 30 days.
- **Agents.** In the workspace the proxy lists two gateway tools: `gateway_tasks_list` (runs) and `gateway_task_add` (follows Ask, as any change). A run queues it as a proposal. No tool finishes or deletes a task.
- **Use a server.** `_acpcode/productivity/source/propose {serverId, kind: "tasks" | "events", tool?}`: the gateway picks a reading tool by its name and schema, calls it **only if the owner has set it to Allow because it reads**, and works out the fields from the answer. Result: `{tool, needsAllow?, mapping, mappingHash, sample: [{title, start?, due?}] (at most 5), problems, writes: {task_add?, task_done?}}`. It stores nothing. One at a time, 20 s.
- `_acpcode/productivity/source/set {serverId, kind, mapping, signature}`: signed by the device key, action `source_set`, over the mapping's exact bytes. It stores the mapping as `mapping put` does, merged with the other kind, and refreshes. `source/clear {serverId, kind}` needs no signature: it only takes away.
- `productivity/info` gets `sources: {tasks: id | null, events: id | null}`. A server used for tasks replaces the own list as the place for new tasks; own tasks stay visible.
- **Shapes, exactly.** `info.sources` is `{"tasks": "<server id>" | null, "events": "<server id>" | null}`; absent on an older gateway. `mapping` is a JSON text (a string), sent back unchanged; `mappingHash` is the SHA-256 hex of its UTF-8 bytes. The signature's content hash for `source_set` is the SHA-256 hex of `<serverId>\n<kind>\n<mapping>`, so a signature for one server or kind fits no other. `writes` is `{"task_add": bool, "task_done": bool}`. `problems` is a list of plain sentences; with any, `set` is refused. `needsAllow` is a bool. Writes found by the gateway are part of `mapping`. `task_undo` is `{action: "task_undo", serverId: "gateway", itemId, clientId?}`. `set` and `clear` answer `{sources}`.
- **App.** Tasks works on a fresh gateway. In a server's screen: "Use for tasks", "Use for calendar" → a preview of what would be read → "Use" with Face ID; "Stop using". The text that asked for a mapping file goes. The host's `mapping put` stays, unlisted.

## 7. Stage 7: clean up (D-181)

- `docs/SETUP.md`, one page: install, `setup`, `pair`, `doctor`, update. `MAC-SETUP.md` becomes `docs/REFERENCE.md`: what is still true, in the order of the config keys; the old sections on writing the config by hand go.
- A test counts what `simplify-plan.md` 5.4 promises: values in the example (5), keys a person meets (8 and `advanced`), listed commands (4), example files (1).
- The old format is still read. Removing it is one release later (decision 6), a task that stays open.

## 8. How it is checked

- Gateway: `(cd gateway && gofmt -l . && go vet ./... && go test ./...)`, then `go build -trimpath -o bin/acpcode-gateway ./cmd/acpcode-gateway` and the wire tests that the change touches (`node --test gateway/test/<file>`), then all: `npm test --prefix gateway`.
- App: `swift test --package-path ACPClient`; `xcodebuild -project ACPCode.xcodeproj -scheme ACPCode -destination 'platform=iOS Simulator,id=2408CA79-DABD-4C07-938C-88D00845EA1C' -derivedDataPath /private/tmp/claude-501/s/963254437186/scratchpad/dd -parallel-testing-enabled NO -only-testing:ACPCodeTests test`. Only that simulator (iPhone 17 Pro). The booted iPhone 17 and iPad Air belong to someone else.
- Real sandbox: `ACPCODE_TEST_SRT=/Users/adammakarucha/acpcode-probes/srt/node_modules/.bin/srt`, omp at `/Users/adammakarucha/acpcode-probes/omp19/node_modules/.bin/omp`, bun in `/Users/adammakarucha/acpcode-probes/bun/node_modules/.bin`. Read and run only; write nothing there.
- Everything at the end: `scripts/check.sh` in this worktree.

## 9. Differences from `simplify-plan.md`, and why

1. Conversion may write `advanced`, and `advanced` has keys the plan does not name (`stateDir`, `moreProjects`, `ports`, `agents.<id>.env` and `read`, and more). Without them a live config could not convert to "the same commands, hosts and folders". A new `setup` writes none.
2. The state folder is next to the config file, so the common old layout needs no key.
3. The old format is not removed in this build (decision 6 says one release after).
4. A phone's MCP entries are ignored and audited, not refused, so a phone with an older app still gets a session.
5. Six more commands stay unlisted, because tests, Shortcut tokens and host-only settings (`send`, `sandbox: "none"`) need them.
6. The secret check in pairing uses a WebSocket, because it already carries the client certificate and pins.
