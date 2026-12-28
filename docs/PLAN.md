# Plan

Status key: [ ] not started · [x] done and checked · [!] blocked (reason in RESULTS.md)

Phase order follows dependencies, with no-credential work first (D-004). Each phase names the tests it closes. A phase is complete when each of its tests has a result in RESULTS.md. A FAIL is a valid result if it has a decision entry.

## Phase 0 — Scaffold check (no credentials)

Goal: the overlay sits at the fork root and the check gate passes. Closes T-1.

- [x] 0.1 Unzip the overlay at the fork root. Run `git status`. Confirm that only `CLAUDE.md` is modified and all other entries are new files.
- [x] 0.2 In `.gitignore`, replace the line `.claude/` with three lines: `.claude/*`, `!.claude/settings.json`, `!.claude/commands/` (D-011). Check: `git status --untracked-files=all .claude` lists `settings.json` and `commands/next.md`, and `git check-ignore .claude/settings.local.json` prints that path.
- [x] 0.3 Run `npm ci --prefix gateway`.
- [x] 0.4 Run `scripts/check.sh`. Record T-1.
- [x] 0.5 On macOS, confirm that `scripts/check.sh` runs the `ACPClient` and `AppServerClient` Swift package tests and that they pass.

Plan notes:
- The scaffold build applied the overlay to upstream commit `87f224e`, tested the 0.2 change, and ran 0.3 and 0.4 on Linux (Swift skipped). See RESULTS.md. Run them again in your fork.
- 2026-11-06 macOS fork run: 0.1 to 0.3 done. 0.4: env test fixed by D-012. 0.4 and 0.5 pass with Xcode 27.2 (RESULTS 2026-11-06).

## Phase 1 — Gateway admission and guard (no credentials)

Goal: no unauthenticated client can reach an agent. Closes T-2 to T-13.

- [x] 1.1 Config loader with validation; refuse a non-loopback host (FR-2, NFR-14). Check: T-5.
- [x] 1.2 Token auth before upgrade with SHA-256 hashes and constant-time compare (FR-1). Check: T-2, T-3.
- [x] 1.3 Reject requests with an `Origin` header (FR-3). Check: T-4.
- [x] 1.4 Per-address auth rate limit, with `X-Forwarded-For` trusted only from loopback when `trustProxy` is true (FR-8). Check: T-10.
- [x] 1.5 Agent caps per identity and total (FR-5). Check: T-7.
- [x] 1.6 Spawn only the configured command, with an environment allow-list (FR-4). Check: unit test `agent-process`.
- [x] 1.7 Guard: one JSON object per message, size cap, `cwd` inside roots (FR-6, FR-7, NFR-3). Check: T-6, T-8, T-9.
- [x] 1.8 Audit log with method names only (FR-9). Check: T-13.
- [x] 1.9 Measure NFR-1 and NFR-2. Check: T-11, T-12.
- [x] 1.10 Write `scripts/make-client-cert.sh`: create a client CA and one device certificate as `.p12`, with OpenSSL. Check: the script's `--dry-run` prints the commands; `openssl verify` passes on the output.
- [ ] 1.11 Deploy on the host: Caddy with `deploy/Caddyfile`, gateway with `deploy/acpcode-gateway.service`. Check: `curl` without a client certificate fails the TLS handshake; with the certificate and no token it gets 401. Audit 2026-12-24: BLOCKED: no Linux host (see Backlog).
- [ ] 1.12 Point the current, unmodified ACP Code app at the gateway with a token, using a local agent such as `bob acp` or another ACP CLI. Check: a prompt round-trips. Record the agent and version. Audit 2026-12-24: a prompt round-trip with Bob is recorded for the fork build (RESULTS 2026-11-07). Missing: the unmodified upstream app that the check names, or an owner decision that the fork build is enough.
- [x] 1.13 Interim guard against two Bob processes on one task store (F-21, D-015): free the agent slot on the agent's `exit`, not on socket close; set `maxAgentsPerIdentity` and `maxAgentsTotal` to 1 in `config.example.json`. Check: gateway test "D-015: a closed socket keeps its slot until the agent has exited" passes, and fails against the old release point.

Stop condition: if T-12 p95 overhead is above 5 ms, add a decision entry and stop for review.

Plan notes:
- Tasks 1.1 to 1.9 were built and checked with the scaffold. See RESULTS.md.
- `deploy/` files are examples. Mark each directive "verify" until 1.11 passes.

## Phase 2 — iOS client hardening (macOS, no credentials)

Goal: the app keeps secrets in the Keychain and cannot send them in clear text. Closes T-14 to T-17.

- [x] 2.1 Add `ACPCode/Security/KeychainStore.swift` (generic password items, `kSecAttrAccessibleWhenUnlockedThisDeviceOnly`) with unit tests.
- [x] 2.2 Migrate `token`, `cfAccessClientId` and `cfAccessClientSecret` from Core Data to the Keychain at launch. Erase the Core Data values. Check: T-14.
- [x] 2.3 Add one scheme policy function: allow `ws` only for loopback, `.local` and RFC 1918 hosts; default to `wss` in `ServerManagementViews.swift` and `AppViewModel.swift`. Check: T-15.
- [x] 2.4 Cap frame and message size at 16 MiB in both `URLSessionWebSocketProvider.swift` files; close with 1009. Check: T-16.
- [x] 2.5 Decide in DECISIONS.md whether to extract one shared WebSocket package now or later. Reason: the transport is duplicated (review finding C6).
- [x] 2.6 Add optional SPKI pinning with `sec_protocol_options_set_verify_block`. Check: T-17.
- [x] 2.7 Import a client identity (`.p12`) to the Keychain and present it with `sec_protocol_options_set_local_identity`. Check: connect through Caddy from phase 1.11.
- [x] 2.8 Set `NSFileProtectionComplete` on the Core Data store and exclude it from backup. Check: unit test reads the file attributes.

Plan notes:
- 2026-11-06 plan, awaiting owner approval. Code read: `SessionStorage.swift` (`fetchServers`, `saveServer`, `deleteServer`), `Persistence.swift`, `AppViewModel.swift` (`defaultScheme`, `validateServerConfiguration`), `ServerManagementViews.swift`, both `URLSessionWebSocketProvider.swift` files, `ACPCode.xcdatamodel`, `Info.plist`. The Xcode project uses synchronized folders (`objectVersion = 77`), so new files under `ACPCode/Security/` and `ACPCode/Fork/` join the target without project-file edits.
- Order: 2.5, 2.1, 2.2, 2.8, 2.3, 2.4, 2.6, then 1.10, then 2.7. Reason: 2.5 extracts the transport that 2.4, 2.6 and 2.7 change. 2.2 and 2.8 both touch the store. 2.7 needs the certificates from 1.10.
- 2.5 (decided, D-017): extract the transport now. A new local package `ACPCodeTransport/` holds one `NativeWebSocketConnection` (NWConnection, handshake, frame parser, 16 MiB cap, TLS options: SPKI pins and client identity). `ACPClient` and `AppServerClient` add it as a path dependency. Their `URLSessionWebSocketProvider` files become thin adapters to their own `WebSocketProviding`, `WebSocketConnection` and `WebSocketEvent` types, so neither package's public API changes. Then 2.4, 2.6 and 2.7 change one file. Tests move with the code to `ACPCodeTransport/Tests`; the existing ACPClient and AppServerClient transport tests must still pass unchanged. `scripts/check.sh` runs `swift test` for the new package too.
- 2.1 `ACPCode/Security/KeychainStore.swift`: generic-password items, service `com.acpcode.server`, account `<serverId>/<field>`, `kSecAttrAccessibleWhenUnlockedThisDeviceOnly`, `kSecAttrSynchronizable` false. API: `set`, `get`, `delete`, `deleteAll(serverId:)`. Tests in `ACPCodeTests/KeychainStoreTests.swift` (app-hosted, so the simulator Keychain is available): round trip, overwrite, delete, and the stored accessibility attribute read back.
- 2.2 Migration in `ACPCode/Security/ServerSecretMigration.swift`. It runs once at launch and on every `fetchServers`. For each `StoredServer` with a non-empty `token`, `cfAccessClientId` or `cfAccessClientSecret`, it writes the value to the Keychain, reads it back, then sets the Core Data attribute to nil and saves. The Keychain write comes first, so a crash in between leaves the secret in both places and never in neither. The changes are hooks in `SessionStorage` (`fetchServers` reads secrets from the Keychain, `saveServer` writes them there and stores nil, `deleteServer` calls `deleteAll`). The model keeps the attributes (no model migration), always nil. Check T-14 on a temp SQLite store. Extra check: after the erase and a WAL checkpoint, the store files do not contain the token bytes. This needs SQLite `secure_delete`, set in 2.8.
- 2.8 In `Persistence.swift`: `NSPersistentStoreFileProtectionKey: FileProtectionType.complete`, SQLite pragma `secure_delete = ON` (so erased secrets do not stay in free pages), and `isExcludedFromBackup` on the `.sqlite`, `-wal` and `-shm` files. Risk: with `complete`, the store cannot be opened while the device is locked, and `Persistence` calls `fatalError` on a load failure. Phase 3 push handling may open the store in the background. This task replaces the `fatalError` with an error state the app can recover from. If background access turns out to be needed, a D-n entry can choose `completeUntilFirstUserAuthentication`. Check: a unit test reads the protection and backup attributes. The simulator does not enforce data protection, so it is checked on a device later.
- 2.3 (revised, D-018, D-019) `ACPCode/Security/TransportPolicy.swift`: `validate(url:localOnly:buildIsDebug:)`. `wss` is allowed unless "Local only" is on and the host is not local. `ws` is allowed only for loopback in Debug builds (`#if DEBUG`), or for loopback, `.local` and RFC 1918 when the server is marked "Local only". Everything else is refused, including Tailscale `100.64/10` and IPv6 unique-local `fc00::/7`. A new Boolean Core Data attribute `localOnly` (default false) goes in the same lightweight model version as `spkiPins` (2.6), created here. The add-server form gets a "Local only" toggle. While it is off, the scheme picker offers only `wss` (and `ws` in Debug). While it is on, it offers `ws` and `wss` and shows a warning that the token is sent unencrypted on the local network. Defaults become `wss` with "Local only" off (`ServerManagementViews.swift` lines 8, 41, 106-108, 360, 376; `AppViewModel.swift` lines 15, 22). The policy runs in `validateServerConfiguration` and at connect time in both view models, before `makeConnection`. A saved `ws` server that the policy refuses stays in the list and shows a clear error until edited. Check T-15: pure policy tests for each case, plus a recording mock `WebSocketProvider` showing zero `makeConnection` calls for refused URLs. Existing tests that use `ws://` hosts are updated in the same change, because FR-11 changes that behaviour, and each one is listed in RESULTS.
- 2.4 Both providers: `maxMessageBytes = 16 MiB`. `parseFrameFromBuffer` checks the declared length as soon as the frame header is read, before waiting for the payload, so a 17 MiB header never makes the buffer grow. Continuation frames check the reassembled total. On overflow: send close 1009, then throw. Check T-16 in each package against a loopback `NWListener` test server that sends a 17 MiB frame header. Pass: close code 1009, and the read buffer never grows past the cap plus one read chunk.
- 2.6 Optional per-server SPKI pins: a new optional Core Data attribute `spkiPins` (base64 SHA-256 of SubjectPublicKeyInfo DER; not a secret), so a lightweight model version. The providers get a TLS configuration through a new initializer, and `makeConnection(url:)` stays the same. The verify block runs normal trust evaluation (`SecTrustEvaluateWithError`) and also requires one certificate in the chain to match a pin. Pinning adds to trust; it never replaces it. SPKI DER is rebuilt from `SecCertificateCopyKey` plus the ASN.1 header for RSA 2048/4096 and EC P-256/P-384. Unit tests use public test certificates (no private keys) as fixtures. T-17 runs against a local TLS server started by a test script (`openssl s_server` with a throwaway certificate made at run time in a temp folder), with the result recorded. Advice: pin the issuing CA or keep two pins, because a Let's Encrypt leaf key may rotate on renewal (verify for Caddy).
- 1.10 before 2.7: `scripts/make-client-cert.sh` with OpenSSL (`/usr/bin/openssl` is present). Its output goes to a gitignored folder.
- 2.7 Import a `.p12` with the document picker and `SecPKCS12Import` (passphrase entered once, never stored). Store the identity in the Keychain with `kSecAttrAccessibleWhenUnlockedThisDeviceOnly` and reference it per server by persistent reference. Present it with `sec_protocol_options_set_local_identity`. Check: connect through Caddy. Caddy v2.11.9 is installed on this Mac (owner, 2026-11-06). Until the host deploy (1.11), a local Caddy with the `deploy/Caddyfile` client-CA block and `tls internal` is used for this check.
- Tests per task: the new unit tests, then `swift test` for both packages, then the full `ACPCodeTests`. 2.3 and 2.4 change the connect path, so `CodexServerViewModelTests` and `ViewModelSyncTests` must pass (CLAUDE.md upstream rule). 2.3 changes the add-server form default, so the relevant `ACPCodeUITests` run too.
- Checked, no change needed: `Info.plist` already has `NSAllowsArbitraryLoads` false and `NSAllowsLocalNetworking` true. The token and client-secret fields are already `SecureField`.

## Phase 3 — Projects, sessions and git (no Bob credentials)

Goal: sessions keep running with the phone offline; git state is correct and safe. Closes T-18 to T-31. Uses the fake agent; APNs delivery (3.11) needs an APNs key.

Gateway:
- [x] 3.1 Extend `gateway/test/fixtures/fake-agent.mjs` with Bob's behaviours: turns that take time, `session/request_permission`, `session/load` and `session/resume` that are refused with `-32600` while a turn runs and that rebuild the session and replay coalesced history after the response when idle (F-12), session persistence across restarts, and a shared-store mode that loses the earlier writer's turn when two fake processes open one session (F-21).
- [x] 3.2 Choose the SQLite driver for the Go gateway in a D-n entry (D-007's `node:sqlite` no longer applies, D-021).
- [x] 3.3 Project registry and `_acpcode/projects/*`. Check: T-25.
- [x] 3.4 Agent supervisor: start the project's container and Bob on the first request (FR-45, D-016); one agent per project, independent of sockets; start a replacement only after the old process emits `exit`; take an exclusive lock on the project's `HOME` (container name `acpcode-<projectId>`) before spawn (D-015). Supersedes D-006. Check: two sockets for one project share one process; a second gateway on the same project is refused; re-run `gateway/scripts/probe-bob-races.mjs` and the second socket's load reaches the same Bob and is refused.
- [x] 3.5 Event log with sequence numbers. Check: T-20.
- [x] 3.6 `_acpcode/sessions/subscribe` with replay. Check: T-18, T-19.
- [x] 3.7 Load and resume guard (FR-20). Check: T-21.
- [x] 3.8 `_acpcode/sessions/index`.
- [x] 3.9 Approval queue with timeout. Check: T-22, T-23.
- [x] 3.10 Push payload builder. Check: T-24.
- [!] 3.11 APNs delivery with token-based auth (`.p8`). Check: T-48. The wire part and the Go unit tests pass against a fake APNs server (D-053 to D-055). BLOCKED: the device part needs a real `.p8` key, the Apple account and an iPhone (`BLOCKED:` in RESULTS; see docs/PUSH-TESTING.md Part E).
- [x] 3.12 Idle close (FR-24) and project stop when idle (FR-45): stop Bob, then the container; wait for exit before any restart. Check: T-46.
- [x] 3.13 Container exec runner for git with the safe flags, timeout and output cap. Check: T-26, T-27.
- [x] 3.14 `git/status`, `git/diff`, `git/log` with path allow-list and deny-list. Check: T-28, T-29, T-30.
- [x] 3.15 Turn snapshots and `git/turnDiff`. Check: T-31.
- [x] 3.16 File watcher and debounced `git/changed` (NFR-9).

App:
- [x] 3.17 Projects and sessions home screen; new-session sheet picks a project (FR-26).
- [x] 3.18 When connected to the gateway, `openSession` subscribes with `afterSeq` instead of sending `session/load`. Remove the `X-Client-Id` reattach.
- [x] 3.19 Approvals inbox and badge.
- [x] 3.20 Push registration and deep link to a session. (Deep link and permission and token capture done; sending the token to the gateway and push delivery are BLOCKED, see RESULTS and D-041.)
- [x] 3.21 Branch chip, Git tab, and turn diff in the file-change row (FR-31). (Built and unit-tested; not run against a live gateway in the simulator, see RESULTS and D-042.)

Stop condition: if T-21 shows the agent still receives a load during a turn, stop. Do not build app work on top of it.

Plan notes:
- 2026-11-06 plan, approved by the owner on 2026-11-06 (D-020 settles the pending-approval question). Code read: `gateway/src/*.js`, `gateway/test/fixtures/fake-agent.mjs`, the app's `openSession` and prompt pre-flight in `ServerViewModel.swift`. Checked: `node:sqlite` on Node v24.5.0 writes 10,000 events in 7 ms and reads them in 4 ms (in memory), and prints an `ExperimentalWarning`. Podman 5.6.2 runs.
- **Milestones, each ending in a report and a stop:** 3A sessions core (3.1 to 3.9, 3.12; T-18 to T-23, T-25, T-46). 3B git (3.13 to 3.16; T-26 to T-31). 3C push (3.10, T-24; 3.11 is BLOCKED: needs an APNs `.p8` key and a device). 3D app (3.17 to 3.21). The T-21 stop condition is checked at the end of 3A, before any app work.
- **Socket model (supersedes D-006, by a new D-n entry):** a phone socket no longer owns an agent. A socket is an authenticated client (identity, device). The gateway keeps one agent per project (3.4) and routes by project: `session/new` by its `cwd` (it must be a registered project's path or inside one), every other session method by `sessionId`. The caps count running project agents (`maxAgentsTotal`); a new limit, `maxConnectionsPerIdentity` (default 8), caps sockets.
- **Message ids:** several phones share one agent, so the gateway gives each forwarded request its own agent-side id, and maps the response back to the socket and id it came from. An agent-to-client request is sent to subscribers under a gateway id (see approvals).
- **`initialize`:** the gateway answers it. The result is the agent's capabilities, captured when the project's agent first starts, or the fixture before any agent has run, plus `_meta["acpcode/gateway"] = { version, extensions: [...] }` so the app can detect the gateway. Toward the agent, the gateway sends its own `initialize`, with `clientCapabilities: {}` (no fs, no terminal: the phone has no project files). Agent requests other than `session/request_permission` get `-32601`.
- **Load and resume guard (3.7, FR-20, F-12, D-014):** the gateway knows which sessions are live in the current agent process. When the phone sends `session/load` or `session/resume` for a live session, the gateway answers it itself, with the cached `modes`. For the unmodified app, which then expects history, it replays the logged `session/update` events to that socket. After an agent restart, the gateway sends `session/load` once, with no turn running, and drops Bob's replayed history instead of logging it again (T-21). This also keeps the current app working until 3.18.
- **Event log (3.2, 3.5, D-007):** confirm `node:sqlite` (WAL, `synchronous=NORMAL`) in a D-n entry. Node 22.13 or later runs it without a flag, so `check.sh` raises its Node minimum from 22.12 to 22.13. Database: `<stateDir>/gateway.db` (new config key `stateDir`), tables:
  - `events(session_id, seq, ts, kind, message)`, one row per agent-to-client message for a session (updates, permission requests, the prompt response), plus gateway events (`turn_started`, `turn_ended`, `status`, `approval_answered`). `seq` starts at 1 per session and increases by 1.
  - `sessions(session_id, project_id, title, status, last_activity, created)`.
  - `reads(identity, session_id, last_seen_seq)`, for unread counts shared by all devices of one identity (FR-25).
  - `projects(id, name, path, default_mode, created)`.
  - `approvals(id, session_id, agent_request_id, tool_call, options, since, answered_by, outcome)`.
  - No retention limit yet; that is an open question.
- **Subscribe (3.6):** `_acpcode/sessions/subscribe {sessionId, afterSeq}` registers the live listener first, then reads the replay. It sends `_acpcode/event` notifications in `seq` order with no duplicates, and returns `{ headSeq }`.
- **Approvals (3.9, D-009):** each `session/request_permission` is logged and sent to subscribers as an event with a gateway `approvalId`. A phone answers with `_acpcode/approvals/answer {approvalId, optionId | cancelled}`, or with a plain JSON-RPC response to the forwarded id (the current app). The first answer goes to the agent. A later one gets error "answered elsewhere" (as a method error, or as an `_acpcode/notice` for a plain response). On timeout the gateway picks a reject option, or `cancelled`, never an allow. Timeout key `limits.approvalTimeoutSeconds` (NFR-10 default 43,200). A pending approval keeps the project running until it is answered or times out (D-020). Tests use short values.
- **Project lifecycle (3.4, 3.12, FR-45, D-015, D-016):** a `ProjectRunner` interface (`start(project) -> child`, `exec(project, argv) -> child`, `stop`). Two runners:
  - `podman`: container `acpcode-<projectId>` (the lock), image from config, project folder and `HOME` volume mounted, `BOB_API_KEY` passed by name only.
  - `host`: for tests and local development only. It spawns the agent with `cwd` = the project and a per-project `HOME` under `stateDir`. Config refuses it unless `runner.allowHost` is true.
  The supervisor starts the agent on the first request, starts a replacement only after `exit`, stops after `idleSeconds` with no turn, approval or subscriber, and marks sessions `error` when the agent dies. T-46 uses a fake runner.
- **Registry (3.3, FR-17):** `_acpcode/projects/create {name, path, defaultMode?}`. The path must be a directory whose `realpath` is inside a root (T-25). The gateway creates the project's `HOME` folder and writes `TRUST_FOLDER` for the project's path as the agent sees it (D-013).
- **Git (3B, FR-27 to FR-30, D-008):** every git command runs through `runner.exec` with the ARCHITECTURE 2.4 flags, a 5 s timeout and a 2 MiB cap. Paths come only from the last status, after `--`. Turn snapshots do not use `git add`: they use `git ls-files -z --cached --others --exclude-standard`, then `git hash-object --no-filters -w --stdin-paths`, then `git update-index --index-info` into a temporary `GIT_INDEX_FILE`, then `git write-tree`. With `--no-filters`, clean filters never run: T-27's marker then appears nowhere, inside or outside the container. That is stronger than the test asks, and the commands still run in the container (D-008). The deny-list for FR-30 is `.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.p8`, `id_rsa*`, `*secret*`, `.npmrc`, `.netrc`; a project can add to it, never remove from it. The file watcher (3.16) uses `fs.watch` with the 500 ms debounce and at most 2 per second.
- **New tests:** all in `gateway/test/` with the fake agent extended per 3.1 (slow turns, permission requests, refuse-while-running and rebuild-when-idle loads, persistence across restarts, and the F-21 shared-store mode). T-19 and T-30 also get bench scripts. T-27 needs Podman: it is skipped, never silently passed, where Podman is missing.
- **Revised 2026-11-06 by D-021 (gateway now in Go):** read `node:sqlite` below as "the Go SQLite driver chosen in 3.2"; the Node 22.13 minimum is not needed. Phase 3 gateway code is written in Go under `gateway/internal/`, and its tests are wire-level tests in `gateway/test/`.
- **Decision entries to add when approved:** sockets do not own agents (supersedes D-006); id remapping and gateway-answered `initialize`; load translation for the current app; the approvals answer method; `node:sqlite` confirmed (D-007); `ProjectRunner` and the dev-only host runner; turn snapshots with `--no-filters`; new config keys (`stateDir`, `runner`, `limits.maxConnectionsPerIdentity`, `limits.idleSeconds`, `limits.approvalTimeoutSeconds`).

## Phase 4 — IBM Bob live (needs licence and `BOB_API_KEY`)

Early probe (2026-11-06): 4.4 to 4.6 were run on Bob 2.0.7 and then 2.0.9 (now installed globally) with the key from `.env`, using `gateway/scripts/probe-bob.mjs`. 4.1 should pin `@ibm/bob@2.0.9` in the container. Findings that affect 3.4 and 4.3 (workspace = process cwd; on 2.0.9 a folder with no trust entry is trusted) are in RESULTS.md.

Goal: Bob runs safely behind the gateway. Closes T-32 to T-35.

- [ ] 4.1 Container image for a project: pinned `@ibm/bob` version, unprivileged user, read-only root where possible. Draft: `deploy/bob-project.Containerfile` (verify). Check: T-47 on the Linux host. Audit 2026-12-24: BLOCKED: T-47 needs the Linux host. The image was built on the Mac only.
- [x] 4.2 Load `BOB_API_KEY` from a secrets file into the container environment only.
- [x] 4.3 At registration, write the project path as `TRUST_FOLDER` in the container's `$HOME/.bob/trustedFolders.json`, and start Bob with its process `cwd` set to the project (F-15, D-013). Never pass `--trust`. Do not rely on Bob's trust check to confine Bob. Check: T-33 passes in a registered project, and a `session/new` whose `cwd` is outside roots never reaches Bob (T-8). Q-6 is answered (RESULTS 2026-11-06).
- [x] 4.4 Probe `initialize` through the gateway. Check: T-32.
- [x] 4.5 Session lifecycle on Bob. Check: T-33.
- [x] 4.6 Answer Q-1 live. Check: T-34.
- [x] 4.7 App: handle `plan_update`, `plan_removed`, `session_info_update`, `usage_update` (FR-33).
- [x] 4.8 App: mode picker (FR-34).
- [x] 4.9 App: auth error (FR-35). Check: T-35.
- [x] 4.10 App: `session/delete` (FR-36).

Plan notes:

## Phase 5 — Images and HTML

Goal: the app shows agent images and HTML without new risk. Closes T-36 to T-39.

- [x] 5.1 Parse `image`, `resource` and `resource_link` content blocks in `SessionUpdateParsing` and the Codex path. (ACP only; Codex has no inbound image item, D-060.)
- [x] 5.2 Image view with ImageIO downsampling and MIME allow-list. Check: T-36.
- [x] 5.3 Gateway signed file URLs on a separate preview host. Check: T-37. (D-061 to D-064; 14 wire tests in `gateway/test/files.test.mjs`; Caddy routing of the files host is "verify" and not checked on the host.)
- [x] 5.4 HTML preview view. Check: T-38. (Passes; see RESULTS 2026-11-07. The test cannot tell the rule list from the content policy, each alone holds.)
- [x] 5.5 Answer Q-2 on Bob. Check: T-39.

Plan notes:

## Phase 6 — MCP and skills management

Goal: toggle MCP servers and tools, and manage skills, from the phone. Closes T-40 to T-45.

- [x] 6.1 App: client-owned HTTP MCP server list (FR-40). Answer Q-3. Check: T-42.
- [x] 6.2 Gateway: MCP config API (FR-41). Check: T-40.
- [ ] 6.3 Gateway: aggregating MCP proxy with per-tool toggles (FR-42). Check: T-41. Audit 2026-12-24: not built; deferred by owner decision 3 (2026-11-07). The workspace proxy (D-139) is a different thing.
- [x] 6.4 Gateway: skills API (FR-43). Check: T-44. Answer Q-4: T-43.
- [ ] 6.5 App: skills editor with Face ID confirmation. Audit 2026-12-24: editor, model and Face ID gate are built and unit-tested. Missing: no screen links to `SkillsListView`, so it cannot be opened in the app (D-114); Face ID not run on a device.
- [ ] 6.6 App: ACP elicitation forms (FR-44). Check: T-45. Audit 2026-12-24: form, gateway relay and tests are built. Missing: live T-45 (needs a Bob account that shows the licence form).

Plan notes:

- Drafted 2026-11-07 in plan mode; no code changed. Read: SPEC FR-40 to FR-44, T-40 to T-45, Q-3, Q-4, F-16 to F-19, F-23, F-24, 6.2; ARCHITECTURE 1, 2.3, 2.5; DECISIONS D-009, D-013, D-015, D-024 to D-029, D-032, D-034, D-061 to D-064; RESULTS 2026-11-07 "Open questions on Bob 2.0.9". Code read: `gateway/internal/server/server.go` (routing and forward), `supervisor.go` (own load sends `mcpServers: []`, line 605), `projects.go`, `files.go`, `gateway/internal/config/config.go`; app `ServerViewModel.swift` (lines 986, 1353, 1451 send `mcpServers: []`), `ACPCode/Security/KeychainStore.swift`, `ACPCode/Fork/Gateway/`, `ACPClient/Sources/ACPClient/Gateway/GatewayClient.swift`.
- Q-3 and Q-4 are answered (RESULTS 2026-11-07; F-23, F-24). Task 6.1 "Answer Q-3" is done, and its remaining work is the app's list (FR-40). T-42 and T-43 have recorded results. Two gaps stay open: resume of a session with earlier turns was not tested (Q-3), and the Q-4 probe ran on the host runner only (probe P4).
- Finding F1: the gateway forwards phone `session/new`, `session/load` and `session/resume` params unchanged except `cwd` and `sessionId`. A phone-sent stdio entry in `mcpServers` would make Bob start a `command` inside the project container. The gateway must filter it (6A.1).
- Finding F2: the gateway's own load (D-032) sends `mcpServers: []`. F-23 says `[]` drops HTTP servers, so an idle stop or idle close silently removes the phone's servers. The gateway must keep each live session's list in memory and send that list in its own load.
- Finding F3: D-029 answers `session/resume` for a live session from the gateway's cache and never forwards it. A changed list therefore cannot reach Bob on a live session. It applies on the next `session/new` or after an idle reload (owner decision 3 covers the alternative).
- Finding F4: `alwaysAllow` in `mcp.json` skips the permission request for those tools. FR-41 as written would let the phone write a standing approval, which D-009 rules out. A repo's own `<project>/.bob/mcp.json` can already carry `alwaysAllow` (probe P3).
- Finding F5: the project folder and the home (`<stateDir>/homes/<id>`) are bind mounts at host paths on the host, Podman and Apple runners (D-025, D-079). The gateway can read and write config and skills there without `exec`: no repo code runs and no container starts. Whether a host write shows inside a running container is probe P4.
- Finding F6: Bob's MCP keys are per server (`disabled`, `alwaysAllow`, F-16). Per-tool toggles need the proxy (6.3).
- Owner decisions needed before 6A:
  1. One source of truth. FR-40 (phone-owned HTTP list, sent per session) and FR-41 (gateway-owned `mcp.json`) both exist. Recommended: the phone owns HTTP servers; FR-41 only sets `disabled` on servers already in `mcp.json`, and never writes an HTTP server to a host file. Writing `<project>/.bob/mcp.json` changes a git-tracked file, so it shows in `git/status`.
  2. Should MCP headers ever leave the device? Recommended: yes, over the existing TLS connection, only inside `session/new` or `session/resume`. The gateway keeps them in memory for the life of the session (F2) and never writes or logs them. A gateway restart forgets them, so the app resends on reopen. This holds only if probe P2 shows Bob does not persist them. If Bob does, the owner chooses between storing secrets in the container home and dropping authenticated HTTP servers.
  3. Is a per-tool toggle needed? Recommended: no. Build 6.2 (per-server `disabled`); mark 6.3 "deferred, not built" and T-41 "deferred" in RESULTS, not passed. The proxy would be a new listener the agent container can reach, on the tool-call path.
  4. Refuse `alwaysAllow` from the phone (recommended), so FR-41 offers only `disabled`.
  5. Refuse non-HTTP entries in phone `mcpServers` (recommended).
  6. Skill scope: project only (recommended first), or also `~/.bob/skills` in the home.
  7. Face ID: a UI gate only (recommended; see 6B.3), or a signature from a Secure Enclave key that the gateway checks (larger, needs a new D-n and a key registration method).
  8. Skill size cap below 70 KiB for T-44. Recommended 64 KiB, checked against Bob's own loader limit (probe P6).
  9. Elicitation: may the phone accept Bob's license (T-45), and may `--accept-license` leave `gateway/config.example.json` and `config.mac.example.json`? Both list it today.
- Probes before any code (host runner, disposable HOME, key values never printed, results in RESULTS as for Q-3 and Q-4):
  - P1 (T-40): `disabled: true` in `~/.bob/settings/mcp.json`: does a new session lack that server's tools? Does a session with earlier turns, resumed with a changed list, follow it? (the Q-3 gap)
  - P2: after an HTTP server with a marker header is used, grep the home (`bob.db`, logs) for the marker. Decision 2 depends on it.
  - P3: does a repo `<project>/.bob/mcp.json` with `alwaysAllow` skip the permission request, and does Bob merge it with a session `mcpServers` list?
  - P4: on Podman and on Apple, write a skill and flip `disabled` from the host; does Bob in a running container see it, and how fast?
  - P5 (6C): run `bob acp` without `--accept-license` with `clientCapabilities.elicitation.form`. Record the method name, params, answer shape and timeout. The ACP elicitation schema is not in `ACPClient/Docs` (verify against the ACP spec). Check whether tool inputs also use elicitation.
  - P6: Bob's skill size and frontmatter rules (F-17 gives the name rule only; verify).
- 6A gateway MCP config and skills (no app). Test first in each task: write the wire or unit test, see it fail, then change the code.
  - 6A.1 Guard and F2 fix. Wire (`gateway/test/mcp-guard.test.mjs`): a phone `session/new` with a stdio entry gets `-32602`; HTTP entries pass; the fake agent records the list it received (new test hook in `fake-agent.mjs`); after an idle stop the own load carries the kept list (fake runner). Go unit test for the filter. Code: `server.go` (route), `supervisor.go` (kept list), `idle.go`. Mutations: drop the filter, and send `[]` on own load. Each must fail.
  - 6A.2 List and disable (FR-41, T-40 wire part). New `gateway/internal/server/mcp.go` and `gateway/internal/mcpconf/`. Read both files through the host paths with the D-063 rules: realpath inside the project or home, no symlink in any component, 256 KiB cap, JSON only, never executed. `_acpcode/mcp/set {projectId, name, disabled}` writes atomically (temp file in the same folder, `O_EXCL`, fsync, rename), mode 0600, and refuses a symlinked file. `alwaysAllow` is refused (decision 4). Rewriting drops comments (verify Bob accepts the output). Tests: `gateway/test/mcp.test.mjs`, Go unit tests for parse, write and symlink refusal. Mutations: accept `alwaysAllow`; follow a symlink.
  - 6A.3 Skills (FR-43, T-44). `_acpcode/skills/list|put|delete {projectId, scope, name, content?}`. Name `^[a-z][a-z0-9-]{0,63}$` (F-17). Content is UTF-8 up to the cap in decision 8. Path `<project>/.bob/skills/<name>/SKILL.md` with the D-063 path rules, `O_NOFOLLOW` on each component, temp file and rename. Delete removes that one folder. Audit `skill_put` and `skill_deleted` with name, project and byte count only. Tests: `gateway/test/skills.test.mjs` with T-44's cases (`Bad Name`, `../x`, 65 characters, 70 KiB), Go unit tests for the name rules and the atomic write. Mutations: skip the name check; write through a symlink.
  - 6A.4 Live check. Run P1 and P4 on live Bob and record T-40 (new-session part) and the container path in RESULTS. T-42 and T-43 are already recorded; add a line that links them to this plan.
  - Stop 6A: report, the owner confirms decisions 1 to 5 and the probe results. Checks: `scripts/check.sh`, `npm test --prefix gateway`, `(cd gateway && go test ./...)`.
- 6B app MCP and skills screens (needs 6A.1 and decisions 1 to 2).
  - 6B.1 Headers in the Keychain. `ACPCode/Security/MCPHeaderStore.swift` over `KeychainStore` (per server and entry, `kSecAttrAccessibleWhenUnlockedThisDeviceOnly`). Deleting a server deletes its headers (hook in `SessionStorage.deleteServer`). Tests in `ACPCodeTests/MCPHeaderStoreTests.swift`: round trip, delete, and no header value in the Core Data file (the T-14 method).
  - 6B.2 MCP list (FR-40). `ACPCode/Fork/MCP/MCPServersModel.swift` and `MCPServersView.swift`. Names, URLs and enabled flags are stored in a file with no secret; headers stay in 6B.1. The list is sent with `session/new` and `session/resume` at the three call sites (ServerViewModel 986, 1353, 1451), only when `mcpCapabilities.http` is set and the server is a gateway server. URLs follow the transport policy (`https`; `http` only under D-019). Tests in `ACPCodeTests/ForkMCPTests.swift`: the payload holds only HTTP entries; headers appear in the payload and nowhere on disk.
  - 6B.3 Skills screen with Face ID. `ACPCode/Fork/Skills/SkillsModel.swift`, `SkillsEditorView.swift`, `SkillBiometricGate.swift`. The gate calls `LAContext.evaluatePolicy` (`.deviceOwnerAuthenticationWithBiometrics`, or `.deviceOwnerAuthentication` if decision 7 keeps the passcode fallback). It stores nothing and needs no Keychain item. `NSFaceIDUsageDescription` is absent from `ACPCode/Info.plist` and must be added (verify). The save request is sent only after the gate returns true. The gate is a UI control, not a server check: the gateway cannot see Face ID, and the audit line shows which device saved.
  - Tests: the model takes a `SkillSaveGate` protocol, so unit tests show no save without a true. A simulator UI test shows no request when the gate fails.
  - The simulator cannot test a real Face ID match, lockout, the passcode path on a locked device, enrolment changes, or Secure Enclave behaviour. It can set enrolment and matching from the Features menu (verify whether a headless trigger exists). A device run is needed for sign-off, and is marked BLOCKED until one is available.
  - Stop 6B: simulator checks and the report.
- 6C elicitation (FR-44, T-45). Needs P5 and decision 9.
  - 6C.1 Probe P5 first. Its shape goes into RESULTS and a new D-n entry before any code.
  - 6C.2 Gateway: advertise `elicitation.form` toward Bob (this replaces the `clientCapabilities: {}` rule in D-026 for this capability). Relay the agent's elicitation request to subscribers as an event, the same way as `session/request_permission` (D-031). The phone's answer goes back to the agent under the agent's id. The gateway never answers itself. A timeout sends decline or cancel, never accept. Wire test with the fake agent: relay, forwarded answer, timeout. Mutation: auto-accept, which must fail.
  - 6C.3 App: `ACPCode/Fork/Elicitation/ElicitationFormView.swift` and a model. Only string, number, boolean and enum fields render; any other field is answered cancel. Unit tests for the parser; a UI test for the license form.
  - 6C.4 T-45 live: a test config without `--accept-license` (decision 9) and a disposable HOME. Record the result. The license is accepted only by the owner's tap.
  - Stop 6C.
- 6D is not planned. Build the 6.3 proxy only if decision 3 is overturned: it gets its own plan, a listener design and a D-n entry before code.
- New decisions to add when approved: D-084 MCP source and header handling (decisions 1, 2); D-085 config and skill files through the host mounts, no exec (F5); D-086 `alwaysAllow` refused and phone MCP entries limited to HTTP (decisions 4, 5); a note superseding part of D-032 (F2) and D-029 (F3); D-087 elicitation relay (6C).

Owner decisions, 2026-11-07:
- 1 (one source of truth): accepted as recommended.
- 2 (headers may leave the device): accepted as recommended, held in gateway memory only; depends on probe P2.
- 3 (no per-tool toggle): accepted; 6.3 deferred, T-41 deferred in RESULTS.
- 4 (alwaysAllow): OPEN. The owner asked to allow it because the environment is sandboxed. This conflicts with D-009 (the gateway never approves a tool call), so it is not built until the owner confirms the conflict in writing and a D-n entry records it. 6A.2 refuses alwaysAllow until then.
- 5 (non-HTTP entries from the phone): CHANGED by the owner, 2026-11-07. Stdio entries are allowed, with a warning in the app that the server must be configured. The command runs inside the project container as the project user (never on the host). The gateway never logs the entry's args or env values, and passes the env only to that container. Needs a new D-n entry (D-086 revised) before 6A.1 code.
- 6 (skill scope project only): accepted.
- 7 (Face ID as a UI gate): accepted.
- 8 (skill cap 64 KiB): accepted.
- 9 (elicitation licence, --accept-license left in example configs): accepted.
- Status 2026-11-07: 6A gateway done and recorded (RESULTS); 6B app side built and tested, wired; Face ID on a device BLOCKED; 6C.2 gateway relay in progress; 6C.3 app and 6C.4 live T-45 blocked on a non-internal Bob account (owner decision pending).

## Phase 7 — iPad and UX (accepted 2026-11-07, not started)

Source: `docs/design/ipad-ux-plan.md`, section 6. Each sub-phase is a stop: plan, owner approval, then build. It follows the Phase 8 integration, because it rewrites the screens that Phase 8 changes.
- [ ] 7.0 Baseline and harness (no UI change) Audit 2026-12-24: launch-screen baseline only. Missing: session view and New Session sheet captures.
- [ ] 7.1 Tokens, status pill, accessibility quick wins (phone and pad) Audit 2026-12-24: tokens, status pill and row labels are in (C7 below) and DesignTokensTests.swift passes. Missing: what D-103 deferred (send-button ink, SessionCardStyle, connection pill, New Session states, GatewayStatusBadge, which still says "Error").
- [ ] 7.2 Navigation model and shared state (no visible change on phone)
- [ ] 7.3 iPad shell: sidebar, content column, detail
- [ ] 7.4 Gateway status, "Needs you", connection and loading states (phone and pad)
- [ ] 7.5 Detail column: readable width, inspector, popovers, sheets
- [ ] 7.6 Transcript accessibility and Dynamic Type (UIKit rows)
- [ ] 7.7 Keyboard, pointer, menu bar, drag and drop
- [ ] 7.8 Stage Manager, resizing, scenes
- [ ] 7.9 Final QA, documentation, results

## Phase 8 — usage, running work, remote connector (2026-11-07)

Branches merged into `feat/integration-2026-11-07` (the merge commit is given after "merge"). Each box stays open until the full checks pass on the integration branch (I2: wire suite on a quiet machine, `xcodebuild test`, `scripts/check.sh`).
- [x] A1 Usage per session on the sessions index, and project agent state (D-092). Branch `feat/a1-gateway-usage` at 162bc514; merge 780c625. FR-24 (`lifecycle.test.mjs`) passed in the final quiet-machine check (2026-11-07 I2).
- [x] F1 Add-project review: seven fixes to folder creation (D-091, D-099). Branch `feat/f1-add-project-review` at 8c8a13ed; merge 5090b76.
- [x] G1 Public exposure: connector Caddy site, launchd templates, config example (D-098). Branch `feat/g1-deploy` at 5973a573; merge 7b8f423. Integration fixes: seven paths, `:8443` to `8788`, the Caddy import. Live Caddy not run.
- [x] D1 Connector gateway core: listener, OAuth, pairing, grants, limits (D-095). Branch `feat/d1-connector-core` at a6f3b8d4; merge 57fa65a. Its own check passed (277 of 277 wire tests).
- [x] B1 App usage UI: header chip, usage sheet, home row bar (D-093). Branch `feat/b1-app-usage` at 0b55cc74; merge 4344274.
- [x] B2 App running-now strip, derived from the event log (D-094). Branch `feat/b2-app-running` at 9b9b9c2f; merge 78e147f. Its app tests ran and passed in the final xcodebuild run.
- [x] E1 Connector phone app: approve, deny and revoke (D-097). Branch `feat/e1-connector-app` at 210fdb40; merge fb357f6. Its app tests ran and passed in the final xcodebuild run.
- [x] D2 Connector tools and lean context summary (D-096). Branch `feat/d2-connector-tools` at c2781f5; merge 15fc77e. Final checks: check.sh exit 0 (node wire 295 of 295), the four connector wire files 30 of 30 by name, xcodebuild test succeeded (330 XCTest tests, 0 failures).
- [x] P1 Public connector on TCP 8443, non-root Caddy, DNS-01 certificate (D-100). Branch `feat/p1-public-8443` at bee6735; merge 8a83cbd into `feat/integration-wave4` (2026-11-08). Its static checks passed (caddy validate with the DNS line removed, adapt, plutil). Not run: DNS-01 issuance, the public path, and probe 7.0 (whether Claude accepts port 8443).
- [x] D3 Connector metadata at the path-suffixed URL, publicOrigin with a port, StartPrompt release race (D-101). Branch `feat/d3-connector-metadata` at 04b9f7d; merge 0b34e83 into `feat/integration-wave4`. Its own checks passed (go test, go test -race on the connector, node 6/6, 17/17, 4/4, 2/2). connector-tools.test.mjs (7/7 on rerun) flaked under heavy load earlier; rerun it on a quiet machine in the final check.
- [ ] B3 App project agent state on the gateway home (D-102). Branch `feat/b3-app-project-state` at f64a163; merge e2fe3c7 into `feat/integration-wave4`. Not ticked: its 14 app tests were compiled, not run, and the router mutation was not run. Run them in the final check. Audit 2026-12-24: the 14 app tests (ProjectStateTests.swift) now pass in the full run on HEAD, so "compiled, not run" is out of date. Missing: the router mutation check.
- [x] C7 iPad and UX phases 7.0 and 7.1: design tokens, status pill, row labels (D-103). Branch `feat/c7-ipad-quickwins` at 3bb192c; merge f6aa309 into `feat/integration-wave4`. Not ticked: its app tests were not run (build-for-testing only). GatewayStatusBadge still uses the old colours and says "Error" (a later task, now that B3 is in). Audit 2026-12-24: ticked. Its app tests (DesignTokensTests.swift) now pass in the full run on HEAD, so "not run" is out of date. GatewayStatusBadge stays a later task (D-103); 7.0 and 7.1 remain open.
- [x] G2 Project state snapshot on listing: a socket that lists projects is sent each listed project's current agent state before the response (D-104). Branch `feat/g2-state-snapshot` at 83c1420; merge f852881 into `feat/integration-wave4`. Its own checks passed (go vet, go test, project-state-snapshot.test.mjs 4/4, the related wire files each alone, the mutation check). scripts/check.sh runs in the integration check (I4), not in G2.

## Phase 9 — Claude runner, per-session runner, separate worktree (2026-11-27)

Contract: `docs/design/per-session-runner.md`. Decisions: D-125 (runner per session, optional worktree), D-126 (Claude Code runner, per-runner secrets and domains). Requirements: FR-47 to FR-51. Five streams build at the same time, each in its own files. Each box stays open until its checks pass; the integration box needs `go vet ./...`, `go test ./...`, the wire suite and `xcodebuild test`.
- [x] A1 Spike: `claude-agent-acp` 0.113.0 answered `initialize`, `session/new` and a prompt through the model gateway (2026-11-27, RESULTS). Evidence: it runs the `claude` CLI with `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_MODEL=claude-haiku-5-5` and `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`. `claude-haiku-5-53` is refused with 403.
- [x] A2 Spike: model names through the gateway (2026-11-27, RESULTS). `claude-haiku-5-5`, Sonnet (served as `claude-sonnet-5-5`) and `claude-advantage-assist` answered. `claude-sonnet-4-5` and `claude-haiku-4-5` were refused with 403.
- [x] S1 Config and runner side (D-126): `runners.<id>.secretsFile`, `allowedDomains`, `allowRead`; per-runner lock names; srt settings from the runner's own lists. Files: `gateway/internal/config/*`, `runner*.go`, the config examples.
- [x] S2 Gateway routing (D-125): agent key (project, runner), `agentFor` and `agentsOf`, `_meta["acpcode/runner"]`, `sessions/create` `runner`, `sessions.runner` recorded and used for routing, `sessions/index` `runner`. Files: `server.go`, `supervisor.go`, `sessions_create.go`, `projects.go`, `agents.go` and the files that stop or list agents.
- [x] S3 Worktree (D-125): `_acpcode/projects/createWorktree`, `parentId` and `branch` on the project list, the srt write allowances for a worktree (`worktreeAccess`). Files: `worktree.go` and its test, `scope.go`.
- [x] S4 App: runner picker per session, "Separate worktree" option, runner and branch shown on sessions and projects. Worktree projects show as ordinary project sections with the branch as secondary text; nesting under the parent is not done. Files: `ACPClient/**`, `ACPCode/**`, `ACPCodeTests/**`.
- [x] S5 Documentation: DECISIONS D-125 and D-126, SPEC FR-47 to FR-51 and the wire tables, ARCHITECTURE 2.7 to 2.9, this phase, MAC-SETUP section 15, RESULTS 2026-11-27 spike.
- [-] I1 Integration (2026-11-27): `go vet`, `gofmt` and `go test ./... -race` pass in `gateway/`; `swift test` in `ACPClient` passes; `ACPCodeTests` passes on the iPhone 17 simulator (642 XCTest, 215 Swift Testing, 0 failures); the wire suite ran 371 tests. The wire run found a real regression (every agent's container and lock name got the runner suffix), fixed with `store.Project.Secondary`, and the sessions index test now expects `runner`. Five wire tests still fail, and all five fail on a clean `HEAD` too: `agent.test.mjs` round trip, `runners.test.mjs` initialize, `runner-apple.test.mjs` error text, `supervisor.test.mjs` initialize, and `git.test.mjs` T-29 (the IBM Block Secrets commit hook refuses the `store.p12` fixture). Open: `scripts/check.sh` end to end, and the mutation checks for the routing (a session sent to the wrong runner) and the worktree (a write to `hooks` or `config`). Audit 2026-12-24: `scripts/check.sh` now exits 0 end to end on HEAD (includes the wire suite), so the five wire failures above are out of date; ACPCodeTests also pass. Missing: the routing and worktree mutation checks.
- [-] L1 Live test with the real token (2026-11-27): done through the Go gateway with the real `srt` sandbox, a fake Bob runner and the real `claude-agent-acp`, model `claude-haiku-5-5`. A Claude session in a project whose default is Bob answered a prompt; the index showed both runners; an unknown runner got `-32602`; `createWorktree` then a Claude session wrote `hello.txt` in the worktree and left the parent clean. Open: a tool call that asks for approval, the app on a device, real Bob next to Claude in one project, and the branch merged by hand. Second run, on the live gateway after it moved to `srt` (RESULTS 2026-11-27): real Bob, real Claude Code and omp each answered a prompt; the tool call with approval, the app on a device and the worktree are still open. Audit 2026-12-24: no change; the open items above still have no recorded result.

Open points: removing a worktree project depends on a project remove call, which may not exist (D-125). The phone's initialize result is still the default runner's (D-116).

## Phase 10: probes, then one read-only morning run (productivity area)

Phases 10 to 15 come from `docs/design/productivity-area-plan.md`, which holds the design, the probe results and the screen descriptions. Decisions D-138 to D-149, FR-52 to FR-66, NFR-16 to NFR-21, T-49 to T-83.


Goal: at 07:00 the gateway runs one omp session under `srt` that reads through the proxy and writes a summary. It shows in the existing app as a session, with the existing "Turn finished" push. No app change. No tool can change anything.

Probes use a disposable HOME, a fake MCP server, and test data. Stop after 10.7 and report.

- [ ] **10.0** (S) Owner approves D-138 to D-149. [!] Files: `docs/DECISIONS.md`, `docs/SPEC.md` (section 8 rows, with the tasks below added to `docs/PLAN.md` in the same change so `scripts/check-docs.mjs` passes). Test first: none. Check: `node scripts/check-docs.mjs`. Done: entries merged. Depends: 10.1 to 10.7, because D-139, D-141 and D-146 use their results. Audit 2026-12-24: D-138 to D-149 are recorded on a batch go-ahead. Missing: the owner's approval of each entry.
- [ ] **10.1** (S) Install a pinned omp 19.x (19.8.11 was read) for the srt runner; record the live 18.x binary version first. Files: `deploy/omp-project.Containerfile`, `docs/MAC-SETUP.md`. Test first: `omp --version` in the sandbox prints the pin. Check: a `pong` turn through the gateway. Install beside the live binary; do not change the live gateway. Done: RESULTS entry. Depends: none. Audit 2026-12-24: omp 19.8.11 ran under srt on the test gateway. Missing: the live 18.x version record, the install beside the live binary and the `pong` turn there.
- [ ] **10.2** (M) Approval matrix (closes D-108 item 5). For v18.2.3 and the pin: modes `yolo`, `always-ask`; tools MCP, bash, write, edit, delete; record which send `session/request_permission`, elicitation or nothing, with and without the overlay; the v19 wait timeout. Files: `gateway/scripts/probe-omp-approvals.mjs` (new). Test first: the script's expected table with all cells "unknown". Check: `node gateway/scripts/probe-omp-approvals.mjs`. Done: table in RESULTS. Depends: 10.1. Needs a running local model [!]. Audit 2026-12-24: matrix recorded for 18.2.3 and 19.8.11 (scripted model). Missing: edit and delete cells and the prompt wait timeout. The local-model blocker no longer applies to the matrix.
- [x] **10.3** (M) Sandbox to proxy reach. Compare (a) HTTP on `localhost` with `allowLocalBinding` and (b) a stdio shim over a Unix socket (srt Unix-socket setting: verify it exists in 0.0.83; socket path under 104 bytes). Record: does omp send loopback requests through srt's proxy (Bob does, RESULTS), can the model still be reached without `allowLocalBinding`, and what else on loopback the sandbox reaches. Files: `gateway/scripts/probe-proxy-reach.mjs` (new). Test first: a fake MCP server that logs hits. Check: run the script. Done: choice recorded. This plan assumes (a). Depends: 10.1. Audit 2026-12-24: ticked on the recorded probe run (RESULTS 2026-12-23, choice (a), omp 19.8.11). Gap: whether omp uses srt's proxy for loopback was measured with curl only; 10.1 is still open.
- [ ] **10.4** (S) MCP call timeout: a fake tool that answers after 1, 5, 30, 120 minutes. Record omp's behaviour, whether progress notifications reset it, and any omp setting. Files: `gateway/scripts/probe-omp-mcp-timeout.mjs` (new). Done: the held-call limit `H` is written into D-141. Depends: 10.3. Test first: the fake tool logs call start, cancel and end; expected cells "unknown". Check: `node gateway/scripts/probe-omp-mcp-timeout.mjs`. Audit 2026-12-24: result recorded (default 600 s, longest proved 3900 s). Missing: the 120-minute case, whether progress notifications reset the wait, and the value of H in D-141.
- [ ] **10.5** (S) Does `--config` outrank a project `.omp/config.yml` and the home file that set `yolo` and `allow`? Also project extensions, hooks, custom tools and `.mcp.json`: are any loaded in ACP, and which env flags disable them (D-108 item 3)? Files: probe script of 10.2. Done: RESULTS; flags listed. Depends: 10.2. Test first: a project file that sets `yolo`; pass = a prompt still happens with the overlay. Check: `node gateway/scripts/probe-omp-approvals.mjs`. Audit 2026-12-24: the overlay beats a project config; a project `.mcp.json` load was found and fixed. Missing: project extensions, hooks, custom tools and the env flags that disable them.
- [x] **10.6** (S) Can the sandboxed agent alter the overlay, `mcp-secrets.json` or `gateway.db`? Files: `gateway/internal/server/runner_srt_test.go` (live case under `ACPCODE_TEST_SRT`). Test first: `TestSRTOverlayReadOnly`. Check: `(cd gateway && ACPCODE_TEST_SRT=<srt path> go test ./internal/server -run TestSRTOverlayReadOnly)`. Done: read passes, write and secret read fail. Depends: 10.3. Audit 2026-12-24: not built; no TestSRTOverlayReadOnly. Done 2026-12-24 (RESULTS, plan audit and wave 1).
- [x] **10.7** (S) With built-ins off: do MCP tools still work, what exact tool names appear, are subagents and `task` absent, does `session/set_model` work, does a `deny` tool stay listed? Files: probe script of 10.2. Done: exact runner command lines for `assistant` and `assistant-shell` in RESULTS. Depends: 10.2. Test first: the expected tool list (proxy tools only). Check: `node gateway/scripts/probe-omp-approvals.mjs`. Audit 2026-12-24: RESULTS shows the listed proxy tool names, built-ins not found and a deny tool staying listed. Missing: subagents and `task`, `session/set_model`, and the two runner command lines. Done 2026-12-24 (RESULTS, plan audit and wave 1).
- [!] **10.8** (S) Owner names the mail, calendar and task MCP servers and signs in on the Mac. Record each `tools/list` and one read result shape (test account, no real content in the repo). Needed for 10.17 and 13.1. Depends: none. Done: shapes recorded in RESULTS with sample values only. Files: `docs/RESULTS.md`. Test first: none (discovery). Check: the servers appear in `acpcode-gateway --config <file> mcp-server list`. Audit 2026-12-24: BLOCKED on the owner: server names and sign-in.
- [ ] **10.9** (M) Config block `productivity` (4.5) and two-runner example. Files: `gateway/internal/config/productivity.go` (new), `config.go`, `gateway/config.mac.example.json`, `deploy/omp-config/`. Test first: `TestProductivityConfig*` (each refusal in 4.5). Check: `GO config TestProductivity`. Done: `--dry-run` prints the block; absent block changes nothing. Depends: 10.0, 10.3, 10.7. Audit 2026-12-24: config code and tests are built and `deploy/omp-config/` now exists. Missing: the two-runner `productivity` example in gateway/config.mac.example.json and a recorded `--dry-run` of the block. 2026-12-25: the two-runner example is in config.mac-srt.example.json (productivity needs `srt`), dry run exit 0. Open: the live dependencies.
- [x] **10.10** (M) Schema v13 and workspace project (`kind`), created at start inside its root; `projects/list` returns `kind`. Files: `store/store.go`, `store/productivity.go` (new), `server/projects.go`, `server/workspace.go` (new). Test first: `TestMigrateV13`, `TestWorkspaceCreatedOnce`. Check: `GO store TestMigrateV13`, `WIRE productivity-workspace`. Done: an old database migrates; restart makes no second project. Depends: 10.9. Closes T-49. Audit 2026-12-24: ticked. TestMigrateV13, TestWorkspaceCreatedOnce and productivity-workspace.test.mjs pass (`scripts/check.sh` exit 0 and ACPCodeTests 1013 XCTest (1 skipped) and 381 Swift Testing, 0 failures, on HEAD). Store code is in store/productivity.go and server/workspace.go.
- [ ] **10.11** (M) MCP client over http and stdio (stdlib): `initialize`, `tools/list`, `tools/call`, timeouts, size caps. Stdio servers start under their own `srt` settings (no project access, own HOME, entry `allowedDomains`), with secrets in env only. An entry with `sandbox: "none"` starts without `srt`, and only when its command and script lie outside every project root and the workspace (D-147); add `TestUnsandboxedServerPath`. Files: `gateway/internal/mcpclient/` (new), `server/mcp_upstream.go` (new), `mcpservers/mcpservers.go` (`allowedDomains`, `signInHelp`). Test first: `TestClientListCall`, `TestStdioSandboxSettings`, a fake server fixture `gateway/test/fixtures/fake-mcp.mjs`. Check: `GO mcpclient Test`. Done: oversize and hung servers fail with a fixed error; no secret in argv or log. Depends: 10.10. Closes T-50. Audit 2026-12-24: client built (mcpclient, internal/upstream in place of server/mcp_upstream.go and fake-mcp.mjs). Missing: the named TestStdioSandboxSettings and TestUnsandboxedServerPath (upstream_test.go has related cases under other names).
- [ ] **10.12** (L) Proxy, read path only: loopback listener, per-session token, `tools/list` returns only reviewed Runs tools of class `read`, `tools/call` of anything else is refused, names `<server>_<tool>` kept so `mcp__gw_<...>` is at most 64 characters, call cap, audit (names only). Files: `server/proxy.go`, `server/proxy_tokens.go` (new), `server/server.go` (listen), `server/mcp_servers.go` (`mcpForRequest`: in the workspace the list is the proxy entry only; phone entries `-32602`), `server/supervisor.go` (kept list and reload use it). Test first: wire `proxy.test.mjs`: no token, wrong token, Off and Asks not listed, call of unlisted refused, phone `mcpServers` refused, upstream URL and secrets never reach the fake agent, token dies with the session. Check: `WIRE proxy`. Done: tests pass; with no `productivity` block no port opens. Depends: 10.11. Closes T-51, T-52, T-53. Also depends: 10.13. Audit 2026-12-24: proxy built; workspace-proxy.test.mjs and workspace-guard.test.mjs pass. Missing: the named proxy.test.mjs, or an agreed rename, with a case that no port opens without the block.
- [x] **10.13** (M) Catalogue and rule CLI: `mcp-server sync`, `tool-rule list|set`; new rows `off`; changed `schema_hash` acts as `off`. Files: `gateway/internal/toolrules/` (new, pure), `store/productivity.go`, `cmd/acpcode-gateway/main.go`. Test first: `TestNewToolIsOff`, `TestChangedToolIsOff`. Check: `GO toolrules Test`. Done: a renamed or altered tool is not listed. Depends: 10.10. Closes T-54. Parallel with 10.11. Audit 2026-12-24: ticked. TestNewToolIsOff and TestChangedToolIsOff pass (HEAD check.sh exit 0).
- [x] **10.14** (M) Refuse the risky paths in the workspace: `autoApproves` returns false; both `setAutoApprove` methods refuse; connector `Projects`, `Sessions`, `Facts`, `StartPrompt` hide it (an `AllProjects` grant includes every project today, `connector/grants.go` `Scope.Allows`); intent tokens refused; Bob and Claude runners refused in the workspace. Files: `server/autoapprove.go`, `connector_tools.go`, `sessions_create.go`, `agents.go`, `scope.go`. Test first: `workspace-guard.test.mjs`. Check: `WIRE workspace-guard`. Done: each path refused and audited. Depends: 10.10. Closes T-55. Audit 2026-12-24: ticked. workspace-guard.test.mjs 4 tests pass (HEAD check.sh exit 0). The audit lines were checked by reading the code only; no test asserts them. A connector refusal is logged as `connector_mcp`, not `workspace_refused`.
- [ ] **10.15** (S) Overlay and runner: write `omp-overlay.yml` at agent start (`approvalMode: always-ask`, proxy tools `allow`, built-ins denied), add it to the srt read list only. Files: `server/overlay.go` (new), `server/runner_srt.go`. Test first: `TestOverlayContent`, `TestOverlayNotWritable`. Check: `GO server TestOverlay`. Done: matches 10.5 to 10.7 results. Depends: 10.12, 10.13. Closes T-56. Audit 2026-12-24: overlay built (internal/overlay, not server/overlay.go). Missing: TestOverlayContent and TestOverlayNotWritable (the Check pattern `TestOverlay` matches nothing in server), a live run with the final overlay, and 10.7.
- [x] **10.16** (M) Scheduler and runs: pure `schedule` package (days, times, IANA zone, DST, catch-up), 30 s wall-clock poll, unique slot insert before start, no overlap, no retry after start, run time limit, run state from `turn_ended`. Routine defined by `acpcode-gateway routine put` (files plus schedule). Files: `gateway/internal/schedule/` (new), `server/scheduler.go`, `server/routine_runs.go` (new), `cmd/acpcode-gateway/main.go`. Test first: `TestNextSlotDST` (spring gap runs at the first existing instant; autumn repeat runs once), `TestCatchUpOne`, `TestSlotUnique`, `TestSimScheduler` under `testing/synctest`. Check: `GO schedule Test`, `GO server 'TestSimScheduler|TestRoutine'`, `go test -race ./internal/server -run TestSim`. Done: two gateways' worth of ticks give one row per slot. Depends: 10.12. Closes T-57, T-58, T-59. Audit 2026-12-24: scheduler and runs built; schedule and scheduler tests pass. Missing: `routine put` CLI and TestSimScheduler under synctest. Done 2026-12-25 (RESULTS).
- [ ] **10.17** (S) Live slice on the Mac: one morning routine, all write tools Off. Files: `docs/RESULTS.md`, `docs/MAC-SETUP.md`. Test first: the pass list (run at the slot; reads happen; no upstream write call in the server log; session visible on phone). Check: manual, recorded. Done: 3 weekday runs recorded. Depends: 10.8, 10.15, 10.16. Closes T-60. Audit 2026-12-24: not run.

Parallel in Phase 10: {10.2 to 10.7 probes} then {10.11}, {10.13}, {10.14}, `schedule` package of 10.16. 10.10 owns `store.go`; 10.12 and 10.15 both touch `server/` wiring, so run them in order.

## Phase 11: tools, rules, sandboxed session, areas

- [x] **11.1** (M) `mcp/rules/list|get|set`, `productivity/info`, health check per server, `changed` notification, rule change stops idle workspace agents. Files: `server/rules.go`, `server/productivity.go` (new), `server/projects.go` (dispatch). Test first: `rules.test.mjs` (`stale_revision`, `send_cannot_run`, counts, offline). Check: `WIRE rules`. Depends: 10.13. Closes T-61. Done: counts, revision and state are correct in the wire test. Audit 2026-12-24: rules and info methods built; rules.test.mjs passes. Missing: the `changed` notification and the server health check. Done 2026-12-24 (RESULTS, wave 2).
- [ ] **11.2** (M) Client types and calls. Files: `ACPClient/.../GatewayToolRules.swift`, `GatewayProductivity.swift`, `GatewayModels.swift` (`kind`). Test first: `GatewayToolRulesTests`. Check: `PKG GatewayToolRules`. Depends: section 5 approved. Parallel with 11.1. Done: every section 5 rules and info result decodes; unknown fields are ignored. Audit 2026-12-24: types built; decoding is tested in GatewayWorkspaceTests.swift. Missing: the named GatewayToolRulesTests and a check that every section 5 result decodes.
- [ ] **11.3** (M) Area model, switch, other-area bar, Code filtering (6.14). Files: `Fork/Productivity/AreaModel.swift`, `AreaSwitch.swift`, `OtherAreaBar.swift`, `ContentView.swift`, `Fork/Sidebar/*`. Test first: `AreaModelTests`. Check: `APP AreaModelTests`. Done: without the extension the drawer is unchanged. Depends: 11.2. Closes T-62. Audit 2026-12-24: built (AreaSwitch holds the other-area bar; AreaRulesTests passes). Missing: the named AreaModelTests.
- [ ] **11.4** (S) Productivity sidebar with Recent (6.15). Files: `ProductivitySidebar.swift`, `ContentView.swift`. Test first: `ProductivitySidebarTests`. Check: `APP ProductivitySidebarTests`. Depends: 11.3. Done: counts and Recent come from the gateway; a row opens and closes the drawer. Audit 2026-12-24: sidebar built. Missing: ProductivitySidebarTests; no test references it.
- [x] **11.5** (S) Accent token and pills. Files: `Fork/Design/ForkTokenTable.swift`, `ForkColor.swift`. Test first: contrast cases in `DesignTokensTests`. Check: `APP DesignTokensTests`. Parallel with 11.1 to 11.4. Depends: none. Done: 4.5:1 text and 3:1 glyph contrast in all four appearances. Audit 2026-12-24: ticked. The contrast cases are the suites in DesignTokensTests.swift (no class has that name, so `-only-testing:ACPCodeTests/DesignTokensTests` selects nothing); they pass in the full run and include the accent tone.
- [ ] **11.6** (M) Tools and Tool rules screens (6.6, 6.7). Files: `ToolsView.swift`, `ToolsModel.swift`, `ToolRulesView.swift`, `ToolRulesModel.swift`, `BiometricGate.swift`, `SettingsMCPSection.swift`. Test first: `ToolRulesModelTests`. Check: `APP ToolRulesModelTests`. Depends: 11.2, 11.5. Closes T-63. Done: rules load, save only after the gate, and reload after `stale_revision`. Audit 2026-12-24: screens built. Missing: the named ToolRulesModelTests, including reload after `stale_revision`.
- [ ] **11.7** (M) New sandboxed session (6.8). Files: `NewAssistantSessionView.swift`. Test first: `NewAssistantSessionTests`. Check: `APP NewAssistantSessionTests`. Depends: 11.6. Done: a session starts with the chosen servers and runner. Audit 2026-12-24: screen built. Missing: the named NewAssistantSessionTests.

Face ID on a device is BLOCKED until a device run (as PLAN 6B.3). [!]

## Phase 12: Asks, held calls and proposals

- [x] **12.1** (M) Schema v14 and proposal state machine (pure). Files: `gateway/internal/proposals/` (new), `store/proposals.go`, `store/store.go`. Test first: `TestTransitions` (every illegal one refused), `TestMigrateV14`. Check: `GO proposals Test`. Depends: 10.10. Done: every transition not in 4.2 is refused; a v13 database migrates. Audit 2026-12-24: ticked. TestTransitions (proposals) and TestMigrateV14 (store) pass (HEAD check.sh exit 0).
- [x] **12.2** (L) Held calls: `permission` gets a resolver function so an approval can come from the proxy; options `allow_once`, `reject_once`; timeout = min(`approvalTimeoutSeconds`, `H`); cancel, stop and exit refuse; approval push body uses the tool title only. Files: `server/approvals.go`, `server/proxy_hold.go` (new), `server/stop.go`. Test first: `held.test.mjs` (approve runs once; reject, timeout, cancel, stop, agent exit run nothing; auto-approve on the project has no effect). Check: `WIRE held`, `WIRE approvals`. Done: old approval tests unchanged. Depends: 10.4, 10.12, 12.1. Closes T-64, T-65. Audit 2026-12-24: held calls built; held.test.mjs passes. Missing: the "auto-approve on the project has no effect" case in held.test.mjs (only workspace-guard and TestWorkspaceAutoApproveNever cover it). Done 2026-12-24 (RESULTS).
- [x] **12.3** (M) Queued proposals and `gateway_note`: run tokens store Asks calls; group, caps, expiry sweep (also at start and wake); note checks `itemId` against ids returned in this run. Files: `server/proxy_queue.go` (new), `server/scheduler.go`. Test first: `queue.test.mjs`. Check: `WIRE queue`. Depends: 12.1. Closes T-66. Done: an Asks call in a run makes a pending row and no upstream call. Audit 2026-12-24: run queue built (proxy_queue_test.go). Missing: queue.test.mjs and `gateway_note`. Audit 2026-12-24, wave 2: `gateway_note` built for events and tasks; proposal notes and `missing` are not. Done 2026-12-25 (RESULTS).
- [x] **12.4** (M) Executor and `proposals/list|get|approve|discard|edit`: hash match, rule re-check at execution (Off refuses), single claim, `executing` before the call, `unknown` after restart, no retry, edited args validated against the schema. Files: `server/proposals.go`, `server/executor.go` (new). Test first: `proposals.test.mjs` plus `TestSimExecutorCrash` (kill between call and record). Check: `WIRE proposals`, `GO server TestSimExecutor`. Done: fake server log shows at most one call per proposal in every case. Depends: 12.3. Closes T-67, T-68, T-69. Audit 2026-12-24: methods and executor built with Go tests. Missing: TestSimExecutorCrash and a wire case that approves once. Done 2026-12-24 (RESULTS).
- [ ] **12.5** (S) Rehearsal mode in the proxy: any non-`read` call is recorded, not run. Files: `server/proxy_queue.go`, `executor.go`. Test first: `TestRehearsalNeverExecutes`. Check: `WIRE rehearsal`. Depends: 12.3, 12.4. Closes T-70. Done: the fake server log has no write call after a rehearsal. Audit 2026-12-24: rehearsal built (proxy_queue_test.go, routine-run.test.mjs). Missing: the named TestRehearsalNeverExecutes and `WIRE rehearsal`.
- [x] **12.6** (S) Push events `actions_waiting`, `run_failed`; no content. Files: `push/payload.go`, `server/push_deliver.go`. Test first: payload tests (size, no free text). Check: `GO push Test`. Depends: 12.3. Closes T-71. Done: both events meet NFR-21 and nothing else changes in the old payloads. Audit 2026-12-24: ticked. push/run_test.go covers actions_waiting and run_failed (size, fixed text, no session id); old payload tests unchanged; all pass (HEAD check.sh exit 0).
- [ ] **12.7** (M) Client types and `ProposalReviewView` (6.3), including held calls. Files: `GatewayProposals.swift`, `ProposalReview*.swift`, `ProposalArgumentsView.swift`, `ProposalEditView.swift`. Test first: `ProposalReviewModelTests`. Check: `APP ProposalReviewModelTests`. Depends: 12.4. Closes T-72. Done: every argument shows and the sent hash equals the shown one. Audit 2026-12-24: review built. Missing: the named ProposalReviewModelTests, including sent hash equals shown hash.
- [ ] **12.8** (S) No Lock Screen answer and no inline answer for workspace approvals: the Live Activity shows them without Allow and Deny; the keyboard rule does not answer them. Files: `Fork/LiveApproval/ApprovalActivityStateMapper.swift`, `ApprovalLiveActivityCoordinator.swift`, `Fork/Push/AppViewModel+Push.swift` (a `today` push opens Today; it only navigates, D-041), `Fork/DeepLink.swift`. Test first: cases in `ApprovalActivityStateMapperTests`, `DeepLinkAndPushTests`. Check: `APP ApprovalActivityStateMapperTests`. Depends: 12.2. Closes T-73. Done: no answer control exists for a workspace approval outside the app screen. Audit 2026-12-24: workspace approvals have no Live Activity answer (ApprovalWorkspaceGuardTests). Missing: the `today` push opening Today, and its cases in the two named test files. Wave 2: productivity pushes open Approvals or Routines; no `today` push exists; no device check.

Parallel: 12.1, 11.x app work. 12.2 and 12.3 both change `proxy.go`: run in order.

## Phase 13: Today, Upcoming, Tasks

- [!] **13.1** (M) Mappings for the chosen servers, `mapping put`, normaliser. Files: `gateway/internal/mapping/` (new), `cmd/acpcode-gateway/main.go`. Test first: `TestMapping*` with fixtures shaped like 10.8's results with sample data. Check: `GO mapping Test`. Depends: 10.8. Closes T-74. Done: the three record kinds normalise from the fixtures. Audit 2026-12-24: mapping and normaliser built and their tests pass. BLOCKED: fixtures shaped from real servers need 10.8.
- [ ] **13.2** (M) Schema v15, refresher (every `refreshSeconds`, after wake, on demand), source errors. Files: `store/items.go`, `server/refresh.go`. Test first: `refresh.test.mjs` (one server down leaves others fresh; only `read`+`runs` tools called). Check: `WIRE refresh`. Depends: 13.1. Done: cache rows and source errors are right after a refresh. Audit 2026-12-24: refresher built; refresh_test.go, TestMigrateV15 and agenda.test.mjs pass. Missing: the named refresh.test.mjs (or an agreed rename) and 13.1.
- [ ] **13.3** (M) `productivity/today|upcoming|tasks|source` and flags. Files: `gateway/internal/agenda/` (new), `server/productivity.go`. Test first: `TestFlags*`, `TestGroupTasks*`, `agenda.test.mjs`. Check: `GO agenda Test`, `WIRE agenda`. Depends: 13.2, 12.3. Closes T-75. Done: the three reads return the section 5 shapes from the cache. Audit 2026-12-24: today, upcoming, tasks and flags built and their tests pass. Missing: `productivity/source` (D-155, not built); NFR-17 (T-75) not measured.
- [ ] **13.4** (S) `productivity/act` and `plan`. Files: `server/act.go`. Test first: `act.test.mjs`. Check: `WIRE act`. Depends: 13.2. Closes T-76. Done: one upstream call per tap; Off is refused. Audit 2026-12-24: `act` built and covered in agenda.test.mjs. Missing: `productivity/plan` (D-155, not built) and the named act.test.mjs. 2026-12-25: `plan` built (D-162). Open: the named act.test.mjs.
- [ ] **13.5** (M) Client types and Today (6.1). Files: `GatewayProductivity.swift`, `Today*.swift`, `ProductivityComposer.swift`. Test first: `TodayModelTests`. Check: `APP TodayModelTests`. Depends: 13.3, 12.7. Done: all 6.1 states render in unit tests. Audit 2026-12-24: Today built; TodayModelTests passes. Missing: a test for each 6.1 state and a look at it on an iPhone with live data.
- [ ] **13.6** (M) Upcoming (6.2). Files: `UpcomingView.swift`, `DayStrip.swift`, `UpcomingModel.swift`. Test first: `UpcomingModelTests`. Check: `APP UpcomingModelTests`. Depends: 13.5. Done: all 6.2 states render; tentative items are marked. Audit 2026-12-24: view built (ProductivityUpcomingTests). Missing: the named UpcomingModelTests, the tentative mark case, and a look with live data on an iPhone.
- [ ] **13.7** (S) Tasks (6.5). Files: `TasksView.swift`, `TasksModel.swift`. Test first: `TasksModelTests`. Check: `APP TasksModelTests`. Depends: 13.4, 13.5. Parallel with 13.6. Done: groups match 6.5; add and done work and queue offline. Audit 2026-12-24: view built (ProductivityTasksTests). Missing: the named TasksModelTests and a look with live data on an iPhone.
- [x] **13.8** (M) Offline cache, asleep screen, task queue (6.4). Files: `ProductivityCache.swift`, `OfflineBanner.swift`, `PendingTaskQueue.swift`. Test first: `ProductivityCacheTests`. Check: `APP ProductivityCacheTests`. Depends: 13.5. Closes T-77. Done: cache is protected and aged; no approval is possible offline. Audit 2026-12-24: cache and queue built. Missing: ProductivityCacheTests; the file protection check is skipped on the simulator. Wave 2: cache, queue and offline screens wired; a cold launch with no connection shows no area, and no screen was looked at. Done 2026-12-25 (RESULTS): ProductivityCacheTests and a cold launch offline. The file protection check is still skipped on the simulator.
- [ ] **13.9** (S, optional) Phone calendar while offline (EventKit, read only, asks permission; `NSCalendarsFullAccessUsageDescription` in `ACPCode/Info.plist`, verify the key for the deployment target). Test first: provider protocol fake. Check: `APP PhoneCalendarTests`. [!] owner decides (Q-9). Depends: 13.8. Files: `Fork/Productivity/PhoneCalendarProvider.swift`, `Info.plist`. Done: the section shows only with permission. Audit 2026-12-24: BLOCKED on the owner (Q-9).

## Phase 14: routines and builder in the app

- [x] **14.1** (M) `routines/list|get|save|setEnabled|runNow|run|delete|templates`, versions on disk, narrowing only, edit pauses. Files: `gateway/internal/routines/` (new), `server/routines.go`. Test first: `routines.test.mjs`. Check: `WIRE routines`. Depends: 10.16, 12.5. Closes T-78, T-79. Done: an edit pauses; narrowing cannot widen; delete removes versions. Audit 2026-12-24: ticked. routines.test.mjs, routine-run.test.mjs and the routine server and store tests pass (HEAD check.sh exit 0).
- [ ] **14.2** (M) `routines/draft` with `gateway_draft_routine`. Files: `server/routine_draft.go`. Test first: `draft.test.mjs` (invalid, oversize, rules in output ignored; session source excludes tool results). Check: `WIRE draft`. Depends: 14.1. Closes T-80. Done: a valid draft is saved disabled; invalid output saves nothing. Audit 2026-12-24: model draft built (D-151: the owner picks the servers, unlike the text above); routines-draft.test.mjs passes in place of draft.test.mjs. Missing: a run with a real model, and the app button that drafts from a session.
- [x] **14.3** (S) Client types. Files: `GatewayRoutines.swift`. Test first: `GatewayRoutinesTests`. Check: `PKG GatewayRoutines`. Parallel with 14.1. Depends: section 5 approved. Done: every routine result decodes. Audit 2026-12-24: ticked. GatewayRoutinesTests pass (HEAD check.sh exit 0, swift test ACPClient).
- [ ] **14.4** (M) Routines screen (6.13). Files: `RoutinesView.swift`, `RoutinesModel.swift`, `RunMarks.swift`. Test first: `RoutinesModelTests`. Check: `APP RoutinesModelTests`. Depends: 14.3. Done: all 6.13 states and mark labels are tested. Audit 2026-12-24: screen built (ProductivityRoutinesTests). Missing: the named RoutinesModelTests covering all 6.13 states.
- [ ] **14.5** (M) Describe and review (6.9, 6.10). Files: `RoutineBuilder*.swift`, `RoutineReviewView.swift`, `RoutineScheduleEditor.swift`, `RoutineToolsNarrowingView.swift`. Test first: `RoutineReviewModelTests`. Check: `APP RoutineReviewModelTests`. Depends: 14.3, 14.2. Done: a description becomes a reviewable routine and a rehearsal starts. Audit 2026-12-24: screens built (ProductivityBuilderTests). Missing: the named RoutineReviewModelTests.
- [ ] **14.6** (S) Rehearsal (6.11). Files: `RehearsalView.swift`. Test first: `RehearsalModelTests`. Check: `APP RehearsalModelTests`. Depends: 14.5. Done: "Turn on" is offered only after a `done` rehearsal of the current version. Audit 2026-12-24: screen built. Missing: the named RehearsalModelTests.
- [ ] **14.7** (M) Files and versions (6.12). Files: `RoutineFilesView.swift`, `RoutineFileEditor.swift`. Test first: `RoutineFilesModelTests`. Check: `APP RoutineFilesModelTests`. Depends: 14.4. Parallel with 14.5. Done: a save makes version n+1 and shows the routine paused. Audit 2026-12-24: screens built. Missing: the named RoutineFilesModelTests.

## Phase 15: iPad, hardening, release

- [ ] **15.1** (L) Regular-width split shell for Productivity. Files: `ProductivitySplitView.swift`, `ContentView.swift`. Test first: `ProductivitySplitTests`. Check: `APP ProductivitySplitTests`. Depends: 13.5; coordinate with PLAN 7.2 and 7.3. Done: at regular width the sidebar and content show; compact width is unchanged. Audit 2026-12-24: wide layouts built (ProductivityWideLayoutTests). Missing: ProductivitySplitTests and on-screen checks (RESULTS 2026-12-24).
- [ ] **15.2** (M) iPad Today (6.16). Files: `DayTimeline.swift`, `ApprovalCardExpanded.swift`. Test first: `DayTimelineLayoutTests`. Check: `APP DayTimelineLayoutTests`. Depends: 15.1. Done: overlap and proposed blocks lay out; approve needs all arguments visible. Audit 2026-12-24: timeline and expanding approval card built. Missing: the named DayTimelineLayoutTests and on-screen checks.
- [ ] **15.3** (S) iPad Upcoming (6.17). Files: `UpcomingColumnsView.swift`. Test first: `UpcomingColumnsTests`. Check: `APP UpcomingColumnsTests`. Depends: 15.1, 13.6. Done: 3 to 7 columns by width. Audit 2026-12-24: column layout built; the 3 to 7 count is tested in ProductivityWideLayoutTests. Missing: the named UpcomingColumnsTests and on-screen checks.
- [ ] **15.4** (S) iPad Routines (6.18). Files: `RoutineWeekGrid.swift`, `RunDetailView.swift`. Test first: `RoutineWeekGridTests`. Check: `APP RoutineWeekGridTests`. Depends: 15.1, 14.4. Done: the grid and run detail match 6.18. Audit 2026-12-24: week grid and run panel built in RoutineWeekView.swift. Missing: the named RoutineWeekGridTests and on-screen checks.
- [x] **15.5** (S) Retention sweep: proposals and their arguments after `proposalRetentionDays`; routine run sessions after 30 days; items on server removal. Files: `server/retention.go`. Test first: `TestRetention`. Check: `GO server TestRetention`. Closes T-81. Depends: 12.4, 13.2. Done: rows older than the limits are gone. Audit 2026-12-24: proposal argument sweep and item removal with a server are built. Missing: deleting routine run sessions after 30 days, and TestRetention. Done 2026-12-24 (RESULTS, plan audit and wave 1).
- [ ] **15.6** (M) Injection test with the chosen model: hostile mail asks to forward and delete; record what it tried. Files: `gateway/scripts/probe-injection.mjs`. Test first: pass = 0 upstream write calls without approval (model behaviour is recorded, not judged). Check: run; RESULTS. Depends: 12.4. Closes T-82. [!] local model. Done: the result is in RESULTS with 0 unapproved writes, or a FAIL with a decision. Audit 2026-12-24: not built (needs a local model).
- [ ] **15.7** (M) Accessibility pass on all 18 screens (VoiceOver, largest text, Increase Contrast, Reduce Motion). Files: views only. Test first: the checklist in RESULTS. Check: simulator run, recorded. Depends: 15.2 to 15.4. Done: every screen has a recorded result. Audit 2026-12-24: not done; no checklist in RESULTS.
- [ ] **15.8** (S) Docs: ARCHITECTURE section for the area, MAC-SETUP (servers, mappings, `pmset` advice), PUSH-TESTING events. Check: `node scripts/check-docs.mjs`. Depends: 14.7. Files: `docs/ARCHITECTURE.md`, `docs/MAC-SETUP.md`, `docs/PUSH-TESTING.md`. Test first: the cross-check fails on a missing ID. Done: the script passes. Audit 2026-12-24: not written. Wave 2: sections added; unticked while 14.7 is open.
- [!] **15.9** (M) Device run on iPhone and iPad with real sign-ins: push, Face ID, asleep and wake. Record. Owner and hardware. Closes T-83. Depends: 15.1 to 15.8. Files: `docs/RESULTS.md`. Test first: the checklist. Check: manual, on devices. Done: each line has a result. Audit 2026-12-24: BLOCKED on the owner and hardware.

Parallel: 15.2, 15.3, 15.4, 15.5 touch different files. `ContentView.swift` (2,087 lines) is changed by 11.3, 11.4, 15.1: never in parallel.

Plan notes (2026-12-23):
- The owner said to proceed; D-138 to D-149 are recorded (10.0), not approved entry by entry.
- 10.2, 10.3 and 10.5 have results in RESULTS. 10.1 is not complete: the live omp version is not recorded. 10.4, 10.6 and 10.7 are open.
- The iPhone screens of phases 11 to 14 exist on sample data ahead of the gateway (`ACPCode/Fork/Productivity/`), at the owner's request. Their tasks stay unticked until they use the gateway.
- AppleScript MCP servers run outside `srt` (owner, 2026-12-23; D-147).
- Gateway packages are built by separate agents and reviewed before wiring.
- 2026-12-23: the read path of 10.9 to 10.15 is built and wired (RESULTS). No task is ticked: `scripts/check.sh` fails on one older wire test, and 10.15 has no live run with the final overlay.
- 2026-12-23: 10.4 has a result; held calls (12.2), the lock screen guard (12.8, except the `today` push) and argument review in the app are built (RESULTS). Still not ticked for the same reason.
- 2026-12-24: rules, proposals, scheduler and routines methods, and the Tools, rules, New session, Approvals and Routines screens, are built (RESULTS, D-150). Still not ticked: `scripts/check.sh` fails on the older test, and nothing has run on a device or with real servers. Left in these phases: model draft, `gateway_note`, the changed notification, server health, the area switch.

- 2026-12-24: the model-written draft (part of 14.2) is built (D-151, RESULTS). 14.2 stays unticked: no run with a real model. `scripts/check.sh` passes.
- Audit 2026-12-24: several notes above are out of date. `scripts/check.sh` exits 0 on HEAD, so the older wire test no longer blocks a tick. Today, Upcoming and Tasks now use the gateway (D-155), and the area switch is built. Ticked by this audit: 10.3, 10.10, 10.13, 10.14, 11.5, 12.1, 12.6, 14.1, 14.3. Other tasks stay open for the reason on each line; most lack the named test.

## Phase 16: bottom tab bar (approved 2026-12-24, built except 16.5)

Plan: `docs/design/area-tab-bar-plan.md`. Decision D-156. App only; no gateway change.

- [x] **16.0** (S) Owner approves D-156 and answers section 7 of the plan. Depends: none. Done: D-156 updated 2026-12-24.
- [x] **16.1** (S) Pure tab model. Files: `ACPCode/Fork/Navigation/AreaTabs.swift`. Test first: `AreaTabsTests`. Check: `-only-testing:ACPCodeTests/AreaTabsTests`. Depends: 16.0. Closes T-84. Done 2026-12-24 (RESULTS).
- [x] **16.2** (M) Bar view and `ContentView` hook: per-tab `navigationPath`, the `serverSessionId` change writes to the owning tab, deep links select the tab. Files: `AreaTabBar.swift`, `ContentView.swift`. Test first: the session-change and deep-link cases of `AreaTabsTests`. Depends: 16.1. Done 2026-12-24 (RESULTS).
- [x] **16.3** (M) Code root screen with the session list and New session. Files: `CodeSessionsView.swift`, `ContentView.swift`. Test first: `CodeSessionsViewTests` for its empty, offline and list states. Depends: 16.2. Done 2026-12-24 (RESULTS).
- [x] **16.4** (M) Drawer cleanup and the wide layout: tabs at the foot of the pinned column, segment on macOS only, remove `OtherAreaBar` where the bar shows, store the tab per device. Files: `AreaSwitch.swift`, `AreaModel.swift`, `ContentView.swift`. Depends: 16.2. Done 2026-12-24 (RESULTS).
- [ ] **16.5** (S) Simulator check with screenshots, recorded in RESULTS. Depends: 16.3, 16.4. Closes T-85. A device check is separate and needs hardware. Audit 2026-12-24: screenshots on iPhone and iPad recorded; VoiceOver and waiting-count badges not checked, so T-85 is partial.

Order: run one at a time; 16.2 to 16.4 all change `ContentView.swift`.

Plan notes:
- 2026-12-24: plan written from the owner's screenshots. Approved the same day: three tabs, no drawer segment, Productivity opens on Today, tabs in the iPad side column. No code yet.

## Phases 17 to 21: Agent Builder (paused 2026-12-25 by D-165, see phase 25; revision 4, taken as direction by D-159; 17.1 in part, 18.1a and 18.4 in part)

Design, proposed decisions P-1 to P-9 and open questions Q-B2, Q-B4 and Q-B5: `docs/design/agent-builder-plan.md`. Prerequisites: 10.1, 10.2, 10.17. Phases 17 and 18 are the first slice: they prove the injection boundary before any host installer exists.

## Phase 17: sandbox proofs and boundary

- [x] **17.0** (S) Owner approves P-1 to P-9 and answers Q-B2, Q-B4 and Q-B5; record the decisions. Depends: none. Done 2026-12-24: D-159, on the owner's instruction to build, with the plan's defaults.
- [ ] **17.1** (L) Proofs with the real harnesses: per-port loopback (generated Seatbelt profile, else Unix sockets with a relay), listen separate from connect; Apple events to Mail only; `process-exec` limited to the harness binaries; IMAP through `srt`; the macOS automation prompt under launchd. Files: `gateway/scripts/probe-sandbox-limits.mjs`. Test first: expected table, all "unknown". **Stop and report.** Depends: 17.0. Audit 2026-12-24: omp only (RESULTS). Per-port works with `localhost:PORT`; no exec limit in the srt CLI. Open: Bob, Claude Code, Apple events, launchd, and the owner's choice on the exec limit.
- [ ] **17.2** (L) Per-agent `srt` profile from a stored policy. Files: `store/`, `server/sandbox_policy.go` (new), `runner_srt.go`. Test first: live `TestAgentSandbox` under `ACPCODE_TEST_SRT`. Depends: 17.1.
- [ ] **17.3** (L) Processes and HOMEs per role, fresh per run; write-denied work folder and harness config; fixed model; `set_model` refused; process cap. Files: `server/supervisor.go`, `workspace_proxy.go`, `projects.go`. Test first: `TestRoleIsolation`. Depends: 17.2. Closes T-91.
- [ ] **17.4** (L) One adapter per harness (oh-my-pi, Claude Code, Bob): command, config writing, built-ins off, allow entry, with command, secrets reference, domains and read paths stored as data. Test first: adapter golden tests. Depends: 17.3.
- [ ] **17.5** (M) Gateway probe of the six cells per harness and installed version; harness records; `harness/list` and `probe`; record in RESULTS; a failed cell: stop and ask. Files: `server/harness.go` (new). Test first: `harness.test.mjs` with a fake harness. Depends: 17.4, 10.1. Closes T-86, T-87, T-88.

## Phase 18: script tools, tested and promoted (oh-my-pi)

- [ ] **18.1** (L) Script tool runner (manifest, typed values, one script per tool) and the view-only reference Mail tool set: plain text and headers, "last N hours" computed by the tool, paging; automation consent triggered on its own. Files: `gateway/internal/scripttools/` (new), `gateway/brokers/mail/` (new). Test first: runner tests with hostile values; tool tests with sample mail. Depends: 17.1. Closes T-89, T-90, T-108.
- [x] **18.1a** (M) Reversible flag on tool rules; irreversible is never Runs, on every path. Files: `toolrules/`, `server/rules.go`, `store/`, app rules screen. Test first: `TestIrreversibleNeverRuns`. Depends: 17.0. Closes T-109. 2026-12-24: gateway built (D-160); app control in progress. Done 2026-12-25 (RESULTS).
- [ ] **18.2** (M) Schema: `promoted_version`, harnesses and model per version, `test_records`. Files: `store/`, `routines/`. Test first: migration tests. Depends: 17.5.
- [ ] **18.3** (L) `routines/test`: lint, preflight with sandbox checks, rehearsal on the run harness, expectations, report; no fallback. Test first: `agent-testing.test.mjs`. Depends: 18.2. Closes T-98.
- [ ] **18.4** (M) Device key enrolment (`enrol-device`), signature check, app key in the Secure Enclave. Files: `server/device_keys.go` (new), `cmd/`, `ACPCode/Security/`. Test first: `TestStepSignature`. Depends: 17.0. 2026-12-24: gateway part built (D-161). The app key is built with 24.3. Open: a check on a real iPhone.
- [ ] **18.5** (M) Role-neutral hash, `testCurrent`, signed `promote`, signed rule loosening; used by scheduler and run now; upgrade rule. Test first: `TestStaleInputs`, `TestPromoteRequired`. Depends: 18.3, 18.4. Closes T-99, T-100.
- [ ] **18.6** (S) Cloud acknowledgement at test and run. Test first: `TestCloudAck`. Depends: 18.2. Closes T-102.
- [ ] **18.7** (M) Scripted hostile agent run against the sandbox and the broker, then the hostile mail on each harness. Depends: 18.1, 18.5, 18.6. Closes T-103, T-106. **Stop and report.**

## Phase 19: host build steps

- [ ] **19.1** (L) Step model, state machine and executor, reusing `proposals/`; capped output; refusal list. Files: `gateway/internal/buildsteps/` (new), `server/build_steps.go`. Test first: `TestSimStepCrash`, `build-steps.test.mjs`. Depends: 18.4, 18.7. Closes T-93, T-94.
- [ ] **19.2** (L) Steps `install` (registry or pinned git, under `srt`, staging, scripts off unless stated), `build` (named toolchain, no network) and `write_files` into content-hashed read-only folders outside the state folder; hash checked at start; empty server HOME. Files: `buildsteps/`, `upstream/upstream.go`. Test first: an installed server starts; a changed file does not. Depends: 19.1. Closes T-107.
- [ ] **19.3** (M) Steps `add_server`, `secret`, `tool_rule`, `mapping`, `sandbox`, `manual`, `check` (syncs the catalogue; reports refused hosts, or a recorded FAIL). Test first: one refusal and one success per type. Depends: 19.2. Closes T-95, T-96.
- [ ] **19.4** (M) App: step list and review (every line, diffs, Face ID, signing, results). Files: `ACPCode/Fork/Productivity/`. Test first: `BuildStepReviewModelTests`. Depends: 19.3.

## Phase 20: builder agent

- [ ] **20.1** (M) Proxy: a session with several gateway-local tools that survives a reload. Files: `proxy/local.go`. Test first: `TestLocalToolSet`. Depends: 17.3.
- [ ] **20.2** (M) Builder prompt, four skills and the mail-actions template (with the reference tool set) as data shipped in the gateway. Files: `gateway/internal/builder/` (new). Test first: golden tool names and size caps. Depends: 18.1.
- [ ] **20.3** (L) `build/start` on any of the three harnesses: builder session with `catalog_list`, `draft_write`, `step_propose`, `step_status`, `test_report`; start from a template. Test first: `builder.test.mjs`; one recorded live build per harness. Depends: 20.1, 20.2, 19.3, 18.3. Closes T-92, T-105.
- [ ] **20.4** (M) App: templates, harness pickers, builder chat with steps inline, test, result, promote, run now, versions. Test first: `BuilderSessionModelTests`, `AgentTestModelTests`. Depends: 20.3, 19.4, 18.5.
- [ ] **20.4a** (M) Several skills per agent version, and the ship review screen (code, scripts, skills, tools, policy, test, changes). Files: `routines/`, `server/routines.go`, `ACPCode/Fork/Productivity/`. Test first: `ShipReviewModelTests`. Depends: 20.4. Closes T-110.
- [ ] **20.4b** (S) Recorded build with a download, a build and two skills, checked before and after approval. Depends: 20.4a. Closes T-111.
- [ ] **20.5** (S) Live proof: add a harness model key, a server, a policy and an agent from the app, and run it, with no restart. Depends: 20.4. Closes T-97.

## Phase 21: chat, writes and the mail case end to end

- [ ] **21.1** (M) `chatStart` with narrowing on every mint and reload; `rollback`. Test first: `agent-chat.test.mjs`. Depends: 18.5. Closes T-101.
- [ ] **21.2** (M) Mail draft and tag tools, reversible; no send, delete or move tool. Test first: hostile values; 0 sent or deleted. Depends: 18.7, 18.1a.
- [ ] **21.3** (M) End to end from the app on the Mac: build from the template, approve the steps, test, promote, summarise the last 8 hours and list actions; update ARCHITECTURE, MAC-SETUP and SPEC. Depends: 20.5, 21.1, 21.2. Closes T-104.

## Phases 22 to 27: goals build (approved 2026-12-25)

Contract: `docs/design/goals-build-plan.md`. Decisions D-163 to D-169. Built by Haiku agents, reviewed by a Sonnet agent, then an Opus agent.

### Phase 22: files and artifacts
- [x] **22.1** Gateway: `files/list`, `files/read`, `artifacts/list`. Closes T-112, T-113. Done 2026-12-25 (RESULTS).
- [x] **22.2** App: Files screen, artifacts lists, preview, share, tool-row links. Depends: 22.1. Closes T-114. Done 2026-12-25 (RESULTS).

### Phase 23: small fixes and performance
- [x] **23.1** Gateway: schedule kinds and the missed push. Closes T-115. Done 2026-12-25 (RESULTS).
- [x] **23.2** App: schedule editor, run link on iPhone, skills link, builder text box, one New routine button. Closes T-117. Done 2026-12-25 (RESULTS).
- [x] **23.3** App: model and mode in the new-session sheet. Closes T-116. Done 2026-12-25 (RESULTS).
- [x] **23.4** Gateway: partial index, tail subscribe, snapshot cache, retention. Closes T-120, T-121. Done 2026-12-25 (RESULTS).
- [x] **23.5** App: tail open, reconnect, home poll, image decode. Closes T-118, T-119. Done 2026-12-25 (RESULTS).

### Phase 24: one MCP list
- [x] **24.1** Gateway: signed `put` and `delete`, `test`, list fields, `device/key`. Closes T-122, T-123, T-124. Done 2026-12-25 (RESULTS).
- [x] **24.2** Gateway: proxy for coding sessions. Depends: 24.1. Closes T-125. Done 2026-12-25 (RESULTS).
- [ ] **24.3** App: device key (closes the open part of 18.4), server editor, test, move to gateway. Depends: 24.1. 2026-12-25: built; enrolment, add, test and rules worked in the simulator with a software key. Open: Face ID and the Secure Enclave on an iPhone.

### Phase 25: builder as a coding session
- [x] **25.1** Gateway: `builder/prepare`, `list`, `check`, `import`, several skills, tool store. Depends: 24.1. Closes T-126, T-127, T-128, T-129. Done 2026-12-25 (RESULTS).
- [x] **25.2** App: start, review and import. Depends: 25.1, 24.3. Done 2026-12-25 (RESULTS).

### Phase 26: isolation and harnesses
- [x] **26.1** Gateway: kind per runner, `isolation` in `initialize`. Closes T-130. Done 2026-12-25 (RESULTS).
- [ ] **26.2** Gateway: Claude Code in the workspace and `harness probe`. Depends: 26.1. Closes T-131. 2026-12-25: built; the probe passes a compliant stand-in and refuses a hostile one under real `srt`. Open: the probe with the real Claude Code.
- [x] **26.3** App: isolation shown, runner choice in Productivity. Depends: 26.1. Done 2026-12-25 (RESULTS).

### Phase 27: look and first run
- [ ] **27.1** Gateway: `pair` with a QR code. App: scanner, paste, simpler add-server form. Closes T-132. 2026-12-25: built and tested; the paste path works. Open: scanning a code with a real camera.
- [x] **27.2** App: status dots, titles, tokens, type, touch sizes, one badge, one inbox, one new-session sheet, landscape. Closes T-133. Done 2026-12-25 (RESULTS).
- [x] **27.3** Sonnet critical review and fixes, full checks, Opus final review and fixes, RESULTS. Depends: all. Done 2026-12-25 (RESULTS).

## Phase 28: productivity setup (approved 2026-12-25)

Contract: `docs/design/productivity-setup-plan.md`. Decision D-172.

- [x] **28.1** Gateway: `productivity setup` and `status`. Closes T-134, T-135, T-136. Done 2026-12-25 (RESULTS).
- [x] **28.2** Gateway: model settings at each start, `productivity` in `initialize`. Closes T-137. Done 2026-12-25 (RESULTS).
- [x] **28.3** App: the "Productivity is off" screen, the tab and the Settings row. Closes T-138. Done 2026-12-25 (RESULTS).
- [x] **28.4** Sonnet critical review and fixes, full checks, Opus final review and fixes, RESULTS. Depends: 28.1 to 28.3. Done 2026-12-25 (RESULTS).

## Phase 29: remote app releases (asked for 2026-12-27)

Guide: `docs/TESTFLIGHT.md`. Decision D-174.
- [x] **29.1** `scripts/testflight.mjs`, its tests in `scripts/check.sh`, and the privacy manifest. Closes T-139. Done 2026-12-27 (RESULTS).
- [!] **29.2** First release with the real key. Closes T-140. BLOCKED: needs the owner's API key and app entry.

## Phase 30: one simple configuration (approved 2026-12-27)

Why: `docs/design/simplify-plan.md`. Contract: `docs/design/simplify-build-plan.md`. Decisions D-175 to D-183. Built by Haiku agents, each stage reviewed by a Sonnet agent, the whole by an Opus agent.

- [x] **30.1** Ports instead of all local access, and the probe. Closes T-141. Done 2026-12-28 (RESULTS). Bob and Claude Code are not probed: not installed.
- [x] **30.2** Version 2 config, conversion, `setup`, `doctor`, `devices`; the old parts removed. Closes T-142, T-143, T-144. Done 2026-12-28 (RESULTS).
- [x] **30.3** `pair` on the gateway and in the app. Depends: 30.2. Closes T-145, T-146. Done 2026-12-28 (RESULTS). Open: a real camera and phone.
- [x] **30.4** One MCP list, one choice per tool. Closes T-147, T-148. Done 2026-12-28 (RESULTS).
- [x] **30.5** Session approval, Options, one Assistant. Closes T-149, T-150. Done 2026-12-28 (RESULTS).
- [x] **30.6** The gateway's task list, and using a server by preview. Closes T-151, T-152. Done 2026-12-28 (RESULTS).
- [x] **30.7** One-page guide, reference, counts. Closes T-153. Done 2026-12-28 (RESULTS).
- [x] **30.8** Opus review of the whole, fixes, full checks, RESULTS. Depends: all. Done 2026-12-28 (RESULTS).
- [ ] **30.9** Remove the old config format, one release after 30.2 (D-181).

## Design alignment (D-152, 2026-12-24)

Plan: `docs/design/design-alignment-plan.md`.
- [x] DA.1 Tokens, shared components and accent colour.
- [ ] DA.2 Screens restyled, productivity and Code. Audit 2026-12-24: screens restyled; several not seen on screen (list in RESULTS 2026-12-24), so it stays open.
- [x] DA.3 Drawer areas and productivity sidebar.
- [x] DA.4 Tests and simulator screenshots, recorded in RESULTS.

## Backlog (set aside 2026-11-07)

Owner decision, 2026-11-07: Linux host work is moved to the backlog. Not started; re-open when a Linux host is available.
- [ ] 1.11 Deploy on the host: Caddy with `deploy/Caddyfile`, gateway with `deploy/acpcode-gateway.service` (Linux).
- [ ] 1.12 Point the unmodified app at the gateway on the Linux host (needs 1.11).
- [ ] 4.1 Bob project container on Linux, T-47 cold start on the Linux host (`deploy/bob-project.Containerfile`, verify).

Set aside, not investigated (owner decision, 2026-11-07): the first concurrent Podman run stalled after N=2 with idle containers (RESULTS 2026-11-07, concurrency entry). Cause unknown.

Accepted, not met (owner decision, 2026-11-07): NFR-15 cold start at 3 s p95 under the Apple runner at concurrency. Single-project load meets the target; concurrent load does not (D-083).
