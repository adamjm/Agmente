# Decisions

Append only. To change a decision, add a new entry that supersedes the old one. Do not edit old entries.

## D-001 Gateway in Node.js 22 with one dependency, `ws`
- **Date:** 2026-11-05
- **Decision:** Write the gateway in plain JavaScript (ES modules) for Node.js 22 LTS. Use the built-in test runner (`node --test`). Use `ws` as the only runtime dependency, pinned to an exact version.
- **Reason:** Bob ships as an npm package, so Node is already on the host. Node has no built-in WebSocket server. `ws` supports `noServer` mode, so the gateway can authenticate on the HTTP `upgrade` event before any WebSocket exists, and it supports `maxPayload`. Plain JavaScript avoids a build step in the check gate.

## D-002 ACP on the wire between phone and gateway
- **Date:** 2026-11-05
- **Decision:** The phone speaks ACP to the gateway. The gateway proxies ACP and adds methods named `_acpcode/*`.
- **Reason:** The fork keeps its tested ACP client code. ACP reserves names that start with `_` for extensions.

## D-003 Mutual TLS at Caddy plus hashed bearer tokens at the gateway
- **Date:** 2026-11-05
- **Decision:** Caddy requires a client certificate. The gateway also requires a bearer token, stored in its config as a SHA-256 hash and compared in constant time.
- **Reason:** Two independent controls. A TLS misconfiguration alone does not open the agent. The config file holds no secret (NFR-14). The current app already sends `Authorization: Bearer`, so phase 1 works with the unmodified app.

## D-004 Phase order differs from the review roadmap
- **Date:** 2026-11-05
- **Decision:** Phases are 0 scaffold, 1 gateway, 2 iOS hardening, 3 sessions and git, 4 Bob live, 5 rendering, 6 management. In the review, Bob came before sessions.
- **Reason:** Phases without credentials come first. Phase 3 runs against a fake agent that copies Bob's captured capabilities and behaviour (F-11, F-12). Phase 4 then confirms the behaviour on real Bob.

## D-005 Gateway in a `gateway/` folder of the private fork
- **Date:** 2026-11-05
- **Decision:** Keep the gateway in `gateway/` in the fork repository, not in a separate repository. Put new app code in new files under `ACPCode/Fork/` and `ACPCode/Security/`.
- **Reason:** The fork is not going upstream. One repository keeps app and gateway changes in one commit. Upstream never touches these folders, so merges stay small.

## D-006 Phase 1 keeps one agent process per connection
- **Date:** 2026-11-05
- **Decision:** In phase 1 the gateway spawns one agent per authenticated socket and kills it when the socket closes.
- **Reason:** It matches `stdio-to-ws` without `--persist`, so phase 1 is a safe drop-in. Phase 3 task 3.4 supersedes this with one agent per project.

## D-007 Event log in SQLite through `node:sqlite` (proposed)
- **Date:** 2026-11-05
- **Decision:** Proposed: store the event log in SQLite with WAL, through the built-in `node:sqlite` module. Confirm or supersede in phase 3 task 3.2.
- **Reason:** No new dependency. Risk: `node:sqlite` prints an experimental warning in Node 22.23.4 (seen in the scaffold build). Fallback: `better-sqlite3`.

## D-008 Bob and git run inside the project container
- **Date:** 2026-11-05
- **Decision:** Each project runs in its own container as an unprivileged user. The gateway runs Bob and every git command there, never in its own process.
- **Reason:** Repository config can make git run programs (F-20), and Bob can write that config. Inside the container, such a program reaches only what Bob can already reach.

## D-009 The gateway never approves a tool call
- **Date:** 2026-11-05
- **Decision:** No gateway code path answers `session/request_permission` with an allow option. On timeout it selects a reject option, or answers `cancelled` if there is none. Bob never runs with `--auto-approve`.
- **Reason:** The phone's approval is the last control between the internet and a shell.

## D-010 The overlay replaces `CLAUDE.md` and keeps the upstream `README.md`
- **Date:** 2026-11-05
- **Decision:** The overlay ships a new `CLAUDE.md` and a new `FORK.md`. It does not overwrite `README.md`.
- **Reason:** The new `CLAUDE.md` must drive the phased workflow. It still points to `Agents.md` for iOS conventions, which the old file did. Keeping `README.md` avoids a merge conflict on every upstream change to it.

## D-011 Track the shared `.claude/` files in git
- **Date:** 2026-11-05
- **Decision:** Change the upstream `.gitignore` line `.claude/` to `.claude/*`, `!.claude/settings.json` and `!.claude/commands/` (PLAN task 0.2). Keep `.claude/settings.local.json` ignored.
- **Reason:** Upstream ignores the whole `.claude/` folder (`.gitignore` line 16 at `87f224e`). Without this change, `/next` and the permission rules never reach git, and a fresh clone loses them. Tested on the clone: the change tracks exactly `settings.json` and `commands/next.md`. A negation cannot re-include files under an ignored directory, so the folder pattern must become `.claude/*`.

## D-012 The agent env test allows `__CF_USER_TEXT_ENCODING` on macOS only
- **Date:** 2026-11-06
- **Decision:** In `gateway/test/agent.test.mjs`, the allow-list test accepts exactly one extra name, `__CF_USER_TEXT_ENCODING`, and only when `process.platform` is `darwin`. All other names must still be `PATH`. The gateway code does not change. Approved by the owner on 2026-11-06.
- **Reason:** macOS adds this variable (a uid and text-encoding value, no secret) to every child process, even under `env -i` (RESULTS 2026-11-06). The gateway does not pass it, so it is not a leak. On Linux, the deployment target, the test stays as strict as before.

## D-013 Bob's folder trust is not a folder control; the gateway confines Bob
- **Date:** 2026-11-06
- **Decision:** Revise F-15, Q-6 and PLAN 4.3 for Bob 2.0.9. The gateway does not rely on Bob's trust check. Bob stays confined by three controls: the gateway `cwd` guard (FR-6), starting Bob with its process `cwd` set to the project folder (task 3.4), and the project container (D-008). At registration the gateway still writes the project path as `TRUST_FOLDER` in the container's `$HOME/.bob/trustedFolders.json`, so projects keep working if Bob brings back the 2.0.7 default. It never passes `--trust`. Approved by the owner on 2026-11-06.
- **Reason:** Live probes and package source (RESULTS 2026-11-06) show three things. Bob checks trust against its process working directory, not `session/new` `cwd`. On 2.0.9 a folder with no trust entry is trusted. A `DONT_TRUST` entry matches only its exact path, so a deny-by-default list is not possible.

## D-014 Revise F-12 and record F-21: never two Bob processes on one task store
- **Date:** 2026-11-06
- **Decision:** F-12 now records what Bob does: `session/load` and `session/resume` are refused during a turn in the same process, and rebuild the session when it is idle. New finding F-21: two Bob processes that share a `HOME` can open the same session, and a completed turn can vanish from the stored history with no error. Q-1 and Q-5 are answered. FR-20 stays, with a new reason: an idle load rebuilds the session and replays history into the event log. Task 3.1 and T-21 now model the real behaviour. The gateway must never let two Bob processes use one task store. The design for that is a separate decision. Approved by the owner on 2026-11-06.
- **Reason:** Live probes on Bob 2.0.7 and 2.0.9 (RESULTS 2026-11-06) contradict the old F-12 (a load cancels the turn), and showed silent data loss with two processes (`gateway/scripts/probe-bob-races.mjs`, R2 and R3).

## D-015 One Bob process per task store, enforced in layers
- **Date:** 2026-11-06
- **Decision:** The gateway never lets two Bob processes use one task store (one `HOME/.bob/db/bob.db`). Layers:
  1. Each project runs in its own container with its own `HOME`, so each project has its own `bob.db`, apart from other projects and from the owner's own Bob (D-008).
  2. One supervisor per project (task 3.4). All sockets for a project share one Bob process. A replacement starts only after the old process has emitted `exit`, never just after a signal. FR-20 stops reloads of live sessions.
  3. An exclusive lock on the project's `HOME` before spawn, as a backstop against a second gateway or an orphaned Bob after a crash. With containers, a fixed container name `acpcode-<projectId>` is the lock (verify: Podman refuses a second container with the same name).
  4. The gateway event log (FR-18) is the transcript the phone shows. Bob's replay is not the source of truth.
  Interim, until task 3.4: the gateway frees an agent slot on the agent's `exit`, not on socket close. `config.example.json` sets `maxAgentsPerIdentity` and `maxAgentsTotal` to 1. NFR-4 (4 and 16) stays the target for phase 3, when caps count per project and not per socket. Approved by the owner on 2026-11-06.
- **Reason:** F-21 shows silent loss of a completed turn when two Bob processes open one session. Bob keeps all sessions of a `HOME` in one SQLite file, and the phase 1 gateway can run two Bob processes: one per socket (D-006), plus a 2 s overlap after a socket closes while the old Bob handles `SIGTERM`. The interim changes close both paths in phase 1. They cost one phone connection at a time; a second gets 429.

## D-016 Start a project's container on demand and stop it when idle
- **Date:** 2026-11-06
- **Decision:** Registering a project only records it, creates its `HOME` volume and writes its trust entry (PLAN 4.3). The first request for the project starts its container `acpcode-<projectId>` and Bob (FR-45). When every session in the project has been idle for the idle time (NFR-10 default 30 min), with no running turn, no pending approval and no subscriber, the gateway stops Bob, then the container, and waits for it to exit. A request during the stop waits, then starts a fresh container. If a container with the project's name is already running when the gateway starts (after a crash), the gateway stops it and waits for it to exit before starting its own. It never starts a second one (D-015). New target NFR-15: a cold start loads an existing session in at most 3 s p95 on the host. Approved by the owner on 2026-11-06.
- **Reason:** Idle projects then use no memory, and Bob's start-up is short. On a Mac Podman VM a fresh container loaded an existing session in 1.5 s median, 1.6 s max, against 1.4 s for Bob on the host (RESULTS 2026-11-06). The 3 s target leaves room for a larger history and a slower host. It must be confirmed on the Linux host (T-47). Cost: the first request after an idle period waits about 1.5 s, and a pending approval keeps a container running for up to 12 h (NFR-10).

## D-017 Hard fork: no upstream merges
- **Date:** 2026-11-06
- **Decision:** This fork never merges upstream changes in and never sends changes upstream. This supersedes the merge reasoning in D-005 and D-010. The gateway still lives in `gateway/`. New feature code still goes under `ACPCode/Fork/` and `ACPCode/Security/`, but upstream files may be changed freely when that is the cleaner design. R-3 is closed. For PLAN 2.5: extract the duplicated WebSocket transport into one local package, `ACPCodeTransport`, now. Stated by the owner on 2026-11-06.
- **Reason:** The rule to keep upstream edits small existed only to keep hand merges cheap (D-005). With no merges, one transport means 2.4, 2.6 and 2.7 change and test one file instead of two copies.

## D-018 The app connects only to hosted `wss://` endpoints
- **Date:** 2026-11-06
- **Decision:** FR-11 now refuses `ws://` for every host. Tailscale is not a supported way to reach the gateway, and neither are other private-network paths. T-15 is revised to match. Whether Debug builds keep `ws://` for loopback (simulator testing) is still open. Stated by the owner on 2026-11-06.
- **Reason:** The owner reaches Bob only through the hosted gateway behind Caddy with TLS and a client certificate (D-003). Plaintext on a private network was a convenience, and it widened what the app would send a token over.

## D-019 `ws://` for Debug loopback and for servers marked "Local only"
- **Date:** 2026-11-06
- **Decision:** Narrows D-018, which made the app `wss://` only. `ws://` is allowed in two cases. (a) Debug builds, to loopback hosts, so the simulator can reach a gateway on the Mac. (b) A per-server "Local only" setting, off by default, which allows `ws://` to loopback, `.local` and RFC 1918 hosts in any build. A "Local only" server refuses every non-local host, even over `wss`, so a misconfigured entry cannot send its token to the internet. The form warns that the token travels unencrypted. Tailscale (`100.64/10`) stays unsupported. Stated by the owner on 2026-11-06. The owner's words were "local only"; that this covers RFC 1918 and `.local` as well as loopback is an interpretation, confirmed in plan approval.
- **Reason:** Local testing and home-network use without a TLS proxy. The scope is explicit per server, so the default stays hosted `wss` only.

## D-020 A pending approval keeps the project running until the approval timeout
- **Date:** 2026-11-06
- **Decision:** While a session has a pending `session/request_permission`, the project's agent and container stay running, up to `limits.approvalTimeoutSeconds` (NFR-10 default 12 h). The idle stop (FR-45) waits until the approval is answered or times out (then rejected, D-009). This confirms what D-016 said. The Phase 3 plan is approved. Stated by the owner on 2026-11-06.
- **Reason:** Stopping Bob with a permission request open would end the turn the phone was asked to approve. The owner accepts the cost: an idle project with a pending approval uses one running agent (about 310 MB measured for an idle `bob acp` 2.0.9 on this Mac) for up to 12 h.

## D-021 The gateway moves to Go; the wire-level suite is the contract
- **Date:** 2026-11-06
- **Decision:** Supersedes D-001. The gateway is a Go program (`gateway/cmd/acpcode-gateway`, packages under `gateway/internal/`), built to `gateway/bin/acpcode-gateway`, Go 1.24 or later. Its one runtime dependency is `github.com/coder/websocket` v1.8.15, pinned in `go.mod` and hashed in `go.sum`. The gateway tests are wire-level: they start the gateway as a separate process from `ACPCODE_GATEWAY_CMD`, write its config file, and talk to it only over HTTP and WebSocket, its CLI, and its audit log on stderr. No test imports gateway code. The suite stays in Node (`node --test`, `ws` as the test client, the fake agent), because Bob is a Node program and the fake agent copies Bob. `scripts/check.sh` builds the Go gateway, runs `go vet` and its unit tests, and runs the wire suite against both gateways. The Node gateway (`gateway/src/`) stays as the reference until the owner approves removing it. The token tool is now `acpcode-gateway new-token <device-id> <identity>`; `gateway/scripts/new-token.mjs` stays until then. D-007 (`node:sqlite`) no longer applies: task 3.2 chooses a SQLite driver for Go in a new entry. Stated by the owner on 2026-11-06 ("rewrite the tests as wire-level checks, test node, then migrate it to golang now").
- **Reason:** The owner asked for a smaller, more robust daemon. Measured on this Mac (RESULTS 2026-11-06): idle RSS 12.9 MB for Go against 58 MB for Node; the same 53 wire tests pass on both; round-trip overhead p95 0.02 ms (Go) against 0.13 ms (Node). Go gives one static binary, checks types at compile time, and has mature SQLite drivers for phase 3. `coder/websocket` was chosen over `gorilla/websocket` because it is maintained (last release June 2026; gorilla's last is June 2024), has no dependencies of its own, allows concurrent writes, and enforces the read limit by closing with 1009 without buffering past the limit.
- **Differences from the Node gateway, by design:**
  1. Phone messages are re-serialized by an order-preserving encoder (`internal/jsonv`): key order kept, the last value of a duplicate key wins (as `JSON.parse`), and number literals are kept as written, so a large integer id is not rounded.
  2. Config strings must be JSON strings. Node's regex checks coerced a number such as `"id": 123` to text and accepted it.
  3. After the agent exits, the Go gateway waits (up to 1 s) until it has forwarded the agent's last output, then closes the socket. The Node gateway passes the same test without an explicit wait. In both, the slot is released only after the exit.
  4. The HTTP server reads headers within 10 s and caps them at 16 KiB.
  5. Agent stdout backpressure is a blocking WebSocket write, with no audit line. Phone-to-agent backpressure writes a `backpressure` audit line in both gateways.
- **Found by the wire suite, fixed in both gateways:** Node's `readline` ends a line at U+2028 and U+2029, and `JSON.stringify` leaves them raw. So one phone message could reach a `readline`-based agent as two lines, which breaks the "one line per message" rule of FR-7. The Node gateway now escapes both; the Go encoder always did. Whether Bob's own stdin reader splits on U+2028 is not verified.

## D-022 Remove the Node gateway
- **Date:** 2026-11-06
- **Decision:** Completes D-021. `gateway/src/` and `gateway/scripts/new-token.mjs` are deleted; the Go binary is the only gateway. The wire suite's default target is `gateway/bin/acpcode-gateway`, and `scripts/check.sh` runs the suite once, against it. The Bob probes (`gateway/scripts/probe-bob.mjs`, `probe-bob-races.mjs`) now start the gateway as a process through the test harness (`spawnGateway`) instead of loading it in-process. Each gives the gateway its own working directory and a disposable `HOME`, which the agent inherits through `envPassthrough`. The race probe wraps Bob in `/bin/sh -c 'exec "$@" 2>>file'` in its own config to keep Bob's stderr, which the gateway discards. Node stays a dependency of the test suite, the fake agent and Bob. Stated by the owner on 2026-11-06 ("Yes, remove it").
- **Reason:** The Go gateway passed the same 53 wire tests and the check gate (RESULTS 2026-11-06). Two implementations would have to be kept in step for phase 3.

## D-023 Event log in SQLite through `modernc.org/sqlite`
- **Date:** 2026-11-06
- **Decision:** Supersedes D-007. The gateway's database is SQLite through `modernc.org/sqlite` v1.61.1, a pure-Go translation of SQLite (no cgo), pinned in `go.mod` and hashed in `go.sum`. It is the gateway's second runtime dependency. It brings nine indirect modules into the build (`modernc.org/libc`, `mathutil` and `memory`, `golang.org/x/sys`, `google/uuid`, `dustin/go-humanize`, `mattn/go-isatty`, `ncruces/go-strftime`, `remyoudompheng/bigfft`). The database is `<stateDir>/gateway.db`, in a folder created with mode 0700. Settings: `journal_mode=WAL`, `synchronous=NORMAL`, `busy_timeout=5000`, `foreign_keys=ON`, `BEGIN IMMEDIATE` for transactions, and one connection, so the gateway serializes its own writes and `seq` assignment cannot race. The schema follows the phase 3 plan notes (`projects`, `sessions`, `events`, `reads`, `approvals`) and its version is kept in `PRAGMA user_version`. The gateway refuses a database whose schema is newer than its own. The driver needs Go 1.26, so the gateway's Go minimum rises from 1.24 (D-021) to 1.26. Chosen by the owner on 2026-11-06 from four options: `modernc.org/sqlite`, `ncruces/go-sqlite3` (pre-1.0), `mattn/go-sqlite3` (cgo) and plain files without SQLite.
- **Reason:** It keeps the gateway one binary with no C toolchain, and it follows upstream SQLite releases. WAL keeps a committed event across a gateway crash or SIGKILL (NFR-7) without crash-safety code of our own. Measured on this Mac (RESULTS 2026-11-06): 10,000 events, one commit each, written in 0.55 s and read back in 26 ms (NFR-6 allows 1 s); after SIGKILL, all 500 acknowledged events were present with no gap. Cost: a probe binary with only the store and driver is 8.8 MB, so the gateway grows from 9.8 MB to roughly 17 MB (estimate). With `synchronous=NORMAL`, the last transactions before a power loss (not a process crash) can roll back; T-20 tests SIGKILL.

## D-024 Project registry: gateway-answered `_acpcode/*` methods, `stateDir`, project homes
- **Date:** 2026-11-06
- **Decision:** PLAN 3.3. The gateway answers every `_acpcode/*` request itself, after the message guard (FR-6, FR-7) and before anything is forwarded; none reaches the agent. An unknown `_acpcode/*` method gets `-32601`, and an `_acpcode/*` notification is ignored. Two methods exist so far:
  - `_acpcode/projects/create {name, path, defaultMode?}` returns `{project}`. `name` is trimmed, 1 to 100 characters, with no control characters. `defaultMode` is optional and must match `^[a-z][a-z0-9_-]{0,31}$`. `path` must be absolute and exist, must be a directory, and its realpath must be a root or inside one (T-25). The realpath is stored, and a second project on the same realpath is refused with `data.projectId`. The id is 12 random lowercase hex characters, so `acpcode-<projectId>` is a valid container name (D-015).
  - `_acpcode/projects/list` returns `{projects: [{id, name, path, defaultMode}]}`, oldest first, with `defaultMode` null when unset.
  - Creating a project makes its `HOME`, `<stateDir>/homes/<projectId>` (mode 0700), and writes `.bob/trustedFolders.json` (mode 0600) with `TRUST_FOLDER` for the project path as the agent sees it (D-013). With the host runner that is the host path; task 3.4 decides the path and `HOME` for the podman runner (`/work` and a volume).
  - New required config key `stateDir`: an absolute path other than `/`. It holds `gateway.db` (D-023) and the project homes. The gateway exits non-zero when it cannot open the database there. The audit log gets one new field, `project` (a project id), used by the `project_created` event.
  - Any authenticated identity may create and list projects, because one person owns the gateway (SPEC 2, FR-25).
- **Reason:** SPEC 6.2 and the phase 3 plan notes. Answering `_acpcode/*` in the gateway keeps the agent's input to ACP only. Writing the trust entry at registration follows D-013. A random id keeps project names out of container names and paths.

## D-025 One agent per project; sockets own no agent
- **Date:** 2026-11-06
- **Decision:** Supersedes D-006, and replaces the interim release rule of D-015 (the slot is now a project agent's, not a socket's). PLAN 3.4, as planned in the approved phase 3 notes.
  - **Sockets.** A socket is an authenticated client. Opening one starts nothing. The gateway caps open sockets per identity with the new limit `maxConnectionsPerIdentity` (default 8; HTTP 429 before upgrade). FR-5, NFR-4 and T-7 are revised to match. `maxAgentsPerIdentity` is accepted, so old configs still load, but it is no longer used. Everything sent to a socket goes through one queue per socket. Above 2 × `maxMessageBytes` + 1 MiB queued, that socket is closed with 1013 "client too slow", so a slow phone never blocks a shared agent. Closing a socket leaves its project's agent running.
  - **Projects.** One agent per project. It starts on the first request routed to the project; all sockets and identities share it. A request whose start would exceed `maxAgentsTotal` (running project agents) gets JSON-RPC `-32000` "agent capacity reached".
  - **Routing**, after the guard: by `params.sessionId` when the gateway has recorded that session (from a successful `session/new`, `session/load` or `session/resume`); else by `params.cwd` (the deepest registered project that is the cwd or contains it); else the project this socket used last. A `session/new` without a cwd, an unknown session, a cwd in no registered project, and a session sent with another project's cwd are refused with `-32602`. A socket attaches to a session when it sends a message for it, or when its `session/new`, `session/load` or `session/resume` succeeds. Session notifications go to the attached sockets; notifications without a session go to every socket that used the project.
  - **Exit.** When the agent exits, pending requests get `-32000` "agent exited", sockets stay open, and the sessions are no longer live. The next request starts a new agent, but only after the old process has exited. An agent line over `maxMessageBytes` stops the agent. Gateway shutdown stops every agent and waits for each to exit, up to the kill grace plus 1 s.
  - **Runners (`runner` config key).** `host` runs the agent on the gateway host with its working directory set to the project folder (D-013) and `HOME` set to `<stateDir>/homes/<projectId>`. Config refuses it unless `runner.allowHost` is true; it is for tests and development. Its lock is an exclusive `flock` on `<home>/.acpcode.lock`, taken without waiting. The agent inherits the locked file, so the lock lasts while the agent lives, even after a gateway crash. `podman` runs `podman run --rm -i --name acpcode-<projectId> --pull=never --init` with the project folder and the project home mounted at their host paths, so ACP paths need no translation. It also passes `-w <project>`, `-e HOME=<home>`, and `-e NAME` for each allow-listed variable, by name only. The container name is the lock (D-015). The podman runner is unit-tested for its arguments but not yet run live (verify in PLAN 4.1). Both runners always set `HOME`; the gateway's own `HOME` never reaches an agent.
  - **Audit.** `connect` no longer has a pid. New events: `agent_start` (project, pid), `agent_capacity`, `route_refused`, `response_dropped` and `client_slow`. `agent_exit` and `agent_error` now carry the project.
  - Approved with the phase 3 plan by the owner on 2026-11-06; the owner asked for task 3.4 on 2026-11-06.
- **Reason:** FR-16 and FR-45. F-21 showed that two Bob processes on one task store silently lose a completed turn. With one agent per project and a lock that the agent itself holds, there is only ever one process per store. Measured through the new gateway on live Bob 2.0.9 (RESULTS 2026-11-06): a second socket's load and prompt during a turn reach the same Bob and are refused (`-32600`); one Bob process ran; the stored history kept every completed prompt.

## D-026 The gateway answers `initialize`, remaps ids, and relays only permission requests
- **Date:** 2026-11-06
- **Decision:** PLAN 3.4, from the approved phase 3 notes.
  - **`initialize`.** A phone's `initialize` never reaches an agent. The gateway answers with the agent's last captured initialize result (`<stateDir>/agent-initialize.json`), or with Bob 2.0.9's result (F-11, embedded) before any agent has run, plus `_meta["acpcode/gateway"] = {version, extensions}`. Today that is `{version: "0.3.0-dev", extensions: ["projects"]}`, so the app can detect the gateway. Toward each agent, the gateway sends its own `initialize` with `clientCapabilities: {}`, because the phone has no project files or terminal to offer. The agent must answer within 60 s, or the start fails.
  - **Ids.** Each forwarded request gets an agent-side number from the project's counter. The response is mapped back to the socket and the id it came from, so sockets that use the same ids never see each other's responses.
  - **Agent requests.** `session/request_permission` goes to the sockets attached to its session under a gateway id `acpcode-perm-<n>`. The first answer goes to the agent with the agent's id; a later answer, or a response to an id the gateway never sent, is dropped and audited (`response_dropped`). If no socket is attached, the request stays pending; task 3.9 adds the queue, the log and the timeout. The gateway never answers a permission request itself (D-009). Every other agent request (`fs/*`, `terminal/*` and any other method) gets `-32601` from the gateway.
- **Reason:** Several phones share one agent (D-025), so the gateway must own the id space and the agent's handshake. Refusing `fs` and `terminal` keeps the agent from reading the phone or asking it to run anything.

## D-027 What the event log holds, and when it is written
- **Date:** 2026-11-06
- **Decision:** PLAN 3.5 (FR-18), from the phase 3 plan notes. The gateway writes these messages for a session to `events` in `gateway.db` (D-023). `seq` starts at 1 per session and increases by 1.
  - `update`: every agent `session/update` notification, as phones receive it.
  - `notification`: any other agent notification that names a `sessionId`.
  - `permission_request`: `session/request_permission`, under its gateway id (D-026), as phones receive it.
  - `turn_started`: a gateway event, `{"method":"_acpcode/turn_started","params":{sessionId, prompt}}`, written when a phone's `session/prompt` is forwarded and before the agent sees it. It holds the prompt's content blocks, because Bob does not echo the user's message during a turn, so other devices learn it only from this event.
  - `turn_ended`: a gateway event, `{"method":"_acpcode/turn_ended","params":{sessionId, stopReason | error}}`, written for the prompt's response. That covers an agent refusal and "agent exited", when the agent dies mid-turn.
  - Not logged: agent notifications without a `sessionId`, and responses to other requests.
  - Each event is committed before the message goes to any socket, so a phone never sees an event that is not in the log (NFR-7). If the write fails, the gateway audits `store_error` and still forwards the message.
  - Bob's replay after a `session/load` or `session/resume` is still logged as updates. Task 3.7 stops that (FR-20, T-21).
  - The wire tests read `gateway.db` read-only through `node:sqlite`, so the test suite needs Node 22.13 or later (`scripts/check.sh`, `package.json` engines).
- **Reason:** FR-18 and FR-19 replay from this log, so it must hold the user's prompt and how each turn ended, not only the agent's updates. Writing before forwarding makes "received by a phone" imply "logged". T-20 shows that this holds across a SIGKILL.

## D-028 Subscribe and replay: order, delivery and backpressure
- **Date:** 2026-11-06
- **Decision:** PLAN 3.6 (FR-19, NFR-6), from the phase 3 plan notes.
  - **Method.** `_acpcode/sessions/subscribe {sessionId, afterSeq}`. `sessionId` must be a session the gateway has recorded; otherwise `-32602` "unknown session". `afterSeq` is a non-negative JSON integer and may be left out (0); anything else gets `-32602`. An `afterSeq` at or past the head replays nothing. A subscribe notification (no id) is ignored, as other `_acpcode/*` notifications are (D-024). Subscribing starts no agent. Any authenticated identity may subscribe (SPEC 2, FR-25).
  - **Order on the socket.** First the response `{headSeq}`, then `_acpcode/event {sessionId, seq, message}` for each logged event with `afterSeq < seq ≤ headSeq`, then live events with `seq > headSeq`. `message` is the logged message exactly as stored (D-027). Each seq arrives once and in order.
  - **How.** One gateway lock covers logging an event and delivering it. A subscribe registers its listener and reads `headSeq` under that lock, so each event is either at or below the head (read by the replay) or above it (delivered live), never both and never neither. Live events that arrive during the replay wait in the subscription and are sent after it. If they exceed the socket's queue limit, the socket is closed with 1013, as for any slow phone (D-025). The replay reads the log in pages of 512 events and releases the store's one connection before it sends a page, so a slow phone never holds up the event log. It sends with backpressure: it waits while the socket's queue is over half its byte or message limit, so a long replay neither closes the phone with 1013 nor crowds out live messages. If a page cannot be read, the socket is closed with 1011, so a gap is never left open.
  - **One subscription per socket and session.** A second subscribe for the same session on the same socket replaces the first: its replay stops, and live events then come once, from the new subscription. Closing the socket drops its subscriptions. There is no unsubscribe method yet. Subscriptions do not depend on the agent: they survive an agent exit and restart.
  - **No plain copies.** A socket subscribed to a session receives that session's agent notifications and permission requests only as `_acpcode/event`, not also as plain messages. Sockets that are attached but not subscribed (the current app) still get plain messages, as before. Responses to a socket's own requests are not events and are sent as before. A subscriber answers a permission request with a plain JSON-RPC response to the gateway id inside the event's message (D-026).
  - **Store errors.** If an event cannot be logged (`store_error`, D-027), plain sockets still get the message, but subscribers do not, because it has no seq.
  - `_meta["acpcode/gateway"].extensions` is now `["projects", "sessions"]`, so the app can detect subscribe.
  - **Size.** An event wraps a message of up to `maxMessageBytes` in about 100 bytes plus the session id. An agent line within 100 bytes of the cap can therefore produce an event slightly over 16 MiB, which the app (FR-12) would refuse. Not handled yet; agent lines that size are not expected.
- **Reason:** FR-19 and T-18 need replay then live with no gap and no duplicate. Registering under the same lock that orders the writes is the simplest rule that gives both. The response comes first, matching SPEC 6.2, so a phone knows the head before the replay starts. Paging and backpressure keep NFR-6 (T-19: 10,000 events) from tripping the slow-phone close, which the 4,096-message socket queue would otherwise do. Leaving out plain copies keeps a subscribed phone from seeing each update twice.

## D-029 Load and resume guard: the gateway answers reopens of live sessions
- **Date:** 2026-11-06
- **Decision:** PLAN 3.7 (FR-20, F-12), from the phase 3 plan notes.
  - **Live sessions.** For each project agent, the gateway keeps the sessions that are open in the current process: created by `session/new`, or loaded or resumed successfully. For each one it keeps the agent's result (for `session/new`, without `sessionId`). It tracks the current mode in that result from a successful `session/set_mode` and from `current_mode_update`. A successful `session/delete` or `session/close` removes the session from the set. When the agent exits, nothing is live.
  - **Reopen of a live session.** A `session/load` or `session/resume` for a live session never reaches the agent, whether a turn runs or not. The gateway answers it with the kept result. Then it sends that socket the session's history from the event log as plain messages, as the agent would after a load: each `turn_started` prompt as `user_message_chunk` updates (one per content block), each logged agent message as it was, and a permission request only while it is still unanswered. The gateway's turn markers are not sent. Live messages follow, with no gap and no duplicate. This uses the D-028 replay path with plain messages instead of `_acpcode/event`. A socket subscribed to the session already has the events and gets only the response. Resume replays history too, because Bob 2.0.9 replays on resume as well (F-12), so the current app sees what it saw without the gateway.
  - **Reopen after a restart.** A load or resume for a session that is not live is forwarded once. Until the replay window ends, every other request for that session waits, including a second load. So the agent gets one load, and no turn runs during it. If the agent refuses, the error goes to the phone and the window ends. If it succeeds, the session is live, and the agent's replayed updates go to the requesting socket only: they are not logged and no other socket gets them. The gateway then sends the agent a read-only `session/list` as a fence. The window ends when the fence is answered, and the gateway drops that answer. This relies on the agent writing its whole replay before it answers the next request. The fake agent does; for Bob this is "verify". Requests that waited are then handled: a second load is answered from the log.
  - A load or resume sent as a notification (no id) is dropped and audited (`dropped`). New audit events: `reopen_answered` and `reload`.
  - This supersedes the D-027 note that Bob's load replay is logged.
  - **Limits.** History replayed by the gateway comes from the log only, so a session from before the gateway logged it (for example one created in Bob's CLI) shows only its newer turns when reopened while live. The kept result tracks the mode, not models or config options. During a reload window, an agent notification for that session that is not part of the replay is also kept out of the log.
- **Reason:** Bob refuses a load or resume while a turn runs, and an idle load rebuilds the session (MCP servers restart) and replays history into the log (F-12, F-19). Answering from the gateway avoids both, and the event log already holds everything Bob would replay. The fence is needed because a request sent after the load response can reach the gateway's forward path before the gateway has read the agent's replayed lines; a mutation that closed the window at the load response let replayed history into the log (T-21).

## D-030 Session index, status and read markers
- **Date:** 2026-11-06
- **Decision:** PLAN 3.8 (FR-21, FR-25), filling in the draft shape in SPEC 6.2.
  - **`_acpcode/sessions/index {projectId?}`** returns `{sessions: [{sessionId, projectId, title, status, lastActivity, headSeq, unread}]}`, newest `lastActivity` first. `headSeq` is added to the SPEC draft, so a phone can subscribe or mark read without another call. `projectId`, when given, must be a registered project; otherwise `-32602`. The index is read from the database and the gateway's own state, so it starts no agent and works after a gateway restart. It lists the sessions the gateway has recorded (created, loaded or resumed through it), not every session in Bob's store.
  - **`title`** is the last title in an agent `session_info_update` for the session (Bob sends one after the first turn), or null.
  - **`status`**, first match wins: `awaiting_approval` while a permission request for the session is open; `running` while a `session/prompt` for it is with the agent; `error` when its last turn ended with an error (the agent exited mid-turn or refused the prompt); otherwise `idle`. Only `idle` and `error` are stored; the other two come from memory, because no turn or request survives a gateway restart. A completed turn sets `idle` again.
  - **`lastActivity`** is the time of the session's last logged event, or of the last time it was recorded (new, load, resume), when that is later. ISO 8601 UTC with milliseconds.
  - **`unread`** is the number of `turn_ended` events after the identity's read marker: turns that finished and that no device of this identity has marked read. Open approvals show in `status`, not in `unread`.
  - **`_acpcode/sessions/read {sessionId, seq}`** (new method) sets the identity's marker to `seq`. It never moves back, and stops at the session's head. It returns `{lastSeenSeq}`. `seq` must be a non-negative JSON integer, and the session must be recorded; otherwise `-32602`. The marker is per identity, so every device of one identity shares it (FR-25), and other identities keep their own.
  - **Delete.** After the agent accepts `session/delete`, the gateway removes the session, its events and its read markers. A later subscribe or read for it gets "unknown session".
- **Reason:** FR-21 asks for status and unread without saying how either is defined. Counting finished turns gives the home screen one badge per thing to look at. The phone, not delivery, decides what is read, because a subscribed phone in the background receives events nobody has seen. Keeping running and awaiting status in memory means a gateway restart can never leave a stale `running`.

## D-031 The approval queue: answers, first wins, timeout and records
- **Date:** 2026-11-06
- **Decision:** PLAN 3.9 (FR-22, NFR-10), from the phase 3 plan notes. Builds on D-009, D-020 and D-026.
  - **Approvals.** Each agent `session/request_permission` becomes an approval with its gateway id `acpcode-perm-<n>` (D-026), which is also its `approvalId`. It is logged and delivered as before (D-027, D-028), and stored in the `approvals` table with the tool call, the options and the time. Ids continue after the highest one stored, so they never repeat across gateway restarts.
  - **Answers.** A phone answers with `_acpcode/approvals/answer {approvalId, optionId}` or `{approvalId, cancelled: true}`, which returns `{}`; or with a plain JSON-RPC response to the forwarded id, as the current app does. The method checks that exactly one of the two is given and that `optionId` is one of the request's options. A refused answer leaves the approval open. A plain response is forwarded to the agent as the phone sent it.
  - **First answer wins.** The first answer of any kind goes to the agent. A later method answer gets error `-32001` with the reason: "answered elsewhere", "timed out", "cancelled" or "the agent exited". A later plain response is dropped (audited `response_dropped`), and that socket gets `_acpcode/notice {approvalId, message}` with the same reason. An unknown id gets `-32602` "unknown approval".
  - **Timeout.** After `limits.approvalTimeoutSeconds` (new key; NFR-10 default 43,200 s, 12 h) with no answer, the gateway sends the first `reject_once` option, else the first `reject_always` option, else `cancelled`. It never sends an allow option (D-009). A Go unit test covers this choice, and T-23 covers it on the wire.
  - **Other closes.** When a phone sends `session/cancel`, the gateway answers that session's open approvals with `cancelled`, as ACP asks of the client. When the agent exits, its approvals close without an answer. At startup, approvals left open by a gateway that died are marked closed.
  - **Records.** Each close writes `answered_by` (`<identity>/<device>`, `timeout`, `cancel`, `agent_exit` or `gateway_restart`) and the outcome sent, and logs a gateway event `approval_answered`, `{"method":"_acpcode/approval_answered","params":{sessionId, approvalId, answeredBy, outcome}}`, so subscribers can close the request on every device. Phones that do not subscribe do not get it, like the other gateway events.
  - **`_acpcode/approvals/pending`** returns `{approvals: [{approvalId, sessionId, projectId, toolCall, options, since}]}`, oldest first. The SPEC draft's `requestId` is named `approvalId`, as in the plan notes, and `projectId` and `options` are added.
  - `extensions` is now `["projects", "sessions", "approvals"]`.
  - Not in this task: the idle stop that a pending approval holds off (D-020) is task 3.12.
- **Reason:** FR-22 and T-22 need one answer per request, and every other device must learn the request is closed. Claiming the approval in memory, under one lock, is what decides the winner. Who claimed it is kept in memory until it is stored, so a losing answer always gets the reason; the T-22 race test found that gap. The timeout choice is a fixed rule over option kinds, so no configuration can make the gateway approve.

## D-032 Idle close, idle stop, and the gateway's own load
- **Date:** 2026-11-06
- **Decision:** PLAN 3.12 (FR-24, FR-45, NFR-10), from the phase 3 plan notes and D-016 and D-020.
  - **Busy and active.** A session is busy while a turn runs in it, an approval for it is open, a socket subscribes to it (with `_acpcode/sessions/subscribe`, or through a reopen answered by the gateway, D-029), or a load for it is under way. Activity is any phone request, any agent line, or a busy session at a check. A running agent checks itself every quarter of the idle time (between 50 ms and 30 s), so a stop comes between 1 and 1.25 idle times after the last activity.
  - **Idle stop (FR-45).** When the whole project has been inactive for `limits.idleSeconds` (new key; NFR-10 default 1,800 s) and no request is pending, the gateway stops the agent: SIGTERM, then a kill after 2 s. For the podman runner that is `podman run`'s process, which passes the signal to the container; `--rm` removes it. Audit `agent_idle_stop`. The state becomes "stopping" under the lock that every forward takes, so no request reaches an agent after the decision. A request that comes meanwhile waits for the exit, then starts a new agent (D-015, D-025).
  - **Idle close (FR-24).** While the project stays up, a live session that has been inactive for the idle time is closed with `session/close {sessionId}`, if the agent's `initialize` offers `sessionCapabilities.close` (Bob 2.0.9 does; its behaviour is "verify"). The gateway drops the answer. Audit `session_idle_close`.
  - **The gateway's own load.** A `session/prompt`, `session/set_mode`, `session/set_model` or `session/set_config_option` for a session that is not live in the current agent (after a restart, an idle stop or an idle close) first makes the gateway send `session/load {sessionId, cwd: <project path>, mcpServers: []}` itself. It sends one load, with no turn running (FR-20), and the replay goes to no socket and not to the log. The request waits for the D-029 fence, then goes to the agent. If the load fails, the request goes anyway and gets the agent's error. Without this, the current app would get "Session not found" after every idle stop, because it opens a session only once per connection. Phone-chosen MCP servers are not passed; MCP is gateway-managed (phase 5).
  - The podman runner is now run end to end, against `test/fixtures/fake-podman.mjs` (T-46). That fake refuses a container name in use, as Podman does, and logs each start and exit. Real Podman is still "verify" (PLAN 4.1).
  - Not in this task: stopping a leftover `acpcode-<projectId>` container at gateway start (D-016). Today a leftover holds the name, and the start fails with "agent failed to start" until it exits.
- **Reason:** D-016 and D-020 fix when a project may stop; this records how the gateway measures it. Taking the stop decision under the forward lock removes the one race that could send a request to a dying agent; a mutation that skipped it failed T-46. The gateway's own load is what lets idle stops stay invisible to the phones.

## D-033 A crash guard around each phone message
- **Date:** 2026-11-06
- **Decision:** Each phone message is handled inside a guard that recovers a panic. Then the gateway:
  - answers that request with `-32603` "internal error", if it has an id;
  - writes an audit line `panic` with the method and the panic's Go type, never message content;
  - closes that socket with 1011 once the answer has been written (at most 1 s), so the phone reconnects.

  Other sockets and the agents are not touched. A test-only hook (`panicHook`, set only by a Go unit test) makes a chosen method panic; the wire suite cannot trigger a panic, and no config or message can.
- **Reason:** In task 3.9 a nil read in `_acpcode/approvals/answer` panicked. `net/http` recovered it, but the WebSocket handler had stopped reading, so the phone waited with no answer and no close (RESULTS 3.9). Closing instead of carrying on is the safe choice, because after a panic the socket's state is unknown. Limit: a panic while a lock is held would leave the lock held, and the guard cannot repair that.

## D-034 Git runs as a short-lived container per command, with fixed flags and environment
- **Date:** 2026-11-06
- **Decision:** PLAN 3.13 (FR-28, NFR-8, D-008). The runner interface gains `exec`. The gateway builds every git command; the client supplies only values that later tasks validate (a project, a path from the last status).
  - **Podman runner:** `podman run --rm -i --name acpcode-git-<projectId>-<random> --pull=never --init --network=none`, the project folder and the project home mounted at their host paths, `--entrypoint git`, the project image. It does not use the agent's container, so git needs no running agent and cannot take the agent's name, which is the project lock (D-015). Cost: about 1 s per call on a Mac Podman VM (verify against T-30).
  - **Host runner** (tests and development only): the same command as the gateway user in the project folder.
  - **Flags:** `--no-pager --no-optional-locks -c core.fsmonitor=false -c core.hooksPath=/dev/null -c safe.directory=<project path>`. `safe.directory` names only the project folder: it belongs to the owner, not to the container user, and git refuses it otherwise. Diff commands add `--no-ext-diff --no-textconv` (3.14).
  - **Environment, whole:** `PATH`, `HOME` (the project home), `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_TERMINAL_PROMPT=0`, `LC_ALL=C`, plus variables the gateway builds (`GIT_INDEX_FILE`). Nothing from the gateway's environment.
  - **Limits:** 5 s timeout (the process group is killed, and a podman container is removed by name), 2 MiB output cap (past it the output is cut, the process is killed, `truncated` is set), 64 KiB of stderr kept in memory and never put in an error message or the audit log.
- **Reason:** A repository can run programs through config (F-20, T-26). Fixed flags and an empty environment stop the known ones. The container keeps any that remain away from the host (T-27), and no network stops one from sending data out. A separate container per call is simpler than exec into the agent's container, which may be stopped (FR-45) or mid-stop.

## D-035 Git methods: shapes, the path allow-list and the deny-list
- **Date:** 2026-11-06
- **Decision:** PLAN 3.14 (FR-27, FR-29, FR-30), filling in the SPEC 6.2 draft. All three take `projectId` (unknown: `-32602`) and run through D-034's runner. A git failure is `-32000` "git timeout", "not a git repository" or "git failed"; git's own text is never sent. `extensions` now has `"git"`.
  - **`_acpcode/git/status`**: `{branch (null when detached), upstream (null), ahead, behind, files: [{path, status, staged, added, removed}], hash, truncated}`. `status` is `modified`, `added`, `deleted`, `renamed`, `copied`, `type_changed`, `untracked` or `conflicted`. Untracked files are listed one by one (`--untracked-files=all`). `added` and `removed` are the line counts of the unstaged plus staged change, and null for untracked and binary files. `hash` is the SHA-256 of git's status output, the value `git/changed` will carry. It runs three git commands at once: status and two `--numstat` runs.
  - **Allow-list (FR-29).** The paths from the last status of a project, in memory, are the only paths a diff accepts: a path not in it, or any path before a status was run, gets `-32602`. A rename allows both names. The path goes after `--` and as a `:(literal)` pathspec, so a name like `-x` or `*.c` means only itself. `git/diff` with no `path` is the whole tree and needs no list.
  - **`_acpcode/git/diff {projectId, path?, staged?}`** returns `{diff, truncated, hidden}`. `staged: true` is `--cached`; an untracked file is shown as a new file through `diff --no-index`. Always `--no-ext-diff --no-textconv --no-color`; output cut at 2 MiB sets `truncated`. `fromTree` and `toTree` come with 3.15.
  - **Deny-list (FR-30):** `.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.p8`, `id_rsa*`, `*secret*`, `.npmrc`, `.netrc`, matched case-insensitively against every path component. For a listed path the diff holds one line, `secret file changed: <path> (content hidden)`, and `hidden` has the name; git never produces its content. The whole-tree diff excludes the list in git and appends those lines for the changed files in the last status. Additions per project are not built yet.
  - **`_acpcode/git/log {projectId, limit?, cursor?}`**: `{commits: [{hash, shortHash, author, date, subject}], nextCursor?}`, newest first, `limit` 1 to 200 (default 50), `cursor` an opaque offset. Author names are sent; emails are not. An empty repository gives no commits.
  - Git methods are answered in their own goroutine, with a recover that answers `-32603` (D-033's guard only covers the read loop).
- **Reason:** A phone must never choose what git reads (F-20, FR-29), and a secret must never leave the gateway because it changed (FR-30). Using the last status as the only source of paths makes the first rule structural. Excluding the deny-list in git, rather than cutting the text afterwards, means the content is never read into the gateway's memory.

## D-036 Turn snapshots: trees made without `git add`, in a store of the gateway's own
- **Date:** 2026-11-06
- **Decision:** PLAN 3.15 (FR-27), from the plan notes, with these details.
  - **When.** The start snapshot is taken after the turn's `turn_started` is logged and before the prompt goes to the agent, so the agent cannot change files first. It may delay the prompt by up to 20 s; on failure the turn goes on with no diff and the audit has `snapshot_failed`. The end snapshot is taken in the background after `turn_ended` is sent (30 s limit); `git/turnDiff` waits for it. Turns are numbered from 1 per session by counting `turn_started` events. Trees are stored in a new table `snapshots (session_id, turn, start_tree, end_tree)`, schema version 2; a version 1 database is migrated in place.
  - **How.** `ls-files -s -z` (tracked), `ls-files -z --others --exclude-standard` and `ls-files -z --deleted` give the paths; the gateway looks at each path's type itself with `lstat` and keeps only regular files, with mode 100755 if any execute bit is set, else 100644. `hash-object --no-filters -w --stdin-paths` hashes them; `update-index -z --index-info` builds a temporary index; `write-tree` writes the tree. No clean filter, smudge filter or `.gitattributes` program can run. Symlinks are left out, because `hash-object` would hash the file a link points to; pipes are left out, because hashing one would block; submodules are left out; paths with a newline are left out (`--stdin-paths` reads lines).
  - **Where objects go.** `GIT_OBJECT_DIRECTORY=<project home>/snapshots/objects` with the repository's own `objects` as `GIT_ALTERNATE_OBJECT_DIRECTORIES`. The repository's index, refs and objects are not touched. The temporary index is deleted after use.
  - **`_acpcode/git/turnDiff {sessionId, turn}`** returns `{diff, truncated, hidden, fromTree, toTree}`; errors are `-32602` for a bad session or turn, and `-32000` "no snapshot for this turn" or "turn is still running". The diff uses `--no-ext-diff --no-textconv` and the same deny-list as D-035: secret files are named in `hidden` and in stub lines, never shown.
  - **`_acpcode/git/diff`** now also takes `fromTree` and `toTree` (both, 40 or 64 hex digits). A `path` in that mode must be one of the files that differ between the trees.
  - **Limits.** A change made by anyone in the seconds after a turn ends counts in that turn. Two sessions that run in one project at once see each other's changes. Every file is hashed at each snapshot, so cost grows with the project. Inside Podman the snapshot folder must be writable by the container user (see RESULTS 3.15).
- **Reason:** `git add` runs clean filters from `.gitattributes`, which a hostile repository controls (F-20, T-27). Hashing with `--no-filters` removes that path completely, so the marker appears nowhere, which is stronger than the test asks. A separate object store keeps a read-only feature from writing into the user's repository.

## D-037 git/changed: a stat poll while a socket watches, notified by status hash
- **Date:** 2026-11-06
- **Decision:** PLAN 3.16 (FR-27, NFR-9). This replaces the plan note's `fs.watch`, which is a Node API.
  - **Who is told.** A socket that has called `_acpcode/git/status` for a project gets `_acpcode/git/changed {projectId, hash}` for it, until it closes. There is no subscribe method. One watch serves all sockets of a project; it starts with the first and stops when none is left (audit `git_watch_start`, `git_watch_stop`). With no watcher the gateway looks at nothing.
  - **How it looks.** Every 500 ms it walks the project folder with `lstat` and hashes each file's name, size, modification time and mode (folders are left out). It skips `.git` except `HEAD`, `index`, `packed-refs`, `MERGE_HEAD` and `refs/`, and folders named `node_modules`, `.venv`, `venv`, `__pycache__`, `target`, `.gradle`, `Pods`, `.build`, `DerivedData`, `.next` or `.cache`. The walk stops at 200,000 files. No new dependency.
  - **Debounce.** A change in the fingerprint only marks the project dirty. After the first interval with no further change (500 ms or more of quiet) the gateway runs git status. It sends a notification only if the status hash differs from the last one sent, so a change to an ignored file sends nothing. At most one check runs per 500 ms tick, so at most 2 notifications a second (NFR-9). Each check also refreshes the diff path allow-list.
  - **The status hash** now covers git's status text, both line-count outputs, and the size and modification time of every listed file, so any further edit to a listed file changes it, even one that keeps the status and counts. A `touch` changes it too.
- **Reason:** An OS file-event library (fsnotify) would be a third dependency, with a kqueue file descriptor per file on macOS and a watch per folder on Linux, and it still needs a skip list for heavy folders. A stat walk costs about 10 ms for 10,000 files on the host, runs only while someone watches, and behaves the same on both platforms. The price is up to a second of latency and no view into skipped folders, which `git/status` still sees. If that latency or cost matters, switching to inotify later changes only `watch.go`.

## D-038 Push payloads: a pure builder with no free text
- **Date:** 2026-11-06
- **Decision:** PLAN 3.10 (FR-23, NFR-11). `internal/push.Build(event, projectName, sessionID)` returns an APNs JSON payload: `aps.alert.title` is the project name, `aps.alert.body` is a fixed text per event (`Turn finished`, `Approval needed`, `Session failed`), `aps.sound` is `default`, `aps.thread-id` and the custom key `sessionId` are the session id, and the custom key `event` is `turn_ended`, `approval_needed` or `session_failed`. It has no parameter for a prompt, a session title or tool output. The name has control and format characters removed, is cut on a character boundary with an ellipsis until the whole payload is at most 256 bytes, and falls back to `ACPCode` when empty. An unknown event, an empty or non-UTF-8 session id, or one too long to fit is an error. Nothing sends it yet; the token store, the registration method and APNs delivery are 3.11.
- **Reason:** The payload goes through Apple's servers and shows on a lock screen, so it must never hold content (NFR-11). Leaving out a text parameter makes that true by construction, not by a check. The project name is the one piece of the owner's data it shows, as the requirement says.

## D-039 App on a gateway: detect it, list from it, open by subscribing
- **Date:** 2026-11-06
- **Decision:** PLAN 3.17 and 3.18, as planned (the 3D plan, approved 2026-11-06), with one change.
  - **Detection.** The app reads `_meta["acpcode/gateway"]` from `initialize` (version, extensions). Everything gateway-specific is behind it; a server without it, and Codex servers, behave as before.
  - **Home.** For a gateway with `projects` and `sessions`, the session list is the gateway's: sections per project from `_acpcode/projects/list` and `_acpcode/sessions/index`, a status badge, an unread count, and a project picker for a new session.
  - **Open.** A gateway session is opened with `_acpcode/sessions/subscribe`, never `session/load` or `session/resume` (FR-20). The first open in a run clears the chat and replays from `afterSeq` 0; later opens and a resubscribe after a gap or a reconnect continue from the last event applied. Events are applied once and in order; events of a session that is not on screen are not applied, and opening it subscribes again.
  - **Changed from the plan:** the last event applied is held in memory only. The plan stored it per session in Core Data. A stored seq can run ahead of the saved chat, which would lose events after a crash; replaying from 0 on a cold start cannot, and costs under a second for 10,000 events. No data model version was added.
  - **Removed:** the `X-Client-Id` header and everything behind it (PLAN 3.18, F-3). Another ACP server that relied on it for `--persist` reattach no longer gets a reattach from this app.
  - **Echo.** The gateway sends this device's own prompt back as `turn_started`. The app notes the text it sent and skips that one event, so the message is not shown twice.
- **Reason:** The gateway already keeps the log and answers a reopen itself (D-029), so the app only needs to subscribe. Reusing the existing update path keeps rendering, parsing and storage as they were.

## D-040 Approvals in the app: inbox, banner, and answers through the gateway method
- **Date:** 2026-11-06
- **Decision:** PLAN 3.19 (FR-22, D-031).
  - **Inbox.** For a gateway server the app lists the gateway's open approvals (`_acpcode/approvals/pending`) in a sheet opened from a banner at the top of the home. Each card shows the tool title, the command when the tool call carries one, the project and session, the age, and one button per option the agent offered, coloured by kind (allow green, reject red), plus "Cancel request" (`cancelled: true`).
  - **Answers.** Both the inbox and the in-session card answer with `_acpcode/approvals/answer`. A `-32001` answer ("answered elsewhere", "timed out", "cancelled", "the agent exited") removes the approval and says why; any other failure keeps it, so the person can try again. An answer on its way blocks a second tap on the same approval.
  - **Never automatic.** Nothing in the app answers a request: not on arrival, not on refresh, not on a timer. Only a tap sends an answer (D-009).
  - **Freshness.** The gateway sends events only for sessions a socket subscribed to, and the app applies them only for the session on screen. So the inbox refreshes on open, on pull, on a permission or answered event for the open session, and every 15 s while the home is shown. Push (3.20 and 3C) will shorten that.
  - A server that is not the gateway keeps the plain response, unchanged.
- **Reason:** A person must see every waiting request wherever it started (FR-22, FR-25), and must be told when another device was first. Answering through the method, not a plain response, gives the app an error it can show; the plain response would be dropped by the gateway with the notice going to a socket that may not be looking.

## D-041 Deep link and push registration in the app: a link only navigates; the token stays on the device
- **Date:** 2026-11-06
- **Decision:** PLAN 3.20 (FR-23, FR-26), as far as it can go without an APNs key, an Apple account or a device.
  - **Link.** `acpcode://session/<serverId>/<sessionId>`. The parser accepts only scheme `acpcode`, host `session`, no user, password or port, exactly two path parts, a UUID server id and a session id of at most 200 characters with no slash or control character. Anything else is `invalid`.
  - **What a link does.** It selects the server it names and opens the session in the list. It never sends a prompt, answers or cancels an approval, creates a session or changes a setting. A server this device does not have gives a short notice and changes nothing. A session the gateway does not know shows the open session's own error.
  - **Notification tap.** The payload carries the session id only (D-038), so the tap opens that session on the selected server.
  - **Permission and token.** The app asks for notification permission only when the person taps "Allow notifications" in Settings. At launch it reads the status and, if allowed, asks Apple for a token again. The token is held in memory as hex and is not stored or sent.
  - **Not built (BLOCKED, RESULTS):** `_acpcode/push/register` on the gateway (no method exists and none is added without approval), the `aps-environment` entitlement and Push capability (Apple account and signing), the APNs `.p8` key and delivery (3.11), and any check on a device.
- **Reason:** a link comes from outside the app, so it may only change what is on screen (D-009). A token sent to a server needs a gateway method and a decision on how the gateway stores it; that is the owner's call.

## D-050 A project can add to the secret deny-list at creation, never remove from it
- **Date:** 2026-11-06
- **Decision:** FR-30, the "Additions per project" left open in D-035.
  - **Input.** `_acpcode/projects/create` takes an optional `denyPaths`: a list of at most 32 globs, each 1 to 100 characters. A bad entry or a bad type is `-32602` naming `denyPaths`, and nothing is registered. Duplicates (case-insensitive) are dropped. There is no way to set it later; an additive update method is not built (it would be a new method and a new D-n).
  - **Allowed entries.** ASCII letters, digits, space and `. _ - / *` only. Refused: an absolute path, an empty, `.` or `..` component (so a trailing or doubled `/`), `**`, `?`, `[ ]`, `\`, `:`, `!`, control characters, anything non-ASCII, and a leading or trailing space. Reason for so small a set: Go's `path.Match` decides which names the gateway reports as hidden, and git's pathspec glob decides which content git leaves out of a whole-tree diff. On this set the two agree (`*` never crosses `/`, no byte-versus-character difference, no negation, no escape). A looser set could make the gateway call a file hidden while git still printed its content.
  - **Meaning.** An entry with no `/` is matched, case-insensitively, against every path component, as the built-in list is (`*.db` hides `a/b/Data.DB`). An entry with a `/` is anchored at the project root and matched against the same number of leading components, so `config/prod.yml` hides that file only, and `vault/*` hides everything below `vault/`.
  - **Where it applies.** Exactly where the built-in list does: `git/diff` with a path (the stub line replaces the diff), the whole-tree and staged diffs (git excludes the paths; the changed files are named in `hidden` and in stub lines), `git/diff` with `fromTree` and `toTree`, and `git/turnDiff`. The effective list is the built-ins plus the project's: `isSecretFor` tests the built-ins first and `secretExcludesFor` starts from them, so no input removes one. A refusal of `!.env` or an empty entry is the only "removal" a client can attempt.
  - **Storage.** Schema version 3: `ALTER TABLE projects ADD COLUMN deny_paths TEXT` (a JSON array, NULL when none). A version 1 or 2 database is migrated in place and keeps its projects, with no additions. `projects/create` and `projects/list` return `denyPaths` only when it is not empty, so old clients and tests see no change.
  - **Not covered.** File names still appear in `git/status` (they always did); the hidden list is about content. The watcher's change fingerprint and status hash include a hidden file's size and time, as for built-ins.
- **Reason:** FR-30 and the phase 3 notes say a project can add to the list and never remove from it. Making that structural (built-ins always tested first, the input type cannot express a removal) is stronger than a check on the input.

## D-051 The container user maps to the gateway user: `--userns=keep-id`, no open folder modes
- **Date:** 2026-11-06
- **Decision:** Closes the open item in RESULTS 3.15 (and the "uid mapping" gap in 3.13). Under rootless Podman the user who runs `podman` is root inside the container by default, and the image's user (uid 10001, `deploy/bob-project.Containerfile`) is a sub-uid that owns nothing on the host. So that user could not write the project home (agent `HOME`, mode 0700), the snapshot folder (0700) or the project folder.
  - **Flags.** Every podman run the gateway builds (the agent and the git commands) now has `--userns=keep-id:uid=U,gid=G --user U:G`. This maps the gateway's own uid and gid to U and G inside the container, so the container user owns what the gateway user owns, and files it writes belong to the gateway user on the host. U and G default to 10001 (`config.DefaultContainerID`); `runner.containerUid` and `runner.containerGid` (optional, 1 to 65535, 0 refused because it would be root) set them for an image with another user.
  - **Modes.** Nothing is loosened. The gateway keeps creating the home, the snapshot folders and the trust file as 0700 and 0600. No world-writable folder is needed, so no other host user can read a project's secrets or the snapshot objects. The Go snapshot test no longer pre-creates the folders as 0777.
  - **Verified on this Mac only** (Podman 5.6.2, machine `podman-machine-default`, libkrun): the container user (uid 10001) writes 0700 folders for the home, the snapshot objects and the project; the files appear on the host owned by the gateway user (501); the same run without the flags gets "Permission denied"; the snapshot under a required clean filter works with 0700 folders.
  - **NOT VERIFIED, needs a Linux host:** the `keep-id:uid=,gid=` option on the Linux Podman version in use (Podman 5.6.2 here accepts it; the option needs a Podman new enough to have it, verify the minimum); a gateway that runs as a service user with sub-uid ranges in `/etc/subuid`; SELinux (a labelled volume may need `:z` or a label option, not added); Docker (no `keep-id`; not a supported runner); the idle stop and agent start with these flags on Linux (only the git and exec path was run live here, not a full Bob agent).
  - **Not done:** `--userns=keep-id` costs start-up time in some Podman versions because it builds a user-namespace mapping per run. Not measured; T-47 on the Linux host decides.
- **Reason:** The alternatives were worse. A 0777 snapshot folder lets any local user read or plant objects. A per-project `chown` needs root. `--userns=keep-id` is Podman's option for making a bind mount owned by the caller appear owned by the container user (podman-run man page; the `uid=`/`gid=` suboptions: verify the version that added them), and the live test shows it works with the modes the gateway already uses.

## D-060 Agent images: parse in ACPClient, decode only in the app, never fetch
- **Date:** 2026-11-06
- **Decision:** PLAN 5.1 and 5.2 (FR-37, NFR-13).
  - **Parsing.** `ACPSessionUpdateParser.mediaBlocks(from:)` (new file `ContentBlockParsing.swift`) finds `image`, `resource` and `resource_link` blocks in an update's `content`: a single block, an array, or `{"type":"content","content":{...}}` wrappers (tool-call content), at most 3 levels deep and 64 items. `ACPSessionUpdateHandler` emits them as a new `ACPSessionUpdateEvent.media` after the text or tool-call event, for `agent_message_chunk`, `tool_call` and `tool_call_update`. The parser keeps the base64 text and decodes nothing. Codex: the app-server client has image inputs only (prompt side) and no inbound image item, so no Codex change was made; nothing is shared between the two paths.
  - **Decode.** `ACPCode/Fork/ForkMedia.swift`. Checks in order: MIME allow-list (png, jpeg, gif, webp, heic, heif; SVG and all else refused); base64 length for at most 20 MiB decoded (NFR-13); base64 decode; ImageIO header read: the sniffed type must be allowed and match the declared MIME; pixel size read without decoding, refusing over 100 million pixels or 20,000 px on a side (decompression bomb); then `CGImageSourceCreateThumbnailAtIndex` with a 2048 px cap on the longest side (NFR-13 allows 4096; 2048 keeps the bitmap near 16 MB). Only the downsampled bitmap is kept. A refusal shows a visible placeholder row with the reason.
  - **resource_link.** Shown as a non-loading row (title, URI as plain text, MIME and size). The app never fetches it; signed file URLs are task 5.3. A `resource` that is not an image blob shows a placeholder.
  - **Chat hook.** `AssistantSegment` gets a transient `media` field (kind `message`, `text` holds a fallback such as `[image]`). It is not persisted, so a restored chat shows the fallback text. `ChatEntry.Kind.media` and `ForkMediaRowView` render it.
  - **Known limit.** Decoding runs on the main actor at ingest. It is bounded by the 20 MiB and 100 MP limits (50 MP PNG: about 0.5 s in the simulator test, RESULTS). Moving it off the main actor is a later change.
- **Reason:** F-9: ACP Code dropped these blocks. Agent images are untrusted input, so each limit refuses before the next, more expensive step.


## D-042 Git in the app: lazy chips, read-only sheets, turn number from the chat
- **Date:** 2026-11-06
- **Decision:** PLAN 3.21 (FR-31, D-035, D-036, D-037). Shown only when the gateway's `initialize` lists the `git` extension.
  - **Branch chip.** In a project's header on the gateway home and in the session toolbar: branch (or "detached"), ahead and behind, and a dot when the working tree has changes. A chip calls `_acpcode/git/status` once when it first appears, and again only on `_acpcode/git/changed` with a hash different from the one held, after a reconnect (the gateway forgets which sockets watch), and when the Git tab is opened or refreshed. There is no timer, because every status starts a git container (D-034) and the first call also starts the gateway's watch for the project (D-037). The chip keeps the last status when a later refresh fails; a project that is not a repository shows no chip on the home.
  - **Git tab.** A sheet with Changes and History. Changes lists each file with its status letter, a staged flag and line counts; a tap loads `git/diff` for that path. The app sends a path only if it is in the last status it holds (the gateway enforces this too, FR-29). For a staged file the diff view offers Unstaged and Staged, and starts on Staged. History pages with the cursor, 50 at a time, and drops a commit it already shows. Secret files (`hidden`) show "Content hidden" and no lines. States: loading, error with retry, not a repository, truncated, no changes.
  - **Turn diff.** A "Turn diff" button in the file-change row calls `_acpcode/git/turnDiff`. The turn number of a message is the count of user messages up to it (the gateway counts `turn_started` events from 1, D-036). This holds when the chat was built by replaying the session from the start, as the app does on a gateway (D-039). It is wrong if the chat holds local-only user messages or lacks early history; the sheet title shows the turn number so a person can see which turn was asked for. "No snapshot for this turn" and "turn is still running" have their own states.
  - **Not done:** no write action of any kind (SPEC 2). The app has no git command, and no code path starts a git call except a status refresh and the taps above.
- **Reason:** Polling would start a container per project every few seconds. The change notification already exists. Deriving the turn from the chat needs no gateway change; the cost is the stated assumption.

## D-052 Push token registration: one token per identity and device, stored by the gateway, no delivery
- **Date:** 2026-11-07
- **Decision:** The first half of PLAN 3.11, which needs no Apple credentials. Approved by the owner on 2026-11-07 ("lets do the build without apple creds").
  - **Methods.** `_acpcode/push/register {deviceToken, environment}` returns `{}`. `deviceToken` is 64 to 200 hex digits (APNs tokens are 32 bytes today; the range leaves room), stored in lowercase. `environment` is `sandbox` or `production` and is required, because a token only works against the APNs host of its own environment. `_acpcode/push/unregister` returns `{}` and is not an error when there is no token. A bad value is `-32602` naming the field and stores nothing.
  - **Who.** The token is keyed by the authenticated identity and device (the token config's `identity` and `id`), never by anything the phone sends. A device can set and remove only its own. A second register replaces the first.
  - **Storage.** Schema version 4: table `push_tokens (identity, device, token, environment, updated)`, primary key `(identity, device)`. A version 1, 2 or 3 database is migrated in place. `Store.PushTokens(identity)` exists for delivery to read; nothing reads it yet.
  - **Secrecy.** The token is not returned, not logged and not put in the audit log. The audit has `push_registered` and `push_unregistered` with identity and device only.
  - **Extension.** `extensions` is now `["projects","sessions","approvals","git","push"]`. The app sends a token only to a server whose `initialize` lists `push`, and only while notification permission is on and a token is held.
  - **App.** `GatewayClient.registerPush` and `unregisterPush`; `PushGatewaySync` decides whether to send; the app sends when the token arrives and when a gateway connects. `environment` is `sandbox` in Debug builds and `production` otherwise. That is a guess from the build configuration (a development-signed Release build would be wrong); the device test checks it.
  - **Not built (BLOCKED):** delivery to APNs (3.11 second half): JWT signing with the `.p8` key, HTTP/2 to `api.sandbox.push.apple.com` or `api.push.apple.com`, removing a token that APNs reports as invalid, retry. The `aps-environment` entitlement and Push capability. Steps are in `docs/PUSH-TESTING.md`.
  - **Unregister on switch-off** is not wired in the app: turning notifications off in iOS Settings leaves the gateway holding a token that APNs will later reject. Delivery must delete a token on `BadDeviceToken` or `Unregistered`.
- **Reason:** The owner asked for everything that can be built and tested without Apple. Registration is a plain stored value and can be tested end to end on the wire. Keying by the authenticated device keeps one device from changing another's token.

## D-065 A project's own skip list for the git watcher (`watchSkip`)
- **Date:** 2026-11-07
- **Decision:** Extends D-037, which fixed the watcher's folders to a built-in list. FR-27, NFR-9.
  - **Input.** `_acpcode/projects/create` takes an optional `watchSkip`: at most 32 entries, each 1 to 100 characters of ASCII letters, digits, space and `. _ - /`. No `*` (so no glob), no `..`, `.` or empty component, no leading or trailing `/`, no leading or trailing space, no absolute path. A bad entry or a bad type is `-32602` naming `watchSkip`, and nothing is registered. Duplicates (case-insensitive) are dropped. The check is `validatePathList`, shared with `denyPaths` (D-050) with globs off.
  - **Meaning.** A bare name skips a folder of that name at any depth, as the built-in names do. An entry with a `/` skips only the folder at that path from the project root. Matching is exact.
  - **Only adds.** The skipped folders are the built-in names plus the project's entries. No input removes a built-in.
  - **Effect.** The stat poll does not walk a skipped folder, so a change inside it starts no check and sends no `git/changed`. `git/status` still lists those files, and the diff paths are unchanged. The watcher reads the project again on each tick, so `addWatchSkip` (D-066) applies to a running watch.
  - **Root.** The project folder itself is never skipped. Before this change, a project whose folder was called `target` or `Pods` had its whole watch skipped, because the built-in name check also ran on the root.
  - **Baseline.** A new watch now starts from the folder fingerprint taken before its `git/status` runs (`watchBaseline`), instead of running one check on its first tick. The first tick used to run git status unconditionally, and git status lists untracked files in skipped folders, so a skipped change made in the first second after a status changed the hash and sent one notification. A change after the baseline is seen by the fingerprint; a change before it is already in the status. Cost: one extra walk on the first `git/status` of a project that has no watch. Not measured on a 200,000-file folder.
  - **Storage.** Schema version 5 (D-067).
- **Reason:** A project can have a large folder the built-in list does not know (generated data, a cache). Exact names and root-anchored paths are the smallest rule that covers it, and the same validator as the secret list keeps the input rules in one place.

## D-066 Additive updates: `addDenyPaths` and `addWatchSkip`
- **Date:** 2026-11-07
- **Decision:** Builds the additive update that D-050 deferred. A project can get entries after it is created.
  - **Methods.** `_acpcode/projects/addDenyPaths {projectId, denyPaths}` and `_acpcode/projects/addWatchSkip {projectId, watchSkip}`, each returning `{project}`. Both are answered by the gateway (D-024) and start no agent.
  - **Refusals (`-32602`, nothing changed).** A missing `projectId`. A missing list, or a list that is not a JSON array of strings (`null` is refused, not read as empty). An unknown project: "unknown project". Any entry that fails the create rules for that list: the whole request is refused. A merged total over 32 entries: refused whole, with "holds at most 32 entries". The built-ins are not counted.
  - **Merge.** Case-insensitive, the spelling already stored is kept, duplicates are dropped, new entries are appended in the order sent. An empty list is accepted and changes nothing.
  - **Never removes.** The input type cannot express a removal. Built-ins are not in the stored list, so they cannot be removed by any request: the effective list is still built-ins first (`isSecretFor`, `secretExcludesFor`, D-050).
  - **Takes effect at once.** There is no cache of the effective list. `git/status`, `git/diff`, `git/log`, `turnDiff` and the watcher (each tick) read the project from the database, so the next call after the response uses the new list.
  - **Atomic.** The read, merge and write run in one transaction (D-067), so two adds at once cannot lose each other's entries.
  - **Audit.** `project_updated` with the project id. The entries are not logged.
  - **Not built.** Removing an entry (by design), and renaming or moving a project. An entry that is wrong has to be removed by editing the registry, which is a change for the owner and a new D-n entry if it is ever needed.
- **Reason:** A project registered before a secret pattern or a heavy folder was known could not get one without a new registration, which needs a new path. Making the update a merge with a cap, and making removal impossible in the input type, is the same argument as D-050: a client cannot weaken the list it adds to.

## D-067 Schema version 5, and one transaction for a project's lists
- **Date:** 2026-11-07
- **Decision:** Storage for D-065 and D-066.
  - **Schema version 5:** `ALTER TABLE projects ADD COLUMN watch_skip TEXT`, a JSON array, NULL when none. A version 1 to 4 database is migrated in place and keeps its projects, with no skip list. The migration tests that rebuild an old shape (versions 1, 2 and 3) now also drop `watch_skip`, as the version 4 change did for `push_tokens`. The schema 4 migration test is in `store/store_watch_test.go`.
  - **Reads.** Every project read uses one column list and one scanner (`projectColumns`, `scanProject`), so both lists are read the same way everywhere. `denyPaths` reads did not change.
  - **Update.** `Store.UpdateProjectLists(ctx, id, fn)` runs the read, the change by `fn`, and the write in one transaction. The store has one connection and `BEGIN IMMEDIATE`, so two updates run one after another. If `fn` fails, nothing is written. An unknown id returns nil without calling `fn`.
  - **No new table.**
- **Reason:** The additive methods read a list, merge and write it back. Without one transaction, two requests could each read the same list and the second write would drop the first's entries. The store already serialises writes, so the transaction costs nothing extra.

## D-053 APNs delivery: token auth with the standard library, a bounded queue, and one cleanup and retry rule
- **Date:** 2026-11-07
- **Decision:** The second half of PLAN 3.11, built without an Apple account. Supersedes nothing; it completes D-052's "not built" list except the entitlement, the device test and the real key.
  - **Auth.** `internal/push` signs an ES256 provider token (`BuildJWT`): header `{alg: "ES256", kid: <keyId>}`, claims `{iss: <teamId>, iat: <unix time>}`, the signature in raw 64-byte r||s form (RFC 7518 section 3.4). It uses only `crypto/ecdsa`, `crypto/x509` and `crypto/sha256`, so no dependency is added. The key is a PKCS#8 PEM P-256 `.p8`. The token is cached and rebuilt once it is 50 minutes old (`RefreshAfter`), inside the 20 to 60 minute window that PUSH-TESTING Part E gives from Apple's APNs provider documentation. That page was not re-read in this session: verify the window before the key is used.
  - **Transport.** `POST <base>/3/device/<token>` over HTTP/2 with `net/http` (`ForceAttemptHTTP2`, TLS 1.2 minimum, 15 s timeout), headers `authorization: bearer <jwt>`, `apns-topic`, `apns-push-type: alert`, `apns-priority: 10`, body from `push.Build` (D-038). The host is `sandbox` or `production` by the token's own `environment` (D-052). Defaults `https://api.sandbox.push.apple.com` and `https://api.push.apple.com`, overridable in the config.
  - **Answers (`push.Decide`, the whole policy).** 200 is sent. 410, or reason `Unregistered`, `BadDeviceToken` or `DeviceTokenNotForTopic`, deletes that token, but only while the stored token is still the one that was sent (`DeletePushTokenIfEqual`), so a stale answer cannot remove a fresh registration. 403 `ExpiredProviderToken` rebuilds the JWT and sends once more; a second such answer is a failure. 429 and 5xx are retried at most two times, after 500 ms and then 1 s. Anything else is `push_failed` with APNs' status and reason. A transport error is `push_failed` with reason `transport`; its error text is never kept, because it contains the URL and so the device token.
  - **Queue.** The agent path only enqueues, with a non-blocking send to a channel of 64 jobs. A full queue drops the push and audits `push_dropped`. One worker goroutine sends, with a context that `Shutdown` cancels. The server lock is never held during a send, and the event log's lock is held only to read one session's subscribers.
  - **Key and config.** `push` is optional; without it nothing is queued and no request is made (SPEC 6.3). The key file is refused at startup, and by dry run, when it is readable by group or others, is not a regular file, or does not parse as a P-256 PKCS#8 key. Errors name the file and the problem, never the key bytes (NFR-14). See D-055 for the config keys.
  - **Audit.** `push_sent` (identity, device, project, status, event), `push_failed` (status, reason), `push_token_removed` (status, reason), `push_dropped` (event), `push_enabled` at startup. None has a token, a key, a JWT or a payload.
  - **Tests.** The wire suite runs a fake APNs server on HTTP/2 over TLS in `test/apns-fake.mjs`: a throwaway P-256 key and certificate made at run time (Node's OpenSSL for the key; the certificate by `openssl req`, since LibreSSL's EC certificates use explicit curve parameters that Go rejects). The test checks the path, headers, topic, a provider token whose signature verifies against the public key, the payload size and content, the removal rules, the retry counts and the JWT refresh. Go unit tests cover the JWT, the key-file rules, `Decide` and the retry and refresh loop.
  - **Not verified:** Apple's live behaviour (the fake answers what Apple's documentation lists; the real answers are a device test, PUSH-TESTING Part E); whether Apple accepts a token from this key until a real `.p8` is used; the real key's permission handling on the host (verify with `ls -l` on the host).
- **Reason:** Standard library JWT and HTTP/2 keep the gateway at two dependencies (D-021, D-023). A bounded queue keeps a slow Apple from ever slowing a turn (NFR-1 and the agent path). One answer table makes the cleanup rule testable without a device.

## D-054 Push triggers, foreground suppression and the fan-out rule
- **Date:** 2026-11-07
- **Decision:** FR-23, PLAN 3.11.
  - **Events.** A turn that ends cleanly sends `turn_ended` ("Turn finished"). A turn that ends with an error sends `session_failed` ("Session failed") instead; that covers the agent exiting mid-turn and a refused prompt. A `session/request_permission` sends `approval_needed` ("Approval needed"). Each push is queued once per event, at the point the event is logged. A session id is required, so an approval with no session sends nothing.
  - **Who gets it.** Every stored token, from every identity. The gateway has one owner and every device of one identity sees the same projects (FR-25), so each device of the gateway is a target. The payload carries the project name, the session id and the event, nothing else (D-038).
  - **Foreground suppression.** A device whose socket is subscribed to that session (`_acpcode/sessions/subscribe`, D-028) at the moment of sending gets no push. The check is per device: the same identity and device id. Another device of the same identity, and a subscription to another session, do not suppress it. A plain attached socket (no subscription) does not suppress either, so the rule is "the app is showing this session", not "a socket is open".
  - **Ordering.** The worker reads the subscribers when it sends, not when the event is logged, so a phone that subscribes after the event is logged still counts as foreground.
  - **Not done.** No retry of a push that was dropped from the queue; no collapse of pushes for one session (APNs `apns-collapse-id` is unset, so each event is kept by Apple up to its limit, as PUSH-TESTING Part F says).
- **Reason:** The owner's test is that the phone is told when it is away and not when it is looking (PUSH-TESTING Part E, steps 3 and 6). Checking at send time, not at log time, is the only way the rule holds when a phone reconnects during a turn.

## D-055 Push config: paths and ids only, a key-file rule, and a test-only trust file
- **Date:** 2026-11-07
- **Decision:** SPEC 6.3 gains one optional block, `push`. Its keys are `keyFile` (absolute path to the `.p8`), `keyId` (10 characters), `teamId` (10 characters), `topic` (the app's bundle id), and the optional `sandboxURL` and `productionURL` (https URLs with a host and no path, query or user). The config holds no key material and no secret. Unknown keys are refused.
  - **Test-only key.** `caFile` (absolute path) names a PEM CA that the gateway trusts for APNs requests, in addition to the system roots. It exists so the wire suite can point the gateway at a fake APNs server with a throwaway certificate. It is documented as test-only; a deployment leaves it out. The URL overrides are for the same purpose.
  - **Key-file rule.** Refused at start and in dry run when the file is group- or world-readable (any of mode `0o077`), is not a regular file, or does not parse as a P-256 PKCS#8 key. A file that is readable only by its owner is accepted (`chmod 600`).
  - **Config example.** `gateway/config.example.json` leaves the `push` block out, because dry run reads the key file and the example has no key. The block is described in SPEC 6.3 and in PUSH-TESTING Part E.
  - **Dry run** prints the push settings as ids and paths (`keyFile`, `keyId`, `teamId`, `topic`, the two hosts, `caFile`), or `"push": "off"`.
- **Reason:** A config that names a key by path keeps the secret out of the file (NFR-14). The owner-only rule is the usual one for private keys, and the gateway checks it itself because a readable key on a shared host is the failure this rule exists for. The test CA is the only way to point a real TLS client at a test server without changing the process's trust store.

## D-061 Signed file URLs: the files host, the token, and the key
- **Date:** 2026-11-07
- **Decision:** PLAN 5.3 (FR-38, NFR-12), filling in SPEC 6.2 `_acpcode/files/url {projectId, path}` and the ARCHITECTURE 2.5 flow.
  - **Config.** A `files` block: `host` (required, lowercase host name, no port, no scheme), `ttlSeconds` (1 to 300, default 300, NFR-12), `maxBytes` (1 to 2^30, default 20 MiB), `secretFile` (optional, an absolute key file). Absent means the feature is off, and `_acpcode/files/url` answers `-32000` "file URLs are not enabled". `extensions` now has `"files"`. A `key` or `secret` inside the block is refused: the key never sits in the config file (NFR-14).
  - **Key.** From `secretFile` when set: a regular file with no group or other permission bits (chmod 600 or stricter), at least 32 bytes, trailing CR and LF dropped. Otherwise 32 random bytes from `crypto/rand`, per process: URLs stop working on a restart, which is acceptable at a 300 s lifetime. The error text never shows the key. Dry run shows the key source, never the key.
  - **Token.** `base64url(payload) "." base64url(HMAC-SHA256(key, payload))`, with payload the JSON `{"p": projectId, "r": relative path, "e": expiry in Unix seconds}`. The MAC is compared with `hmac.Equal`. The token is at most 2048 bytes and has exactly one dot.
  - **URL.** `https://<files.host>/f/<token>`. The gateway listens on plain loopback behind Caddy (ARCHITECTURE 3), so `https` is the scheme the phone uses, not what the gateway speaks. Caddy must route `files.host` to the gateway with the same listener (verify in deploy; not built here).
  - **Host.** A request is on the files host when its Host header, without any port, equals `files.host` (case-insensitive). Only there does `/f/` reach the file handler. Any other Host gets the normal path: `/f/...` is a 404 and never reaches the handler (D-062). An upgrade on the files host gets 403 with audit `reject` reason `files_host`, so the ACP socket is never answered there.
  - **Errors at signing.** `-32602` with a fixed message for path, outside_root, not_found, not_regular, secret, type and too_large (D-063). The signing audit is `file_refused` with the same reason.
- **Reason:** The architecture puts file previews on a host separate from the ACP endpoint, so a hostile page cannot reach the ACP socket or its cookies. A stateless HMAC token needs no store and no cleanup. A key file lets an operator keep the key across restarts without putting it in the config (NFR-14). Keys and tokens never reach the audit log.
- **Not verified:** whether Caddy's client certificate requirement (D-003) applies to the files host. A WKWebView or image loader cannot present a client certificate unless the app does. This is a deployment question for phase 5.4 and the device test; the gateway does not depend on the answer.

## D-062 What the file handler serves, and the response headers
- **Date:** 2026-11-07
- **Decision:** PLAN 5.3, FR-38, FR-39 (the headers the preview needs), T-37.
  - **Methods.** GET and HEAD only. Any other method is 405 with `Allow: GET, HEAD` and audit `file_refused` reason `method`. HEAD sends the same headers and no body.
  - **Paths.** Exactly `/f/<token>` with one token segment, on the files host. Anything else is 404 with no audit line.
  - **Types.** Allow-list by lowercase extension: png `image/png`; jpg and jpeg `image/jpeg`; gif; webp; heic `image/heic`; html `text/html; charset=utf-8`; css; js `text/javascript`; json `application/json`; txt and md `text/plain; charset=utf-8`; svg `text/plain; charset=utf-8`. SVG is text, so a script in it never runs in the preview. A file with any other extension is refused at signing (reason `type`).
  - **Headers, on every response.** `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`. On a served file also `Content-Disposition: inline` and `Content-Length`. On HTML only, `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:`. No `Set-Cookie`, no CORS header, and the request's cookies and other headers are never read.
  - **Size.** A file over `files.maxBytes` is refused (413, reason `too_large`), both at signing and at serving. The body is copied with the size taken from the open file, so a file that grows after the check is never sent past the cap.
  - **Refusals.** HTTP 403 for a bad token, an expired URL, a path that fails the serve-time check, and a changed file; 404 for a missing file; 405 for a method; 413 for size. Each refusal is audited as `file_refused` with a reason from this fixed set: `method`, `token`, `expired`, `project`, `path`, `outside_root`, `not_found`, `not_regular`, `secret`, `type`, `too_large`, `changed`.
  - **Expiry.** A URL whose expiry is at or before now is refused. The check is at serving, every time.
- **Reason:** A preview is a page the agent wrote, so it is untrusted (ARCHITECTURE 3, item 5). The type allow-list and nosniff stop a file being sent as something the browser runs. The CSP stops HTML from loading anything except what the preview allows. No cookies means a hostile page on the files host has nothing to ride on.
- **Not built here:** the app's WKWebView policy (FR-39, T-38) and whether the app's image loader uses these URLs (PLAN 5.4 and 5.5).

## D-063 Paths: syntax, deny-list, and the realpath checks at signing and at every serve
- **Date:** 2026-11-07
- **Decision:** PLAN 5.3 (FR-38, FR-30, D-035, D-050).
  - **Syntax** (`validRelPath`). Not empty, at most 1024 bytes, valid UTF-8, no leading `/`, no control character (Unicode category Cc) and no backslash, and no empty, `.` or `..` component. A trailing `/` is refused. Non-ASCII names are allowed.
  - **Deny-list** (`isSecretFor`, the same function as the git methods, D-050). Checked twice: on the path as the phone named it, and on the path the file really has after symlinks are resolved. So a link named `.env` to a harmless file is refused as a secret, and a harmless name to a `.env` file is refused too. No new matching code.
  - **Containment.** The project's realpath is resolved, then the path's realpath (`EvalSymlinks`, so a symlinked final component and symlinked parent folders both count). The result must be the project root or inside it (`isInsideRoots`). A link to `/etc/passwd`, or a folder link to a folder outside, gives `outside_root`.
  - **Kind.** `os.Stat` of the real path must be a regular file: a folder, pipe or device gives `not_regular`. A broken link gives `not_found`.
  - **At every serve.** The token's path is checked again with all of the above, and the file is opened. Then the path is resolved a second time and must still be inside the project, not secret, and must name the same file as the open descriptor (`os.SameFile`). A change between the two checks gives `changed`.
  - **Residual.** A race inside the few microseconds between the second resolution and the `os.Open` can still change which file a path names. It is narrowed by the post-open `SameFile`, and not closed. Closing it fully needs a directory-fd walk (`openat` with `O_NOFOLLOW` at each component), which Go's standard library does not offer for this case without more code. Not built; recorded here.
- **Reason:** FR-38 names symlinks and parents. A check at signing alone is the TOCTOU hole the owner asked to test, so the serve-time check repeats the same function. Reusing the deny-list function keeps one matching rule for every surface (D-050).
- **Verified:** wire tests for `../`, absolute, `a//b`, backslash, NUL, newline, a symlink to `/etc/passwd`, a folder link to outside, a symlink swapped after signing (to outside and to `.env`), a secret-named link, a folder, a named pipe, a missing path, `.env`, a `denyPaths` entry, and an unsupported type. Mutation checks in RESULTS.

## D-064 Audit for file events, and the tests for the files block
- **Date:** 2026-11-07
- **Decision:** PLAN 5.3, FR-9, NFR-14.
  - **Events.** `file_url_issued` {project, path} when a URL is signed. `file_served` {project, path, client} when a body starts. `file_refused` {project or none, path when valid, reason from the D-062 set, status}. A refused token gets no project or path, because nothing in it is trusted.
  - **Fields.** The audit line gets one new key, `path`: a project-relative path, never absolute, never a token and never file content. Audit tests check that no line holds the token, a file's content or a key.
  - **Config tests.** `config/files_test.go`: defaults, a bad host, a ttl over 300, a key inline, a key file with group or other bits (the error does not show the key), a key shorter than 32 bytes. The dry-run test checks that a ttl of 301 and a key in the config are refused with the field name.
  - **Go unit tests.** Token round trip; a changed payload, a changed signature, a truncated or split token, a token from another key, an oversize token and missing claims are refused; the path rules; the type allow-list.
  - **Wire tests:** `test/files.test.mjs` (14 tests, T-37 and the rest of PLAN 5.3). The HTTP side uses `node:http` with a chosen Host header, so the wire tests reach the same listener as the phone. `supervisor.test.mjs` now expects `files` in the extension list.
- **Reason:** The phone can ask for any file in a project, so the audit trail is the record of what was reachable, and it must not become a place where secrets are copied.

## D-070 Plan, session title and usage updates: parsed defensively, shapes marked "verify"
- **Date:** 2026-11-07
- **Decision:** PLAN 4.7 (FR-33).
  - **Plan.** `plan` (ACP's kind, schema `entries: [{content, priority, status}]`) and `plan_update` (Bob's name) both become `ACPSessionUpdateEvent.planUpdate(entries:)`, capped at 200 entries. Entry text is read from `content` (string or `{text}`), then `title`, `text` or `description`. Status `pending`, `in_progress`, `completed`; any other value is kept as `unknown` and shown as pending. An empty list hides the plan. `plan_removed` clears it. **verify:** Bob 2.0.9 sends `plan_update` and `plan_removed`; no fixture or recorded payload shows their shape, so the list keys (`entries`, `plan`, `items`, `steps`) are a guess.
  - **Title.** `session_info_update` gives `sessionInfo(title:)`, trimmed. An absent or empty title leaves the last one in place. The gateway already reads the same field for its index (D-030).
  - **Usage.** `usage_update` is read from `used` or `usedTokens`, `size` or `contextSize`, and a cost as `cost: {amount, currency}` or `costAmount`/`costCurrency`. Negative, non-finite or string values are dropped; a currency over 8 characters is dropped. **verify:** no recorded Bob `usage_update`; the keys are unconfirmed. An update with no usable field emits nothing.
  - **Where shown.** The plan is a collapsible checklist above the transcript (`SessionPlanView`); usage is a small line under the composer (`SessionUsageFooter`); the navigation title uses the agent's title when present, else the session summary's.
  - **Unknown fields never fail.** Every parser returns an empty or nil result for an unexpected shape.
- **Reason:** The ACP schema names the plan shape, but Bob's own kinds and the usage shape are not in any fixture. Reading defensively keeps the app up when Bob changes a key, and "verify" marks what a live run must confirm.

## D-071 Start mode from the project's default, sent as `_meta["bob/mode"]`
- **Date:** 2026-11-07
- **Decision:** PLAN 4.8 (FR-34).
  - **Start mode.** When a new session is created on a gateway, the app calls `_acpcode/projects/list`, finds the deepest project whose path is the session's cwd or contains it, and sends its `defaultMode` as `_meta["bob/mode"]` on `session/new`. No matching project, no default, or a failed lookup sends no `_meta` and starts the session as before. A lookup failure never fails the session. Only gateway servers send it: `bob/mode` is a Bob key and the gateway fronts Bob only.
  - **Mode picker.** Unchanged in behaviour: the picker shows only when the session reports `availableModes` (it sits in the composer row), it calls `session/set_mode` through the existing path, and `current_mode_update` updates it. The gateway already tracks the mode for reopens (D-029).
  - **Gateway.** Forwards `_meta` on `session/new` as it does every param; a wire test (`gateway/test/start-mode.test.mjs`) shows the fake agent starts in the sent mode and in `agent` without `_meta`. No gateway code changed.
  - **Not done:** a per-project picker of the default mode (only the stored value is read).
- **Reason:** The owner set the default per project (D-024 `defaultMode`), and Bob reads `bob/mode` at session start (plan notes). Looking the project up at creation keeps the cache and the gateway the only source of the value.

## D-072 Authentication required: its own text, no key entry in the app
- **Date:** 2026-11-07
- **Decision:** PLAN 4.9 (FR-35, T-35). `ACPAgentErrorText` maps JSON-RPC error `-32000` whose message contains "Authentication required" to the fixed text "Bob needs authentication. Set BOB_API_KEY on the gateway host.". Any other error keeps its own text. It is used wherever a session create, load, resume or prompt error reaches the transcript (`ServerViewModel` failure paths and `formatPromptError`). The app offers no field for a key, and it never sends one.
- **Reason:** RESULTS 2026-11-05 records Bob's answer with no key. The fix is a setting on the gateway host, so the app says so rather than asking for a secret. Matching on the code and the message together keeps other `-32000` errors unchanged.
- **Not verified:** the text on screen. T-35 needs a Bob run with no key shown in the app; the mapping is unit-tested only.

## D-073 `session/delete` on the agent first, then the device; a failure keeps the session
- **Date:** 2026-11-07
- **Decision:** PLAN 4.10 (FR-36).
  - **Capability.** `sessionCapabilities.delete` in `initialize` sets `AgentCapabilityState.deleteSession`. Bob 2.0.9 advertises it (fixture `bob-initialize-2.0.9.json`).
  - **Flow.** "Delete Session" (existing confirmation dialog) sends `session/delete {sessionId}` when the capability is set and the session exists on the agent (not a placeholder that was never created). On success the session is removed from the list, its chat and its storage, as before. On an error, or when not connected while the capability is set, nothing is removed locally and an alert shows the text from `ACPAgentErrorText`. Without the capability, or for a placeholder, the local removal is unchanged.
  - **Gateway.** Forwards `session/delete` and, when the agent accepts it, removes the session from its index, events and read markers (D-030, `sessions.test.mjs`). No gateway change.
- **Reason:** Deleting only locally would leave the session on Bob and in the gateway index, where it still shows. Removing locally only after the agent accepts means a refusal never hides a session that still exists.

## D-074 Agent HTML runs in a sandboxed web view with no network and no bridge
- **Date:** 2026-11-07
- **Decision:** PLAN 5.4 (FR-39, T-38). `ACPCode/Fork/Preview/AgentHTMLPreviewController.swift` (the `WKWebView` owner and its delegates), `AgentHTMLPreviewSheet.swift` (the sheet and the representable) and `AgentHTMLSchemeHandler` in the controller file. Layers, each of which alone stops a network load or a script bridge:
  1. `WKWebsiteDataStore.nonPersistent()`; `isInspectable = false`; link previews off.
  2. A compiled `WKContentRuleList` (`block` on `.*`, then `ignore-previous-rules` for `acpcode-preview:`, `about:` and `data:`), added to the user content controller before the first load. If it does not compile, nothing loads (fail closed).
  3. The Content-Security-Policy in the document (D-075).
  4. JavaScript off by default. `WKWebpagePreferences.allowsContentJavaScript` is set for each navigation from the view's scripts setting. Turning scripts on loads the document again under the new policy.
  5. `WKNavigationDelegate` allows one main-frame load of the base URL and in-page fragments. Every other navigation is cancelled. A tapped link is passed to the sheet as text and never opened.
  6. `WKUIDelegate`: no new windows, alerts and confirms auto-answered, no file picker, camera and microphone denied.
  7. No `WKScriptMessageHandler`, so the page has no bridge to the app.
  - The base URL is `acpcode-preview://page/`. The scheme handler fails every request. The document is supplied with `loadHTMLString`, so the handler serves nothing; the spec's "serves the document" is met by `loadHTMLString`, not by the handler.
  - Geolocation: WebKit on iOS has no delegate for it. It is not blocked by code; the app has no location usage text, so it is not expected to be prompted (unverified on device).
- **Reason:** Agent HTML is untrusted input (ARCHITECTURE trust boundary 5). No single layer is trusted: the test measures what each one does (RESULTS 2026-11-07).

## D-075 The preview document: policy first, structural tags removed from agent HTML
- **Date:** 2026-11-07
- **Decision:** PLAN 5.4 (FR-39). `AgentHTMLSecurity.wrap(_:scriptsEnabled:)` in `ACPCode/Fork/Preview/AgentHTMLDocument.swift` builds the document string.
  - The policy is `default-src 'none'; img-src data: blob:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'`, and `script-src 'unsafe-inline'` is added only when scripts are on. `base-uri` and `form-action` are added to the brief's policy: they do not fall back to `default-src`, so without them a base tag or a form could still reach the network.
  - The policy is the first element of the head, before any agent content. The agent's HTML goes in the body.
  - Every `<!doctype>`, `<html>`, `<head>`, `<body>`, `<base>` and `<meta>` tag in the agent's HTML is removed, so an agent cannot set a base URL, a second policy, a refresh, a charset or a new document structure. `<link>` is left: its loads are blocked by the policy and the rule list (D-074). Removal repeats until nothing matches, so a tag that appears only after another is removed is removed too (`<<base href>base href>`).
  - Agent HTML over 1 MiB is refused (`maxSourceBytes`).
  - Limit: the removal is textual, not an HTML parse. A `<meta` or `<base` string inside agent JavaScript or a comment is also removed. That changes the agent's text, never its network access.
- **Reason:** The unit tests in `AgentHTMLDocumentTests` check: one policy even when the agent sends its own, no base tag, the `</head>` trick, nested tags, and the policy's scripts setting. The policy is enforced by WebKit, not by the removal; the removal is a second layer that keeps the document as the code describes it.

## D-076 Chat wiring: fenced html blocks and `text/html` resources get a preview row; nothing is fetched
- **Date:** 2026-11-07
- **Decision:** PLAN 5.4 (FR-39, D-060).
  - A fenced ```` ```html ```` (or `htm`) block in an assistant message gets its own row after the message text, with an "HTML preview" button (`HTMLFenceScanner`, at most 8 blocks per message). The row is built in `ChatEntryMapper` from the message text, so it is also present after a restored chat.
  - A `resource` block with MIME `text/html` (parameters allowed) becomes `ForkMediaItem.Content.html`: the `text`, or the base64 `blob` decoded as UTF-8. Both are size-capped at 1 MiB (the base64 length at its own cap). A malformed or oversized one is a placeholder row. A `resource_link` is still a plain row and is never fetched (PLAN 5.3 is the gateway's signed URL work).
  - The button opens `AgentHTMLPreviewSheet` through `ChatEntryActionHandlers.onPreviewHTML`, in both `SessionDetailView` (ACP) and `CodexSessionDetailView`. The sheet has the scripts toggle (off by default), the label "Sandboxed preview: no network", a line showing a tapped link as text, and Done.
  - The chat row shows no HTML source; only the sandboxed preview displays it.
  - ACP and Codex share the mapper and the row, which is a view of content, not protocol logic. Codex has no inbound media (D-060), but its markdown can hold an html fence, so Codex gets the same row.
- **Reason:** The brief's places where agent HTML can appear. Taking the text from the message keeps one code path for both protocols and for restored chats.

## D-077 T-38 runs in the real web view against a loopback probe; the probe must see a control request
- **Date:** 2026-11-07
- **Decision:** PLAN 5.4 check (T-38), `ACPCodeTests/AgentHTMLPreviewTests.swift`.
  - The hostile page sends requests through `fetch`, `XMLHttpRequest`, an external `<img>`, a relative `<img>` under a hostile `<base>`, a stylesheet `<link>`, an `<iframe>`, a form submit (after a timer), `window.open`, `location =` top navigation (after a timer), and a `<meta http-equiv="refresh">`. The `<meta>` also tries to replace the policy.
  - The probe is a POSIX TCP listener bound to `127.0.0.1` on an ephemeral port (no dependency). It counts accepted connections and bytes. Pass means 0 accepted connections, with scripts off and with scripts on.
  - The page loads in a `WKWebView` in a `UIWindow` in the unit-test host. Each load waits at most 15 s. After it finishes, the test waits 3 s for timers and requests.
  - A control test loads the same page in an unrestricted `WKWebView`, and must see at least one connection. Without it, zero counts could mean the probe is blind. The control polls for up to 15 s, because a cold WebKit start can take several seconds.
  - Mutation checks are recorded in RESULTS 2026-11-07. Removing the rule list alone, or allowing all navigation alone, does not fail T-38 (each is covered by another layer). Both together fail the scripts-on case. All three layers removed fail both cases.
- **Reason:** T-38 has to exercise the real engine, and only a control proves the detector works. Recording which layer catches what is more useful than a single pass.

## D-078 A subscriber leaving counts as activity for the idle stop
- **Date:** 2026-11-07
- **Decision:** Refines D-032. When a socket closes, each session it was subscribed to is touched (the project's and that live session's last-activity time are set to now) before the idle check can see the project without a subscriber. The idle time then runs from the moment the subscriber left. The check interval and everything else in D-032 stay as they were.
- **Reason:** D-032 said a stop comes between 1 and 1.25 idle times after the last activity, but a subscriber was only counted as activity at the periodic check (every quarter of the idle time). A subscriber leaving just after a check was therefore followed by a stop after as little as 0.75 idle times. Four agents saw `T-46 a subscriber keeps the container running` fail under load for this reason, and an A/B on the untouched base failed 2 of 5 runs. Found by the test, not by a new requirement; the test was not changed.

## D-079 Apple `container` runner beside Podman; git through `container exec` into the agent's container
- **Date:** 2026-11-07
- **Decision:** Adds `runner.kind: "apple"` (config keys `image`, optional `container`: an absolute path to the `container` CLI, optional `containerUid`/`containerGid`). Podman stays as the Linux runner and as the Mac fallback; `host` stays for tests. The `runner` interface does not change; `appleRunner` (`gateway/internal/server/runner_apple.go`) implements it.
  - **Agent.** `container run -i --rm --progress none --name acpcode-<projectId> --init -u U:G`, with the project folder and home mounted at their host paths, the same allow-listed environment rule as Podman (names only), and the image. The container name is the lock (D-015). Before start the gateway refuses if `container list --quiet` already lists the name. `start` returns once the name is listed as running.
  - **Git.** When the project's agent container is up, every git command runs as `container exec -i -u U:G -w <project> -e <git env> acpcode-<projectId> git ...`, so it never starts a container of its own. When no agent is up (after an idle stop, before the first start), git gets a one-off `container run --rm --network none`, as Podman does. The git environment is the same whole environment as D-034, never the agent's allow-list.
  - **No `keep-id`.** Apple container has no user-namespace mapping. The bind-mounted 0700 folders are writable by uid 10001 (checked in RESULTS 2026-11-07), so no mode is loosened.
  - **Never inspect.** `container inspect` and `container list --format json` print environment values. The runner uses only `container list --quiet` and `run`/`exec`/`stop`.
  - **Progress.** Every `run` passes `--progress none`, so progress text never reaches the stream the gateway reads.
- **Reason:** The owner chose `container exec` for git on 2026-11-07. Measured on this Mac (RESULTS 2026-11-07): 0.21 s per git call through `exec`, against 1.12 s for `run --rm`, and warm starts of about 1.2 s. Memory is lighter than the Podman VM for a few projects (734 MiB plus about 35 MiB per idle container, against 2.8 GB for the Podman VM with the same containers), but that is idle `sleep` only; real Bob memory is measured in step 3.
- **Not decided here:** whether the Apple runner becomes the Mac default (after the live run and the benchmark); the Podman 126 retry is not applied to Apple (no equivalent failure seen).
- **Known gap:** a timed-out `container exec` may leave the git process running inside the agent container, because killing the CLI does not signal the process inside. Git runs with a 5 s limit; the fix is to find and kill the process by name (to be tested in step 3).

## D-080 Apple runner: timeout cleanup inside the container, `runner.dns`, and the benchmark result
- **Date:** 2026-11-07
- **Decision:** Completes D-079 in migration step 3.
  - **Timeout cleanup.** A git call that times out or exceeds the output cap is killed inside the agent container, not only as the CLI. Each exec'd git carries a random `ACPCODE_EXEC=<id>` in its environment. The gateway runs a `sh` script in the container that finds processes whose environment holds that marker (through `/proc`, which procps does not need) and kills them. The cleanup runs at the moment of the kill, before the output is drained: a process the CLI kill does not reach keeps the output pipe open, and cleaning up after the pipe closes would wait for it. `runCapped` takes optional kill hooks for this; the Podman and host callers pass none.
  - **`runner.dns`** (optional IP address, Apple runner only). It is passed as `--dns`. Without it, on the Mac tested, the container's default resolver (192.168.64.1) did not answer, so Bob could not reach its service (Bob's own log: `fetch failed`). With `1.1.1.1` both the lookup and the HTTPS call worked. A set value sends lookups to that server unencrypted; the owner chooses it.
  - **Image name.** Apple `container` resolves a short image name as a Docker Hub name. The Apple runner needs the full name the image is stored under, for example `localhost/acpcode-bob:2.0.9`, in `runner.image`.
  - **Result, not "lighter" for Bob.** See RESULTS 2026-11-07 (step 3): with real Bob, Apple's cold start is slower than Podman's by about 0.7 s, and one idle Bob container adds about 830 MiB of host memory on Apple, against about 31 MiB on top of Podman's shared VM. Podman's VM holds about 2.8 GB before any container starts. The migration's premise, that Apple is lighter, holds only for a few projects and only for the idle baseline. Decision for the owner: whether to keep Podman as the Mac default until the per-container memory is reduced (the VM's memory limit, the image size and Bob's footprint are candidates), or to switch anyway. Not decided here; the Apple runner is opt-in through config.
- **Reason:** The timeout gap would leave a git process running in the agent container after a timeout, and the test for it failed until the cleanup ran at kill time. The DNS problem stopped Bob on the Mac, so it is a required setting there. The benchmark numbers are the reason the premise changed.

## D-081 Apple runner DNS: the Mac's own resolver, not a public one
- **Date:** 2026-11-07
- **Decision:** Supersedes the DNS choice in D-080 (`1.1.1.1`). `runner.dns` is set to the Mac's own IPv4 resolver, the address `scutil --dns` lists first (on the Mac tested, the home router, `192.168.86.1`). Tested from inside the container: the resolver answers, and the HTTPS call to Bob's API returns HTTP 400 from the endpoint (reachable, unauthenticated request). The vmnet default (`192.168.64.1`) did not answer, and the Mac's IPv6 resolver did not either. The live harness (`gateway/scripts/live-bob.mjs --runner apple`) takes this default when `--dns` is not given. The address is specific to a network: a deployment sets its own `runner.dns`.
- **Reason:** A public resolver receives every lookup from the containers in clear text. The Mac's own resolver is already the one the Mac trusts, so no new party sees Bob's hostnames. The value is not hard-coded in the config example, because it differs between networks: the example carries a placeholder (D-082).

## D-082 Mac config: a separate example file for the apple runner
- **Date:** 2026-11-07
- **Decision:** `gateway/config.mac.example.json` is the example for a Mac on the `apple` runner. `gateway/config.example.json` stays the Linux example on `podman`. Both have the same shape, so a deployment copies one file and changes the paths, the token and the runner block. The Mac example uses `localhost/acpcode-bob:2.0.9` (the full image name), `runner.container` set to `/opt/homebrew/bin/container`, and a placeholder `runner.dns` (`192.168.1.1`) that must be replaced with the Mac's own resolver (D-081). The setup steps are in `docs/MAC-SETUP.md`.
- **Reason:** One example per runner keeps each file valid as written (`--dry-run` passes on the Mac example with the paths changed to a temporary folder). A single file with both runners would make the user delete half of it, and a wrong runner in the config would only show at start.

## D-083 NFR-15 accepted as a miss under the Apple runner at concurrency
- **Date:** 2026-11-07
- **Decision:** The owner accepts that NFR-15 (cold start at most 3 s p95) is not met when several projects start at once on the Apple runner. Measured: single project about 2.4 s median; 8 concurrent projects about 9.2 s median (RESULTS 2026-11-07, concurrency entry). The single-project case meets the target. No further work on start cost is planned for now.
- **Reason:** The Apple runner was chosen because Podman's fixed VM was at its memory limit (D-079). Reducing concurrent start cost is a separate investigation that the owner has not asked for.

## D-084 MCP servers: the phone owns HTTP and stdio entries; `mcp.json` only gets `disabled`
- **Date:** 2026-11-07
- **Decision:** The app keeps its own list of MCP servers (FR-40) and sends it in `session/new` and `session/resume`. Entries may be HTTP or stdio (owner decision 5). The gateway never writes an HTTP server into `mcp.json`. FR-41 (`_acpcode/mcp/set`) only sets `disabled` on a server that already exists in `mcp.json`, and refuses `alwaysAllow` (D-086). MCP headers travel only inside `session/new` or `session/resume`, are held in gateway memory for the life of the session, and are never written to disk or logged (P2: Bob does not persist them at debug level).
- **Reason:** One owner for each server avoids two sources that disagree. Writing HTTP entries into a git-tracked `.bob/mcp.json` would show in `git/status`. P1 and P3 showed that a session entry overrides `disabled` on disk and that repo and session entries merge by name.

## D-085 Bob's config and skill files: written from the host, never through exec
- **Date:** 2026-11-07
- **Decision:** The gateway reads and writes `<project>/.bob/mcp.json`, `<home>/.bob/settings/mcp.json` and `<project>/.bob/skills/<name>/SKILL.md` directly on the host, through the project folder and the home (the bind mounts). It never runs `container exec` or any repo code for these files. Each path passes the D-063 rules: realpath inside the project or home, no symlink in any component, and a size cap. Writes are atomic (temp file in the same folder, `O_EXCL`, fsync, rename). The mode is 0600.
- **Reason:** P4 showed that host writes show inside a running container within about 1 s on Apple and about 5 s on Podman (atomic replace), and that the container user can read and write the files. A write needs no container start.

## D-086 `alwaysAllow` is refused; stdio entries from the phone are allowed with a warning
- **Date:** 2026-11-07
- **Decision:** Two parts, from the owner's answers on 2026-11-07.
  1. Stdio entries from the phone are allowed (owner decision 5, changed). The app shows a warning that the server must be configured. The command runs inside the project container as the project user, never on the host. The gateway never logs a stdio entry's arguments or env values, and passes its env only to that container.
  2. `alwaysAllow` is refused by the gateway, in both the phone's list and `_acpcode/mcp/set`. This keeps D-009. The owner asked to allow `alwaysAllow` because the environment is sandboxed. That would have the gateway approve tool calls in advance, which D-009 forbids. Not built until the owner confirms the override in writing; a new decision supersedes this entry if they do.
- **Reason:** P3: `alwaysAllow` in either `mcp.json` skips the permission prompt for those tools. The phone's approval is the last control before a shell.

## D-087 Skill files: name rule, size cap and scope
- **Date:** 2026-11-07
- **Decision:** Skills are project-scoped only (owner decision 6). The name is lowercase kebab-case, at most 64 characters (`^[a-z0-9]+(-[a-z0-9]+)*$`, the rule Bob applies to the directory name, P6). The content cap is 64 KiB, the gateway's own rule (owner decision 8); Bob has no size limit (P6). Frontmatter `name` is not used; the directory name is the name. Audit events `skill_put` and `skill_deleted` carry the name, project and byte count only.

## D-088 The gateway keeps each live session's MCP list and uses it on its own load
- **Date:** 2026-11-07
- **Decision:** The gateway keeps, per live session, the `mcpServers` list the phone last sent, in memory. When it sends its own `session/load` (after an idle reload or an agent restart, D-032 and D-029), it sends that list, not `[]`. Changes the gateway's own load, which currently sends an empty `mcpServers` (`supervisor.go`, the load call). An empty list would drop HTTP servers (F-23). D-029 and D-032 are otherwise unchanged.
- **Reason:** The gateway's idle stop would otherwise silently remove the phone's servers.

## D-085a Amendment: file modes for Bob's config and skill files
- **Date:** 2026-11-07
- **Decision:** D-085 said mode 0600 for every atomic write. Amended: `mcp.json` files keep 0600 (they hold server URLs and flags, never header values). Skill files (`SKILL.md`) use 0644, because they hold no secrets and Bob, which runs as the container user, must be able to read them under every runner (P4). Folders are 0700 for `.bob` in the home and 0755 for skill folders.
- **Reason:** The skill agent found that 0600 on a host file owned by the owner's uid may not be readable by the container user under every runner; the probe did not test that case directly. 0644 is the conservative choice for non-secret content.

## D-088a Reconciliation: the kept MCP list lives until the session is closed or the gateway stops
- **Date:** 2026-11-07
- **Decision:** D-088 said the gateway keeps the list for each live session. As built (6A.1): the list is kept until the phone closes or deletes the session, or the gateway stops. It is not dropped when the agent process exits, because restart and idle-stop reloads need it. It is never written to disk (D-084). A phone `session/resume` updates the kept list; Bob sees the change on the next reload or `session/new` (F3).
- **Also as built:** the phone's entries are validated strictly. Unknown keys are refused; an entry without `type` is stdio; `http` is allowed only to loopback (D-019). `alwaysAllow` is refused (D-086).
- **Reason:** The restart path needs the list to survive the agent process. The strict validation keeps the new surface small.

## D-089 Owner override of D-009 for MCP `alwaysAllow` from the phone (option c)
- **Date:** 2026-11-07
- **Decision:** The owner chose option (c) of the decision-4 brief in writing: "Lets go with (c)". This supersedes D-009 for one case only: the phone may send `alwaysAllow` for an MCP server's tools, in the session's `mcpServers` list and through `_acpcode/mcp/set`, so those tools run without the phone's approval prompt. The gateway passes the list through after validation. It still never approves a tool call on its own, and the approval queue (FR-22, D-031) is unchanged for every other request. This supersedes the refusal in D-086 (part 2). CLAUDE.md's rule "The gateway must never approve a tool call" is amended to name this exception.
- **Known effect, recorded by the owner's choice:** a tool named in `alwaysAllow` runs with no prompt. Probe P3 showed this from a project file, a home file and the session list (verify the session list). Any writer of those files can grant it: the phone, the owner by hand, a git clone that tracks `.bob/mcp.json` (verify), and Bob itself, since the container user can write both (P4). The sandbox (one container per project, its own folder and home mounted, allow-listed environment only) limits the damage to that project. It does not stop writes to the project or network access from inside the container.
- **Reason:** the owner judged the environment sandboxed and accepted the risk after the brief (decision4-brief.md, options a to c).
- **Revisit:** if a cloned repo is ever run on this gateway, or a non-owner device is added (FR-25), this decision must be reopened first.

## D-086a Superseded in part by D-089
- **Date:** 2026-11-07
- **Decision:** D-086 part 2 (refusal of `alwaysAllow` from the phone) is superseded by D-089. Part 1 (stdio entries allowed with a warning) stands.

## D-090 Elicitation: the gateway relays the agent's form to the phone and never answers it
- **Date:** 2026-11-07
- **Decision:** The gateway advertises `clientCapabilities.elicitation.form` to Bob (the `{}` rule in D-026 changes for this one capability; `url` is not advertised). An agent `elicitation/create` in form mode is relayed to the subscribers of its session as `_acpcode/event` with a gateway id `acpcode-elic-<hex>`. The phone answers with `_acpcode/elicitation/answer {elicitationId, action, content?}`; the first answer goes to the agent under the agent's own id, a later answer gets -32001 "answered elsewhere" (the approvals rule, D-031). On timeout (the approval timeout, D-031) the gateway sends `{action: "decline"}`, never accept and never content. An open elicitation keeps the agent running for idle purposes (D-020 rule). Content is forwarded only with `accept`; its values must be string, number, boolean or arrays of strings. Audit records the action only.
- **Reason:** FR-44 needs Bob's licence and elicitation forms in the app. The gateway must not answer them itself (D-009 spirit) and a timeout must refuse, not agree.
- **Unverified:** the request shape comes from the ACP SDK copy in the npx cache, not the repo's pinned spec (verify). No live Bob elicitation has been seen (T-45 is blocked on a non-internal account).
- **Known gaps:** only subscribed sockets receive the request; `session/cancel` does not answer an open elicitation; the session index does not show awaiting_approval for elicitations; non-form modes are refused.

## D-091 Folder creation from the phone: `createFolder` on `projects/create`, a roots list, and the folder rules
- **Date:** 2026-11-07
- **Decision:** Owner decision A: the phone makes a new project folder inside a configured root (`projects.roots`). Picking an existing folder is unchanged (D-024, D-030).
  - **Request.** `_acpcode/projects/create` takes an optional `createFolder` (a JSON boolean; anything else is `-32602`). Absent or `false` is the path-based call, unchanged. `true` makes `<path>/<name>` and registers it. In folder mode `path` is the parent folder and `name` is both the new folder's name and the project's name. Chosen over a separate method so the request keeps its shape and the registration, duplicate check, HOME, trust entry and audit event are the same code (`registerProject`).
  - **Roots.** New read-only method `_acpcode/projects/roots` returns `{roots}`: the configured roots that exist, as realpaths. The phone needs it to know where a folder may go. It is not added to `extensions`; an older gateway answers `-32601`, which the app shows as the error text.
  - **Name rules.** 1 to 64 bytes, ASCII letters, digits, space, dot, hyphen and underscore only. Not starting with a dot. Not starting or ending with a space (a refinement the owner did not list; trimming is refused rather than done). The name is used exactly as sent. A slash or backslash is not in the set, so a valid name is one path component. ASCII only, so two spellings that differ by Unicode normalisation cannot name two folders on macOS.
  - **Parent rules.** Absolute, and clean: no trailing slash, `.` or `..`. Its realpath must equal the path sent, so a symbolic link anywhere in it is refused, including a root configured through one (roots are resolved at start; configure them as real paths). The realpath must be a directory, and a root or inside one.
  - **Name must not exist.** Checked with `lstat`, so a file, a folder, a symbolic link, even a dangling one, counts. A project already registered at the target path is refused before anything is created (a folder deleted from disk is not made again).
  - **Creation.** `mkdir` then an explicit `chmod 0755`, so the umask cannot change the mode. The created path is checked again after creation (realpath equal, inside a root); a failed check removes the new folder. If registration fails, the folder this call made is removed (an empty folder only).
  - **Registration and audit.** The same as for an existing folder. The audit event is `project_created` with `folderCreated: true`; a path-based create has no such field.
  - **Errors.** All `-32602`, with the text in `projects_folder.go`. A refusal changes nothing.
  - **App.** A New Project sheet from a toolbar button on the gateway home (`GatewayNewProjectModel`, `GatewayNewProjectSheet`). The name is checked with the same rules as it is typed; nothing is sent until Create. After success the home refreshes and selects the new project; the New Session sheet starts on the selected project. The selection is held in memory only.
- **Reason:** SPEC 2 and FR-17 allow the owner to register projects from the phone within roots. The rules keep the created folder inside the configured root, under a name the owner can read, and never through a link. Creating it inside the registration path means a folder the phone made is handled exactly as one the owner picked.
- **Limits.** The folder is created on the gateway's host by the gateway user, not in a container. A check and the `mkdir` are two steps, so a process that can already write the parent could swap a component between them; this is the same residual as D-063 and is not closed. The gateway never deletes a project or its folder; that is not built.

## D-092 Usage per session on the sessions index; project agent state notification
- **Date:** 2026-11-07
- **Decision:** Execution plan task A1 (contracts C1 and C2).
  - **Usage store.** An agent `session/update` with `sessionUpdate` "usage_update" is stored per session, in a new table `session_usage` (schema version 6; the migration creates it). The row holds the last update only: `used` and `size` (whole, non-negative numbers; an update missing either one is not stored), and the cost from `cost.amount` (finite, non-negative) with `cost.currency` (optional, at most 8 characters). Each update replaces the row whole, so an update without cost clears the stored cost. A row is written only for a session the gateway has recorded, and it is deleted with the session. The update is still logged as before: the event-log format does not change. Nothing is estimated.
  - **Index.** Each row of `_acpcode/sessions/index` gains `usage: {used, size, costAmount?, costCurrency?, updatedAt}`, left out when no usage is stored. `updatedAt` is when the gateway stored the value (RFC 3339, UTC, milliseconds). The phone computes what is left (`size - used`) and the percent (`used / size`). The gateway reads only the keys C1 names (`used`, `size`, `cost.amount`, `cost.currency`); the flat keys D-070 also accepts are not read. Only the index carries usage; `projects/list` and the ACP session list do not.
  - **Project state.** `_acpcode/project/state {projectId, agent, since}`, where agent is `stopped`, `starting`, `running` or `stopping`, and `since` is when that state began. Every agent transition goes through `setState`, so the start, starting, running, stopping (including the idle stop) and stopped transitions all reach it. It is change-only: a transition to the state last sent is not sent again. At most one notification per project every 500 ms. A burst of transitions is coalesced, and the newest state is sent when the gap ends, so the phone always ends on the true state. It is not written to the event log. It goes to the sockets that listed the project with `_acpcode/sessions/index` (for that project, or with no `projectId`, every project) or with `_acpcode/projects/list` (every project). The `projects/list` hook was added at integration (the call `s.watchProjectStates(ctx, who.Conn, "")` in `projects.go`); A1 alone did not have it. A socket that has closed is dropped when the next state is sent.
  - **Audit.** Each state notification writes one audit line, event `project_state`, with `reason` set to the state name. No text is written.
  - **Known limits.** There is no snapshot on subscribe, because the notification is change-only: a socket learns the agent state at the next change. The first state is the first transition after the gateway starts. A restart inside the 500 ms gap can be coalesced away, so a phone may not see a very short stop. A project created after a socket listed the projects is not in that socket's subscription until it lists again.
  - **Bob.** The shape of Bob's `usage_update` is still unconfirmed (D-070). The wire tests use the C1 shape through the fake agent only.
- **Reason:** The index starts no agent, so the phone needs the last usage stored by the gateway, and it survives a restart. The agent state must reach the phone without polling. The rate limit and coalescing keep a restart loop from flooding phones, and the newest state still arrives.

## D-093 Usage UI: header chip, usage sheet, home row bar, "not reported by Bob" state, one update per second

Date: 2026-11-07. Task B1. Contract C1 (usage on the sessions index).

Context. Bob sends an ACP `usage_update` with the context tokens used, the window size and, sometimes, a cumulative cost. The app already parsed these into the session state (`ForkSessionMeta.usage`). The gateway stores the last value per session and returns it as an optional `usage` object on each row of `_acpcode/sessions/index` (D-092). Bob has no balance over ACP.

Decision.

1. Only Bob's figures are shown. The app never estimates a figure, and never shows a balance number. The sheet's "Bob balance" row says "not available from Bob" with a one-line explanation.
2. Header chip, above the transcript of a session. It reads "42%, 84k left" when the window size is known. It reads "Context: not reported by Bob" when Bob has sent no usable figures. When only the used tokens are known (size zero), it reads "12k used" and shows no left or percent. Tapping it opens the usage sheet.
3. Usage sheet. Used, Size, Left and Percent used, shown from the figures. Left and percent need a size above zero. A cost row appears only when Bob sent a cost, labelled "session cost (cumulative)", with its currency when Bob sent one. "Last updated" and the source line "Reported by Bob (ACP usage_update)" appear only when Bob has reported. A not-reported session says so and shows no figures.
4. Home list. Each session row carries a thin bar along its foot, filled to the share of the window in use. It shows only when the size is known. The usage comes from the same `_acpcode/sessions/index` request that loads the sessions (`GatewayClient.sessionsWithUsage`), so the list costs no extra request.
5. Malformed usage is ignored. A `usage` object that is not an object, or lacks a non-negative `used` or `size`, or has no RFC 3339 `updatedAt`, is dropped. The session still shows. A malformed cost is dropped and the rest of the usage is kept. A currency is kept only with a cost amount and only when it is a short text.
6. Live updates are at most one per second per session. `UsageUpdateThrottle` is a pure type: the caller passes the time, so tests need no timers. The last value that arrives inside the window is the one shown when the window ends. A "no usage" value clears the chip at once.
7. Derived values. `left = size - used`, never below zero, only when size > 0. `percent = used / size`, only when size > 0, not capped in the model (the bar is capped at 100%).
8. Live timestamps. A live value is stamped with the time this device received it, since ACP's `usage_update` carries no time.

Consequences. The row bar and the header chip read the same `GatewayUsage` type. Its decoding sits in `ACPClient/Sources/ACPClient/Gateway/GatewayUsage.swift` and `GatewayClient+Usage.swift`, and does not change the existing `GatewaySession` decoding. The header chip shows live Bob figures from the session's events; a session reopened after the app restarts shows them once Bob's usage event is replayed.

## D-094 Running-now strip derived from the event log; subagent gap stated in the UI

Date: 2026-11-07. Task B2. Contract C3.

- A tool call is running when its `tool_call` has no later terminal `tool_call_update` (`completed` or `failed`) with the same `toolCallId`. Other statuses (`pending`, `in_progress`, `awaiting_permission`) keep it running. A later `tool_call` with the same id starts it again.
- Open approvals are counted from open permission requests on the current turn's tool calls. The turn is running when a transcript row is streaming. The gateway index status is not plumbed into the session view, so the view model's streaming flag stands in for `running`.
- Only the current turn counts: the assistant rows after the last user row, and only while a turn is running. A transcript restored after a quit can hold tool calls with no terminal update. They belong to a turn that has ended, so they are not shown as running.
- The strip lists at most 5 running tool titles, shows a count, and shows the title as given. For `execute_command` that title is the command text. Raw tool output is never shown.
- The strip shows the fixed note "Subagent work is not shown." Subagent work is not visible in the ACP stream (H1).
- Pure logic lives in `ACPCode/Fork/Running/RunningWork.swift` (no UI). The adapter from transcript rows is in `RunningWorkEvents.swift`. The strip is `RunningNowStrip.swift`, placed below the transcript with `safeAreaInset` (one line in `SessionDetailView.swift`), so an empty strip takes no space.

## D-095 Connector listener, OAuth, pairing, grants and limits; two listeners; no client certificate on the public listener
- **Date:** 2026-11-07
- **Decision:** The gateway gets a second listener, the remote connector, bound to `127.0.0.1:connector.port` (default 8789). Caddy forwards public HTTPS to it without a client certificate. The phone's listener (mutual TLS, `127.0.0.1:8788`) is unchanged and shares no code path with the connector. The connector serves only these routes and answers every other path with 404:
  - `GET /.well-known/oauth-protected-resource` (RFC 9728)
  - `GET /.well-known/oauth-authorization-server` (RFC 8414)
  - `GET /authorize` (PKCE pairing page)
  - `POST /token` (authorization code to grant token)
  - `POST /mcp` (MCP Streamable HTTP, protocol 2025-11-25)

  A known path with the wrong method is 405 with an `Allow` header. This includes `GET /mcp` and `DELETE /mcp`, which the transport requires to be 405 when no SSE stream is offered.

  **Spec choices (MCP authorization 2025-11-25, and transports):**
  - **Protected resource metadata: required and served.** MCP servers MUST implement RFC 9728 and MUST list at least one `authorization_servers` entry. The 401 carries `WWW-Authenticate: Bearer resource_metadata="<origin>/.well-known/oauth-protected-resource"`, which satisfies the spec's first discovery mechanism, and the root well-known URI is also served (the second mechanism).
  - **Authorization server metadata: required and served (RFC 8414).** The spec requires RFC 8414 or OIDC discovery. RFC 8414 is served. OIDC discovery is not.
  - **PKCE with S256: required.** `/authorize` refuses any `code_challenge_method` other than `S256`. Metadata advertises `code_challenge_methods_supported: ["S256"]`, which the spec makes mandatory for client acceptance. `/token` checks the verifier in constant time.
  - **Resource indicators (RFC 8707): required.** The client MUST send `resource`, and the server MUST bind tokens to its own audience. The canonical resource is `<publicOrigin>/mcp`. `/authorize` and `/token` refuse a `resource` that names another server. A missing `resource` is accepted and defaults to the canonical value, which is more lenient than the spec for the client but binds the token to this server either way.
  - **Client registration: none.** The spec makes every registration path optional for the server. Client ID Metadata Documents are SHOULD for the server, and dynamic client registration is MAY ("for backwards compatibility"). Neither is required, so neither is built. The gateway accepts any opaque `client_id` and relies on the phone approval as the real gate. Consequence: the connector only works with a client that can use a pre-registered or user-entered `client_id`. Whether the Claude client can do that is the owner's probe (plan step 7.0). If the probe shows Claude needs DCR or CIMD, that is a new decision. The metadata deliberately omits `registration_endpoint` and `client_id_metadata_document_supported`.
  - **Redirect URIs:** not checked against a pre-registered list, since none exists. Each must be `https`, or `http` to `localhost`, `127.0.0.1` or `[::1]`. The phone's pairing list shows the `redirectHost` (an addition to C5) so the owner can see where the code will go.
  - **Origin (MCP transports, DNS rebinding):** MUST validate Origin. A request with no `Origin` is allowed. A request with an `Origin` is allowed only when it matches `connector.allowedOrigins` (exact, case-insensitive), otherwise 403. This applies to every connector route.
  - **Protocol version:** the gateway negotiates `2025-11-25`, `2025-06-18` and `2025-03-26`. Any other `MCP-Protocol-Version` header gets 400. The endpoint is stateless and issues no `MCP-Session-Id`, which the spec allows (MAY). Batch requests are refused. A POST of a notification or response gets 202.
  - **Token lifetime: a deliberate deviation from "SHOULD issue short-lived access tokens".** A grant token does not expire. It is the owner's standing consent, and the phone revokes it at once (`_acpcode/connector/revoke`). Short lifetimes would need a refresh flow the connector does not otherwise need. The owner can revisit this with the probe results.

- **Pairing (C5):** `GET /authorize` opens a pending pairing with a six-digit code and a timeout of `connector.pairingTimeoutSeconds` (default 300, range 1 to 3600). The page is streamed: the code shows at once, and the redirect is appended as a script when the phone decides. A decision is one of approve (the code is redirected), deny, or timeout (`error=access_denied`). A client that disconnects cancels its pairing. At most five pairings are open at once; a sixth gets 429. Each approve creates a grant and a single-use authorization code (60 s). The phone methods are `_acpcode/connector/pending`, `approve`, `deny`, `grants` and `revoke`, dispatched by one block in the server's `_acpcode/` branch.

- **Scope:** a grant holds `{projects: "all" | [ids], sessions?: [ids]}`. The phone's approve checks that every project is registered, and that every session is known and inside the listed projects. The scope gate for tools is `Scope.Allows(projectId, sessionId)`. An unknown session and one outside the scope get the same refusal, so a grant cannot probe for other sessions. Tool refusals are tool errors (`isError: true`) with a plain reason.

- **Grant storage:** `<stateDir>/connector-grants.json`, written atomically (temp file in the same folder, `O_EXCL`, fsync, rename), mode 0600. It holds the grant's scope, label, client id, resource, creation and last-use times, and the SHA-256 hex of its token. It never holds the token. The file is not in the SQLite store, because task A1 changes that schema at the same time. A token is compared by its hash in constant time, and a grant's last-use time is written at most once a minute. The token is shown once, in the `/token` response, and is never logged.

- **Limits (C6):** `connector.limits` holds `maxConcurrentTurns` (1 to 16, default 1), `promptsPerHour` (1 to 1000, default 20), `maxPromptBytes` (1 to 65536, default 8192), `maxResultChars` (1000 to 200000, default 20000) and `sendPromptWaitSeconds` (1 to 600, default 200). Out-of-range values, unknown keys and a missing `publicOrigin` (when enabled) are config errors that `--dry-run` reports. In this task, `send_prompt` runs the scope gate and the size and hourly gates (`promptsPerHour` counts each attempt that passes the scope check) before returning "not implemented". `startTurn` reserves the turn slot (one per session, `maxConcurrentTurns` overall) and is ready for task D2.

- **Tools:** the five C7 tools are declared with their schemas and gated. Their handlers return "not implemented" until task D2 fills them in. An unknown tool name is a JSON-RPC error.

- **Enabled:** `connector.enabled` defaults to false. When false, no listener starts and the phone's methods are method-not-found. `Listen` loads the grants file and binds the port, and a bind failure stops the gateway at start, as the phone's listener does.

- **Audit:** events `connector_listening`, `connector_reject` (origin, no token, invalid token), `connector_pairing` (requested, approved, denied, timeout, cancelled), `connector_token`, `connector_revoke` and `connector_mcp` (tool calls). A grant is named by its id. A token, a code and prompt text are never written. The connector's client address is the Caddy proxy's address, because the public listener sees the proxy's connection.

- **Reason:** A public listener is new internet exposure. The bearer grant, the phone approval with a visible code, PKCE, the strict route table, the Origin check, the per-grant hourly limit and the revoke path are the controls. None of them depends on the phone's mutual TLS. Choosing the smallest spec-conforming set keeps the surface small and reviewable. Dynamic client registration and client ID metadata documents would each add either an unauthenticated write path or an outbound fetch from a public request, and neither is needed unless the probe shows the client requires one.

## D-097 Phone approval of connector pairings and grant management
- **Date:** 2026-11-07
- **Decision:** The phone is the only approver of a connector pairing (contract C5). A Connections screen lists the pending pairings (six-digit code, client name, time left) with Approve and Deny, and the grants (label, scope, last used) with Revoke.
  - **Approve asks for a scope first.** Two choices: "One session" (the default; the newest session is picked, and the person may pick another) and "All projects" (`projects: "all"`, no session list). One session sends exactly one project and one session: the picked session's own project and that session id.
  - **Deny** removes the pairing with no scope. **Revoke** asks for confirmation, then removes the grant at once; the client must pair again.
  - **Reads, no push.** The lists are read on appear, on pull, and every 5 seconds while the Connections screen is on screen. The timer belongs to that screen's task and stops when the screen goes away. No notification routing is added (`AppViewModel+Gateway.swift` is unchanged).
  - **Errors.** The five methods use the existing `GatewayError` (a JSON-RPC error keeps its code and the gateway's text; a dropped connection and a wrong answer shape are named). A failed approve, deny or revoke keeps the row, reads the lists again so a closed pairing drops out, and shows the gateway's text.
  - **Local state.** A row the screen approved, denied or revoked does not return on a read that was already in flight.
  - **Entry.** One toolbar button on the gateway home (the link icon, `gatewayConnections`), shown only when the selected server is the gateway. The toolbar is built in `ACPCode/ContentView.swift` (`SessionListPage`), so the hook is there, next to the New Project button (D-099 app side).
- **Reason:** The owner approves each client on the phone, with the same tap-and-confirm rule as tool approvals (D-031, D-009). A scope choice made before Approve means the default cannot grant more than the person saw. Polling while visible avoids a new notification path until the owner asks for one.
- **Limits.** The grant list shows counts for projects and sessions, not names: the grants carry ids only. The pairing code is the only check that the page and the phone are talking about the same request; the gateway checks it on approve. Error codes for a pairing that expired before the tap are not in contract C5; the screen shows the gateway's text as sent.

## D-098 Public exposure of the connector: Caddy site on 443, launchd templates, config example

- **Decision:** The connector is exposed through a second Caddy site on TCP 443 under the host name in `CONNECTOR_HOST`. It has no `client_auth` block and no `tls internal`. It forwards only seven exact paths to `127.0.0.1:8789` and returns 404 for everything else: the two `/.well-known/oauth-protected-resource` forms (root and `/mcp` suffix), `/.well-known/oauth-authorization-server`, `/register`, `/authorize`, `/token` and `/mcp`. The phone listener (`deploy/Caddyfile`) is unchanged.
  - **File.** `deploy/Caddyfile.connector`. It is a separate file, added to the main Caddy config with a top-level `import` (integration added the line to `deploy/Caddyfile`, which is relative to that file). It is not a second Caddy process, because only one process can bind 443.
  - **Why no client certificate.** The Claude client cannot present one. The grant bearer token from the pairing (D-095), the strict path list and the gateway's limits are the controls. The public site must not carry the phone's paths or port.
  - **Certificate.** Caddy's automatic public certificate for `CONNECTOR_HOST`. A private certificate is refused by the Claude client.
  - **Host name.** Read from the environment (`{$CONNECTOR_HOST}`), never written into the repo. The public name is the owner's.
- **Launchd.** Two templates under `deploy/launchd/`, not installed by any script:
  - `dev.acpcode.gateway.plist`: a LaunchAgent (user). The gateway needs the owner's Apple `container` session and project folders. `BOB_API_KEY` is loaded from a secrets file outside the repo, never placed in the plist. `KeepAlive` true, logs under `<stateDir>/logs/`.
  - `dev.acpcode.caddy.plist`: a LaunchDaemon (root), because binding 443 needs root on macOS. `XDG_DATA_HOME` and `XDG_CONFIG_HOME` point under the owner's folder, so the certificate state is not in `/var/root`. `CONNECTOR_HOST` is set here.
- **Config.** `gateway/config.mac.example.json` gains the `connector` block from C6 with `enabled: false`. The gateway config parser does not reject unknown top-level keys (it checks only `push.*` and `limits.*` keys). With D-095 merged, the block is now parsed and validated (`connector` keys, limit ranges, `publicOrigin`). Integration also set the example's `listen.port` to 8788, the phone listener's port (below).
- **Reason.** Keeps the public listener to the paths Claude needs and one 443 forward. Keeps the phone's mutual TLS intact. Moves the process controls into launchd so restarts after a crash do not depend on a login shell.
- **Limits.**
  - Port 80 is optional. Caddy can issue on 443 alone (TLS-ALPN-01). This was not tested on this Mac.
  - The spec's path-suffixed form `/.well-known/oauth-protected-resource/mcp` is in the matcher (integration, notes item 2), so Caddy forwards it. The gateway does not serve it and answers 404 (D-095 serves the root form only). The `WWW-Authenticate` challenge names the root form, which the gateway serves, so the challenge and the served route agree. A client that looks up the path-suffixed form first and gets 404 falls back to the challenge's root URL. The probe checks this.
  - The phone block in `deploy/Caddyfile` was changed at integration to `:8443` forwarding to `127.0.0.1:8788`, the plan's values (8787 is held by Hammerspoon on the test Mac). The live Caddy was not touched.
  - Caddy runs as root and the gateway as the owner. A root-owned Caddy log and data files under the owner's folder are expected.

## D-099 Review fixes to folder creation (D-091)
- **Date:** 2026-11-07
- **Decision:** D-091 stands: the request, the name rules, the parent rules, the registration and the audit are unchanged. Review found seven defects. These changes fix them.
  - **Parent pinned.** After the path checks, the parent folder is opened once (`os.Root`). The mkdir, the `0755` mode change, the post-create check and the rollback all work through that open folder, so a component swapped after the open cannot redirect them. The path is checked again after the open and must still resolve to itself, so a link swapped in before the open is refused with nothing made. A folder made in a parent that is then moved aside is removed again by the same call.
  - **A new folder must be a folder.** After the mkdir, anything at the name that is not a directory (a file or a link) is refused with `-32602` ("the new folder was replaced while it was made") and is left alone. Before this change a regular file at the name passed the post-create check and was registered as a project.
  - **Mode through the open folder.** The `0755` chmod follows no link out of the parent, so a link at the name cannot change the mode of a folder outside the roots.
  - **Rollback.** The folder this call made is removed only while it is still a directory and empty. A file or link at the name is never removed.
  - **Roots.** `_acpcode/projects/roots` lists a root only while it still exists and resolves to itself, each root once. Before this change a root removed after start was still listed.
  - **App.** Changing the root clears a refusal. A refusal is shown only when the name and the root still match what was sent. A second Create while one is in flight sends nothing (already the case; now tested).
- **Errors.** A refusal is `-32602`, as D-091 says. A failure of the system itself (the folder cannot be created, read or chmod'ed, or the store fails) stays `-32603` "internal error", because it is not a refusal of the request and nothing has changed when it happens. The text stays as in `projects_folder.go`.
- **Reason:** Each change closes a case where the gateway made, changed or deleted something outside what the owner asked for, or showed the person a refusal that no longer matched the form.
- **Limits.** This narrows the residual in D-091. A check and the open are still two steps, but a link swapped in between is caught by the second check. A process that can already write the parent can still move the open folder in the milliseconds after the open; the folder then made is the one this call created, and it is removed again when the path no longer resolves to it. This is the D-063 residual and is not closed. The gateway still never deletes a project or its folder.

## D-096 Connector tools, lean context summary, and `source: "claude"` audit
- **Date:** 2026-11-07
- **Decision:** Execution plan task D2 (contract C7, and the C6 limits in the tool path).
  - **Tools.** The five C7 tools now answer. `list_projects` lists the projects in the grant's scope, with name and folder basename only (never the full path). `list_sessions {projectId?}` lists sessions in scope, with the status (a running turn or a waiting approval overrides the stored status, as on the phone) and the C1 `usage` object where Bob has reported one. `get_context {sessionId}` returns the summary below. `send_prompt {sessionId, text}` and `get_turn {turnId}` return the done or running shape of C7. An out-of-scope session and an unknown session get the same refusal, so a grant cannot probe.
  - **Summary (`get_context`).** A JSON object of at most 1000 characters (the cap is enforced, and the oldest running-tool titles are dropped first if needed): `sessionId`, `project` `{name, folder}` (basename), `title` when set, `status`, `usage` (`{used, size, percent, left}`, with `percent` and `left` only when size is above 0; otherwise the string "not reported by Bob"), `runningTools` (the titles of the five most recent tool calls of the current turn that have no terminal update), `pendingApprovals` (the count of permission requests waiting for a phone answer), `stopReason` (the last turn's stop reason, when there is one), and `alwaysAllow` (true or false only when the gateway holds the session's MCP list; left out otherwise). The summary carries no prompt or output text. The session title is the agent's own, and Bob may derive it from the first prompt, as the title is in C7.
  - **Running tools** are read from the event log (C3): from the session's last `turn_started` event on, a `tool_call` with no later `completed` or `failed` update. Subagent work is not visible (H1). No schema change: a read-only `LatestEvent` query was added to the store.
  - **send_prompt path.** The prompt goes through the phone's own `session/prompt` path (`handleMessage` and `forward`), on a client that is not a socket. Its answer and its `session/update` messages come back to the turn. The reply is the agent's `agent_message_chunk` text for the session, kept up to 1 MiB and then cut to `maxResultChars` (`truncated: true` when cut). When the wait ends first, the answer is `{status: "running", turnId}`; `get_turn` continues the wait. The turn's client is detached and closed when the agent answers, so nothing more is queued to it. The phone's prompt path is unchanged: a phone prompt runs exactly as before and its audit line carries no source.
  - **Limits as enforced (C6), in this order.** (1) Scope: the session must be in the grant's scope. (2) Size: a prompt over `maxPromptBytes` is refused before it reaches the agent. (3) Hour: `promptsPerHour` per grant, sliding; an attempt that passes the scope and size checks counts, as D-095 designed. (4) Slots: one running turn per session, and `maxConcurrentTurns` overall. A refusal is a tool error with the plain reason. The slot is freed when the caller's wait sees the turn end, and otherwise when the turn ends. A finished turn stays readable through `get_turn` for one hour, and only by the grant that started it.
  - **Audit.** Each accepted prompt writes `connector_prompt` with `source: "claude"` and `grant: <grantId>`. Every line the turn writes (the `rpc` line for `session/prompt`, and the rest) carries the same `source` and `grant`, because the audit `Who` now holds them. The prompt text is never written to the audit.
  - **Errors.** A gateway-side refusal (the agent exited, the session is unknown) is a tool error. An agent error is a done answer with `stopReason: "error"` and the reply so far.
  - **alwaysAllow (owner decision 7).** A session whose MCP list has an `alwaysAllow` entry is allowed. **Risk, recorded as the owner chose it:** a connector prompt can run tools in those sessions without a phone prompt. Each such turn is audited with `source: "claude"` and the grant id. The tools name the flag in the summary so Claude can see it.
- **Reason:** Claude needs one prompt-and-wait path that matches the phone's, so a turn looks the same on the phone and in the audit. The limits run before the agent sees anything, and the summary stays small so Claude's context is not filled by the gateway.
- **Scope changes beyond the owned files (for the coordinator to check):** `gateway/internal/connector/connector.go` (two fields: `Options.Gateway` and `Connector.turns`), `gateway/internal/server/server.go` (one line: `Gateway: &connectorBridge{s: s}`), `gateway/internal/server/projects.go` (one line in `with`, which copies the source and grant), `gateway/internal/audit/audit.go` (`Source` and `Grant` on `Who` and `Fields`; written only when set), `gateway/internal/store/events_latest.go` (new file, one read-only query), and `gateway/test/connector.test.mjs` and `gateway/test/connector-limits.test.mjs` (one and four "not implemented" assertions updated to the implemented tools). The new bridge is `gateway/internal/server/connector_tools.go`.
- **Known limits.** The turn's client is a server-side object and holds no socket, so a turn whose agent never answers keeps its slot until the agent exits (the phone's prompts have the same wait). `alwaysAllow` is known only while the gateway holds the session's MCP list (the list sent since the gateway started, or on load), so it is omitted after a restart until the phone sends the list again. The usage numbers still depend on Bob's real `usage_update` shape (D-070).

## D-100 Connector on public TCP 8443, Caddy as a non-root LaunchAgent, DNS-01 certificate

- **Date:** 2026-11-08. **Task:** P1 (branch `feat/p1-public-8443`). Supersedes the port and root parts of D-098. D-098's no-client-certificate rule, the seven paths and the 404 rule stand.
- **Decision:** The connector is exposed on public TCP 8443, the same port as the phone's mutual-TLS site. Caddy separates the two by host name (SNI). Caddy runs as the owner's user from a LaunchAgent, not as root from a LaunchDaemon. The connector's certificate uses the DNS-01 challenge through a DNS provider plugin. Its API token is `CADDY_DNS_API_TOKEN`, loaded from the owner's secrets file and never stored in the repo.
  - **Files.** `deploy/Caddyfile` (global `auto_https disable_redirects`; phone block unchanged; the connector import), `deploy/Caddyfile.connector` (site `{$CONNECTOR_HOST}:8443`, `tls { dns PROVIDER {env.CADDY_DNS_API_TOKEN} }`, the same seven-path matcher, no `client_auth`), `deploy/launchd/dev.acpcode.caddy.plist` (LaunchAgent; `/bin/sh -c` loads the secrets file, as the gateway's plist does), `gateway/config.mac.example.json` (`publicOrigin` `https://your-public-name.example:8443`), `docs/MAC-SETUP.md` section 13.
  - **Port 80.** Caddy's HTTP-to-HTTPS redirect listens on port 80, which a non-root process cannot bind. `auto_https disable_redirects` turns that listener off. No client uses the redirect.
  - **Certificate.** HTTP-01 and TLS-ALPN-01 need public port 80 or 443, which is not forwarded. DNS-01 needs no inbound port. The provider module must be built in with xcaddy (`xcaddy build --with <module>`); the stock Homebrew Caddy does not include it.
  - **Origin.** `connector.publicOrigin` includes the port: `https://<host>:8443`. The gateway uses it as the MCP resource identifier. Whether Claude accepts a non-443 origin is unverified and is probe 7.0.
- **Reason:** No root process is needed. The router forwards only 8443, and no port below 1024 is used. The phone's listener is not changed.
- **Consequences.**
  - The phone's site shares the listener with the connector. Its client-certificate policy is SNI-matched, and the default (no-SNI) policy has no client auth. That default policy existed before this change, so the phone's TLS protection is unchanged. The HTTP 421 check for connections without SNI is also unchanged.
  - Port 80 is not used. Certificate renewal runs over DNS, so there is no inbound-port dependency.
  - The Caddy agent needs the owner's DNS provider token. A provider with scoped tokens should get a token limited to the zone.
  - The DNS provider token is a secret. It lives only in the owner's secrets file (mode 600), outside the repo.
- **Open.** Probe 7.0: whether Claude accepts a non-443 port in the connector URL. If it does not, the port choice comes back to the owner (443 needs root or a `pf` redirect). The `caddy-dns` provider name is a placeholder until the owner chooses a provider.
- **Path-suffixed metadata.** The matcher forwards `/.well-known/oauth-protected-resource/mcp` (owner decision 44). The gateway serves it too (D-101).

## D-101 Connector metadata: path-suffixed protected-resource URL, publicOrigin with a port, release race

Date: 2026-11-08. Task D3 (branch feat/d3-connector-metadata). Owner decisions 44 and 45 (part).

**Metadata URLs.** The connector serves the RFC 9728 protected-resource metadata at two URLs, with the same body:
`/.well-known/oauth-protected-resource` (root form) and `/.well-known/oauth-protected-resource/mcp` (path-suffixed form). The MCP 2025-11-25 authorization spec, section "Protected Resource Metadata Discovery Requirements", gives both forms and says that for an MCP endpoint at `https://example.com/public/mcp` the metadata may be hosted at `https://example.com/.well-known/oauth-protected-resource/public/mcp`. For `/mcp` that is `<publicOrigin>/.well-known/oauth-protected-resource/mcp`. The spec tells clients to use the `resource_metadata` URL from `WWW-Authenticate` when present, and otherwise to try the path-suffixed form before the root form.

**Challenge.** A 401 on `POST /mcp` names the path-suffixed form:
`WWW-Authenticate: Bearer resource_metadata="<publicOrigin>/.well-known/oauth-protected-resource/mcp"`, and for a rejected token the same value followed by `, error="invalid_token"`.

**Resource identifier.** The resource is `publicOrigin + "/mcp"`, kept exactly as configured, port included (for example `https://name.example:8443/mcp`). The spec's canonical-URI examples include `https://mcp.example.com:8443`. The `resource` parameter in `/authorize` and `/token` must match this string, with one trailing slash tolerated as before.

**publicOrigin validation (connector block only).** The value must be an https URL with a host, an optional port from 1 to 65535, and nothing else. A path (a trailing `/` included), a query, a fragment, user info, an empty port or a missing host is a config error. `--dry-run` reports it. The same validator now also applies to `connector.allowedOrigins`, which had accepted a trailing slash; Origin headers never carry a path, so this only rejects misconfigurations. The APNs `sandboxURL` and `productionURL` checks are unchanged (they keep the old validator).

**Race fix.** `sendPrompt` in the connector package inserted the turn into the registry and then set `rec.release`. A `get_turn` that found the record in that window read a nil release. The fix passes the release into `turnRegistry.add`, so the record is complete before it is inserted. The bridge's `StartPrompt` (server package) does not touch `release`; the defect was in the connector package.

**Consequences.** Clients that follow the spec find the metadata at the URL the challenge names. The root form stays for clients that use it. The phone listener serves none of these routes. Owner decision 44 is recorded here; decision 45's port-in-origin rule is recorded above.

## D-102 Project agent state on the gateway home
- **Date:** 2026-11-08
- **Decision:** Execution plan task B3 (contract C2, owner decision 47). The gateway home shows each listed project's agent state from `_acpcode/project/state {projectId, agent, since}`.
  - **Wire and decoding.** `GatewayProjectState.parse` (ACPClient, new file `Gateway/GatewayProjectState.swift`) reads the project id, the agent and the time. The four names `stopped`, `starting`, `running` and `stopping` decode to their cases. Any other or missing `agent` decodes to `.unknown`, which is never shown and clears a state already shown. A missing project id, or an empty one, is not a state.
  - **Routing.** `handleIncoming` sends the method to `handleGatewayProjectState` and returns, so the notification is not written to the log. The state is recorded for the selected server. The one live connection belongs to the selected server, so this is the server the notification came from. `_acpcode/event`, `_acpcode/git/changed` and the default path for `_acpcode/notice` are unchanged, and each has a test.
  - **Home model.** `GatewayHomeModel` keeps `projectStates` for the server it belongs to. A state for a project not on the list is ignored. A state that arrives before the first list of a server loads is held until that list answers, and kept only if the project is listed. The states clear when the server changes (`configure(serverId:)`, and a state from another server). A reconnect to the same server keeps them, because the gateway does not resend a state to a new socket.
  - **Header.** Each listed project header shows, after its unread count: "Running" with a small progress indicator, "Starting", "Stopping", or "Idle" for stopped. Nothing is shown while unknown. Accessibility labels are "Agent running", "Agent starting", "Agent stopping" and "Agent idle". The identifier is `gatewayProjectState.<projectId>`.
  - **Ownership of the home model.** `AppViewModel` owns the `GatewayHomeModel` (`lazy var gatewayHome`) and forwards its `objectWillChange`, so the session list page redraws as before. The view no longer creates its own `@StateObject`.
- **Reason:** The owner decided that the app shows live agent state on the gateway home. The model needs to receive the notification without the view, and the view needs to redraw when the state changes.
- **Limits.**
  - **No snapshot on subscribe.** The gateway sends a state only when it changes (C2). A project that is already running when the home opens, or after a reconnect, shows nothing until its next transition. A gateway snapshot on subscribe would close this. That is a gateway decision and was not made here.
  - **Attribution during a server switch.** The one shared connection is replaced on a switch. A notification that is still in flight from the old connection is attributed to the new selected server. This window is a few milliseconds.
  - **Progress is shown for running only.** Starting and stopping show words only.
- **Changes outside the owned list (for the coordinator to check at merge).**
  - `ACPCode/AppViewModel.swift`: `lazy var gatewayHome` with a forwarded `objectWillChange` (a private `AnyCancellable`), and a four-line case in `handleIncoming` that forwards `_acpcode/project/state` to `handleGatewayProjectState` and returns. A Swift extension cannot hold the stored property, and the router case lives in this file.
  - `ACPCode/ContentView.swift`: the gateway home's `@StateObject` becomes a computed property over `model.gatewayHome`, and the two `configure` calls in the gateway home task pass `serverId`. No session-row lines changed.
  - `ACPClient/AGENTS.md`: the `_acpcode/project/state` line says the app reads it now.

## D-103 Design tokens, status pill and accessibility quick wins (iPad and UX phases 7.0 and 7.1)

Status: accepted for phase 7.1 (partial, see scope).

Decision:
- Colour, type and spacing tokens live in `ACPCode/Fork/Design/`. Status colours are a pure table (`ForkTokenTable`) with four appearances (light, dark, light and dark with Increase Contrast). Surfaces and text use system semantic colours. The tokens are code, not asset-catalog colour sets. The table is pure Swift, so the same values feed the unit tests and the contrast harness.
- Text needs 4.5:1 and glyphs 3:1, on `surface.row` and `surface.grouped`, with the status fill (12% light, 16% dark) composited on the surface. Tests resolve real UIKit colours per trait collection.
- Light values were changed from the plan's candidates. The plan's approval (#965500), error (#C02018) and ok (#1E7A3C) values pass on the white row surface but fail on the grouped surface (4.44, 4.49, 4.13). Replacements: running #0057B8, approval #7A4300, error #A31A12, ok #176433, neutral #5C5C62.
- The status pill carries a glyph and a word. Error reads "Failed" (plan 3.5), not the current "Error" in `GatewayStatusBadge`. Idle has no pill.
- Session row (`SessionRow`, ACP sessions) shows the pill for the streaming session. Its row label is built by one testable function.

Scope of phase 7.1 in this decision: session row, status pill, the composer and toolbar controls of `SessionDetailView` and `CodexSessionDetailView`, and the git branch chip. Other token uses (send-button ink, `SessionCardStyle`, connection pill, New Session states, `GatewayStatusBadge`) are deferred. `GatewayStatusBadge` is in `GatewayHomeView.swift`, which another task owns.

## D-104 Project state snapshot on listing (G2)

Date: 2026-11-08. Branch `feat/g2-state-snapshot` (from `31cf6de`). Extends D-092 (C2).

- A socket that calls `_acpcode/projects/list` or `_acpcode/sessions/index` gets one `_acpcode/project/state` for each project it lists, with that project's current agent state. A project no agent has run for is `stopped`. Same notification shape as C2.
- The snapshot is sent before the listing's response, not after it. The handler runs before the response is written, and a hook after the response would need a change in `server.go`, which this task does not own. The phone app buffers states that arrive before its list loads, so either order is handled. If strict ordering after the response is wanted, it is one line in the reply path of `server.go`.
- A snapshot is not rate limited and does not count toward the 2-per-second limit of transitions. It does not change the change-only rule: it does not touch the last state sent to the sockets.
- A snapshot is read under the same lock as the transition broadcast, so it is never older than a broadcast sent before it.
- A snapshot is never written to the event log and never audited. The audit still records real transitions only.
- `since` is when the gateway last saw a transition. For a project that no agent has run for since the gateway started, it is the time of the listing.


## D-105 Git at project creation, git credential profiles, and the push path
- **Date:** 2026-11-08
- **Decision:** Builds the two steps that `git-security.md` (section 5) and the git UI note proposed, without the app. Scope: gateway only.
  - **Create (v1).** `_acpcode/projects/create` takes three optional fields: `gitInit` (bool, default false), `gitRemote` (https URL) and `credentialId`. They are accepted only with `createFolder: true`, since a git init in an existing folder could touch a repository the owner did not choose: any of them with a path-based create is `-32602`, and `gitRemote` needs `gitInit`. Every check runs before the folder is made. The remote must be `https://`, with no user name or password, no port, query or fragment, a repository path, ASCII only with no spaces or control characters, at most 2048 characters, and a host on the allow-list `git.hosts` (config; default `["github.com"]`). `credentialId`, when given, must name a profile whose host is the remote's host. The folder gets `git init -b main` and `git remote add origin <url>` through the runner, one-off with `--network none` (D-034). Nothing is fetched or pushed. A failure after the folder was made removes the `.git` this call made, the folder (only while empty) and the project home (`rollbackNewFolder`). The result has `git: {initialized, remote, branch, unborn}`. A new repository reports `branch: ""` and `unborn: true`, so it is not mistaken for a detached HEAD. The field `unborn` is added to the three the owner named.
  - **Credentials (v2).** `_acpcode/git/credentials/list` returns `{credentials: [{id, name, host, createdAt, hasSecret}]}`. `set {id?, name, host, token}` returns `{id}` only. `delete {id}` returns `{}`. The host must be on the allow-list, and an existing profile keeps its host. The token is 1 to 4096 bytes with no space, control or non-ASCII character. A refusal never repeats the token.
  - **Storage.** The token is a file `<stateDir>/credentials/<id>`, mode 0600, in a folder of mode 0700. `<id>` is 12 hex characters, so it is a safe file name. SQLite gets one table, `git_credentials (id, name, host, created)`, in schema version 7. It has no token column. The owner's instruction chose a file over the Keychain, which the UI note had proposed; the reason is that the gateway runs under launchd and option 2 of `git-security.md` is the chosen storage. Reading a token back is not possible through any method.
  - **Secure connection.** `set` is refused with `-32000` unless the connection is secure. The gateway listens on loopback only (FR-2), so a direct connection is loopback-only and is allowed. Behind Caddy, with `trustProxy` on and a loopback peer, the proxy's `X-Forwarded-Proto` decides: a connection the proxy reports as anything but `https` is refused. "verify": Caddy sets this header by default; not checked on the host.
  - **Audit.** `git_credential_set` (credential id, host, reason `created` or `updated`), `git_credential_deleted` (id, host), `project_git_init` (project, reason `remote` or `no_remote`), `git_push` (project, credential, host, reason `pushed`, `refused:<why>` or `failed:<why>`), `git_push_secret_override`. The audit line has an optional `credential` and `host` field, and never a token, a name or a URL with credentials.
  - **Push (v2).** `_acpcode/git/push {projectId, credentialId, branch?, confirm: true, allowSecretFiles?}` returns `{pushed, branch, commit, remote}`. `confirm` must be the JSON value `true`. The push runs as four one-off containers, never in the agent's (`runner.oneOff`), and only the last has network access, on the default network (no `--network` flag; the none case is `--network=none` for podman and `--network none` for Apple). (1) Config, no network: unset `credential.*helper`, `core.sshcommand`, `core.askpass`, `core.gitproxy`, `url.*.insteadof`, `url.*.pushinsteadof`, `remote.*.pushurl`, `http.*proxy`, `http.*extraheader` and `include*`; read HEAD, the branch commit and every remote URL; hash `.git/config`. Every remote URL must pass the remote rules, and `origin` must be on the credential's host. (2) Names, no network: every path in the commit's tree and history (`ls-tree` and `log -m`, NUL-separated). A name the deny-list would hide (D-035, D-050) refuses the push. (3) Content, no network: `git grep` of the tree for a `-----BEGIN ... PRIVATE KEY-----` header. (4) Push, default network: the config hash is checked again, so a change since step 1 stops the push; then `git push <origin URL> <commit>:refs/heads/<branch>`, with no force and no named remote. The token reaches step 4 only as `ACPCODE_GIT_TOKEN` in the runner CLI's environment, passed with `-e NAME`. Git reads it through a one-shot `GIT_ASKPASS` script in a private folder under `<stateDir>/push-tmp`, mounted read-only into that container only; the script holds no token and the folder is removed when the push ends. `allowSecretFiles: true` lets the push go on and is audited.
  - **Limits, stated.** Content is scanned at the pushed commit's tree only; names are scanned over the whole history reachable from it. The name rules match `.env.example` and any name with `secret` in it: a false refusal is accepted. The push container's network is the Podman or Apple default network, which can reach any host. The push runs on the host only with the test runner. Not verified: a real push to github.com; Apple container's `-v ...:ro` and default-network behaviour (verify on the Mac); whether a token in the runner CLI's environment is visible to other processes of the same user (the same is true of today's secrets). No UI in the app: the phone can call the methods, but the credential picker, the Git section of the create sheet and the Push action are not built.
  - **Extensions.** `extensions` is unchanged. Clients detect the methods by calling them, not from `initialize`.
- **Reason:** The owner asked for create-time git, write-only credentials, and a push that cannot run in the agent's container, cannot send a token through argv, cannot follow a repository's own config, and cannot publish a secret file by accident. The four-container split keeps every step that reads repository content, and every step that touches the config, off the network. The config hash check closes the window between the config step and the push: a repository that Bob can write cannot change the config after it has been checked. Refusing a create with a bad remote before the folder exists means a typo leaves nothing behind.
- **Tests.** `internal/server/git_init_test.go` (remote rules, init, rollback with a failing remote step, neutralize on a hostile config, push refusals, the secret scan, the secure-connection rule); `test/git-init.test.mjs`, `test/git-credentials.test.mjs`, `test/git-push.test.mjs` (wire; `fake-podman` records the network and arguments of each container). Two store tests pinned schema 6 and eight tables; they now pin schema 7 and nine tables, and their downgrade steps also drop `git_credentials`. An existing server test called `createProject` with three results; it now takes four.

## D-106 Stop a turn or a project's agent, flag stalled turns, and reap leftover containers
- **Date:** 2026-11-08
- **Decision:** Builds the session-kill design in the approved research note (session-kill.md, sections 1 to 3 and 5), for the gateway only. The app's stop controls and the phone-side cleanup are separate work. Supersedes nothing; it changes the idle rule of D-032 for stalled turns only.
  - **Stop method.** `_acpcode/sessions/stop {sessionId, scope: "turn"|"agent", force?}` returns `{outcome, stoppedSessions}` (SPEC 6.2 has the full contract). Scope `turn` sends `session/cancel` for the session, and waits up to 10 s (fixed, not configurable) for the prompt to end. The owner decided the stop is manual: the gateway never cancels or kills a turn by itself. Scope `agent` cancels every running prompt of the project, ends each open prompt as cancelled with `turn_ended {stopReason: "cancelled", stopped: true}` (no push: a turn the person stopped does not notify), cancels open approvals with `answered_by: "stop"`, terminates the agent (SIGTERM, then SIGKILL after the kill grace), removes the container by name after the process has exited (`podman container exists` and `podman rm -f -t 0`; Apple: `container list` then `container delete --force`), and waits for the agent to be stopped.
  - **Force gate.** Scope `agent` is refused with `-32001` (`busy_elsewhere`, listing the other sessions and their status) while another session of the project has a turn running or an approval open, unless `force` is true. The refusal changes nothing. Scope `turn` never touches another session, so it has no gate.
  - **Idempotency and races.** Every outcome is read under the project's agent lock. A stop that arrives while the agent is starting or stopping waits for the state to settle, then answers `not_running`, so two concurrent stops give one `stopped` and one `not_running`. A forward waits while the state is stopping (D-032), so no prompt reaches the dying agent.
  - **A cancel before the prompt is written.** A turn is pending from the moment the gateway logs it, but the start snapshot (D-036) runs before the prompt is written. A cancel written in that window would reach the agent before the prompt and be ignored. The stop therefore records a cancel that is asked for before the write, and the forward sends it right after the prompt (`promptWritten`). The wire suite found this (a cooperative cancel ran to the end of its reply).
  - **Stall flag (`sessions/index`).** `stalled: true` on a running session whose last event this process saw more than `limits.stallSeconds` ago (default 600, an integer of 1 or more), with no approval open for the session. `lastEventAt` is the stored `lastActivity` (the time of the session's last logged event), which does not change across a restart; the stall clock is in memory and counts every agent line for the session, so it can be a little later than `lastEventAt`. Nothing acts on the flag except the idle rule below.
  - **Idle rule (changes D-032).** A pending turn that is stalled does not keep the project awake. Other pending requests, and any open approval, subscriber or reload, keep the old rule. So a hung agent is idle-stopped after `limits.idleSeconds`. Before this change a hung turn refreshed the project's activity at every check, so a hung agent never stopped. A stalled turn still counts as busy for the session close (D-032), so a live session is never closed under a running turn.
  - **Reap at start (leftover containers).** At a project's start, a container named for the project is removed when this process has not dealt with leftovers since the last agent exit (`reapDone`, reset on every exit), and no agent of this process tracks it. Audit `container_reaped` or `container_reap_failed`. The host runner has no container and does nothing. Without this, a container that survived its CLI (the kill grace is SIGKILL on the CLI only, and `--rm` acts on the container) holds the name, and every later start fails with "agent failed to start" (D-032, unfixed until now).
  - **Audit.** `session_stop` (project, reason `<scope>:<outcome>` or the refusal text), `session_cancel` (reason `stop`), `agent_stop`, `container_removed`, `container_remove_failed`, `container_reaped`, `container_reap_failed`. No prompt, token or output.
  - **Not done, stated.** (1) The stop does not write tool calls as failed, so the running strip (D-094) clears only when `turn_ended` arrives, which it does. (2) No `session_stopped` gateway event to subscribers; subscribers see `turn_ended` with `stopped: true`. (3) An open elicitation (D-090) is dropped with the agent and is not declined. (4) A pending non-turn request (for example a `session/load` that hangs) still keeps the project awake: only turns are judged stalled. (5) Idle stops do not remove a container that survives its CLI; the next start does, because every exit sets `reapDone` false. (6) The stalled flag is per process: after a restart the index shows the stored status and no stall. (7) Apple `container list` lists running containers only, so a stopped leftover with the name is not seen (verify on the Mac).
- **Reason:** The owner has to be able to end a hung turn, and the gateway has to stop being kept busy by it. Cancel first, then stop the agent, keeps the agent's state for a turn that can still be cancelled, and removing by name stops a container from holding the project's name after its CLI is gone. A stalled turn is a flag, not an action, because a long build can be quiet for minutes.
- **Tests.** Go unit tests (`internal/server/stop_test.go`): the stall rule, the idle rule over pending requests, the turn-stop outcome, the agent-stop outcome, the reap decision, the busy-elsewhere data. Wire (`test/stop.test.mjs`, 12 tests): cooperative cancel and a repeat stop; a hung agent with turn-stop `still_running` then agent-stop `stopped` and the name freed before the answer; refusal with `busy_elsewhere` and then `force`; two concurrent stops; the stall flag; an approval is not a stall; the idle stop of a hung agent (R3); the unknown session and a bad scope; idempotent stops; the next prompt after a stop; the leftover reaped at start; an agent that ignores SIGTERM. The fake podman now has `container exists`, `rm -f` (stops the recorded process) and an ignore-SIGTERM mode (`FAKE_PODMAN_IGNORE_TERM`); the fake agent has `ACPCODE_TEST_HANG` and `ACPCODE_TEST_IGNORE_TERM`.
- **Config.** `limits.stallSeconds`, default 600, positive integer. The example configs are unchanged; the default applies.

## D-107 The gateway owns a global MCP server list; sessions enable entries by id
- **Date:** 2026-11-08
- **Decision:** Reverses D-084 for the gateway-owned list only. D-084 stays for the phone's own list, which still holds servers only the phone knows and is still sent in `session/new` and `session/resume`. The rest of this entry is new.
  1. **The list.** `<stateDir>/mcp-servers.json` holds each entry's id, name, transport (`http` or `stdio`), URL (http) or command (stdio), `defaultEnabled` and creation time. `<stateDir>/mcp-secrets.json` holds the secret values (header values, stdio arguments and environment values) per entry id. Both are mode 0600, written atomically with `mcpconf.Write`, and read on every use (`internal/mcpservers`).
  2. **Admin edits.** The Mac admin uses `acpcode-gateway --config <file> mcp-server list|put|delete [id]` on the gateway host. `put` reads one JSON entry on stdin and never prints a secret. No socket can change the list: `_acpcode/mcp/servers/put` and `delete` are refused for every client, the phone included, with `-32001` and `data.reason: "admin_only"`. The tokens carry an identity and a device, not an admin flag, and a loopback check cannot tell the Mac apart because Caddy also connects over loopback. So the host command is the only admin path.
  3. **Phone methods.** `_acpcode/mcp/servers/list` returns `{servers: [{id, name, transport, url?, defaultEnabled}]}`: no secret, no command, no argument, no header name. A URL with a query or credentials is shown as scheme and host only. `_acpcode/mcp/servers/setEnabled {sessionId, ids}` returns `{sessionId, enabled, closed}`. It is refused with `-32001` `reason: "turn_open"` while a turn or an approval is open in the session. Otherwise it stores the set and, if the session is live in the agent, sends `session/close`, so the session's next prompt loads with the new set. An unknown id or session is `-32602`.
  4. **Per session.** A `session/new` may carry `_meta["acpcode/mcpEnabled"]`, a list of ids (at most 32, 32 lowercase hex digits each). The gateway checks the ids before routing: an id the list does not hold is `-32602` and no agent sees the request. With no such key, the session takes the entries with `defaultEnabled`. The gateway removes its own `_meta` key before forwarding, and removes `_meta` too when nothing else is in it. After the agent accepts the session, the set is stored in schema 8 table `session_mcp` (one row per enabled id, removed with the session).
  5. **What the agent receives.** Each session request's `mcpServers` is the phone's own entries first, then the resolved gateway entries: http as `{type: "http", name, url, headers}`, stdio as `{name, command, args, env}`. A gateway entry whose name a phone entry already uses is dropped and audited (`mcp_missing`, reason `name_in_use`). A session's `session/load` or `session/resume`, and the gateway's own load after an idle stop, restart or close, read the set from the store at that moment, not from memory. So a restart keeps each session's set.
  6. **A removed entry** is dropped from the forwarded list and audited as `mcp_missing` with the id only. It never fails the session.
  7. **Secrecy.** Header values, stdio arguments and environment values appear in the agent's requests and nowhere else: not in a response, the list, the store, the event log or the audit log. The wire suite (`test/mcp-servers.test.mjs`) checks the list, the audit log and the session responses. Commands are not in the list, so a phone never sees one.
  8. **Put refuses what the list must not hold:** credentials or a query or fragment in a URL (a secret goes in a header), an http URL to a non-loopback host, a header value with a line break, a stdio entry with a URL, a duplicate name, more than 32 entries. Refusals name the field, never a value.
- **Mechanism, and why.** Per-session control uses the ACP session request's own `mcpServers`, not a file. Bob reads its MCP configuration per home and per project (F-16), so a file is shared by every session of a project and cannot give two sessions in one project different sets. Session-level servers are what F-23 shows Bob connecting on a resume with a changed list. The gateway never writes a gateway entry into `mcp.json`, so an entry that is off for a session is simply not sent, and it does not depend on any file.
- **Proof.** The wire suite runs two sessions in one project against the fake agent, which appends every `session/*` request to a log: the first session's `session/new` carries the first set, the second carries the second, and a session with no ids carries the defaults. The restart test shows each session's own set on its next load after a restart. The removed-entry test shows the dropped id and an unaffected turn.
- **Not proven.** Bob 2.0.9 has not been run with this list. The evidence is the F-23 probe and the fake agent. Two cases stay open: (a) whether Bob starts only the servers in a session's list when a server is also enabled in `~/.bob/settings/mcp.json` or `<project>/.bob/mcp.json` but absent from the session list (P1e shows a session entry overrides a disabled file entry; the reverse case was not tested). Servers a file lists still load in every session of that home or project, and the gateway cannot turn them off per session. (b) Whether Bob's own startup of a stdio server behaves as for the phone's entries. Live checks belong in RESULTS.
- **Known limits.** The CLI and the running gateway are separate processes with no lock between them: two admin writes at once can lose one change, though each file write is atomic. The `setEnabled` close is written after the gateway's lock is released, the same as the idle close (D-032), so a prompt sent at the same moment can race it. The gateway reads the files on each use, so an admin change needs no restart and reaches a session at its next load.
- **Schema.** Version 8 adds `session_mcp`. Migration tests that simulate older databases drop the new table as the earlier tables are dropped.
- **Config.** No new config key. `mcp-servers.json` and `mcp-secrets.json` live in `stateDir`, next to `gateway.db`.

## D-108 The owner accepts ungated writes for oh-my-pi (amends D-009 for omp only)
- **Date:** 2026-11-10
- **Decision:** The owner accepts that `omp` may write and edit files inside its container without a phone prompt. This amends D-009 for `omp` only. Bob and every other agent keep D-009 unchanged: the gateway never approves a tool call, and the phone decides each one.
- **Why:** In ACP, `omp` asks for approval only for bash, destructive edit, delete and move (oh-my-pi 18.18.3 source). Plain writes and ordinary edits are not in that path, although its docs say they are. The owner chose to accept that gap rather than block omp on the approval-matrix probe.
- **What stays in force:**
  1. `omp` is not in the shipped config. Enabling it is a separate owner config change.
  2. Phone-supplied MCP servers are refused for `omp`. The acceptance does not cover them.
  3. Repo-side agent config (`.omp/`, project `opencode.json`, and the rest) is disabled for `omp` through env flags and the overlay.
  4. The project folder is mounted read-write, so an ungated write can plant files that run later on the Mac (`.git/hooks`, `.envrc`, `.vscode/tasks.json`). The owner accepts this risk.
  5. The approval-matrix probe (plan Phase 0, P0.3) has not run yet. It needs a model key and must be recorded in RESULTS before `omp` runs on a real folder.
- **Source:** the owner's answer to the plan's blocking question B1, given in chat on 2026-11-10 (plan-final.md section 8).

## D-115 Phone file upload into a project folder: one message, project root, no overwrite
- **Date:** 2026-11-13
- **Decision:** The phone uploads one file into a registered project's root folder, so the agent can read it through the project's bind mount (D-085). Two methods, both answered by the gateway (D-024) and neither starting an agent:
  - `_acpcode/files/upload {projectId, path, contentBase64}` returns `{path, bytes}`. `path` is one file name, not a path.
  - `_acpcode/files/stat {projectId, path}` returns `{exists}`, and for a name the upload would accept that is a regular file, also `size` and `sha256` (up to 8 MiB). A secret name, a link, or a folder is never hashed.
- **Limits and names:** the decoded size is at most 8 MiB (a constant; the base64 string at most 11,184,812 characters, checked before decoding). Whitespace in the base64 is refused, and decoding is strict. A name is 1 to 64 bytes of the folder-name rule (D-091: ASCII letters, digits, space, dot, hyphen, underscore; no leading dot; no leading or trailing space), with an extension from png, jpg, jpeg, gif, webp, heic, pdf, txt, md, csv, json. `AGENTS.md`, `CLAUDE.md` and `opencode.json` are reserved in any case (D-108). A name that matches the built-in secret list or the project's deny-list (D-050) is refused.
- **Writing:** a name that exists in any form (file, folder, symbolic link, even a dangling one) is refused and nothing changes. Otherwise the bytes go to a temporary name created with O_EXCL at mode 0644, are flushed, and are hard-linked to the final name, so a name that appears in the meantime is never replaced. The temporary name is removed, and the folder is flushed. The folder is opened with os.Root, so every step stays inside it.
- **Folder:** the folder must exist, its realpath must be inside a configured root, and it is never recreated. A missing folder is refused with "the project folder is missing".
- **One at a time:** one upload per project is in flight. A second one is refused with -32000 "an upload to this project is already in progress".
- **Audit:** `file_uploaded {project, path, bytes}` and `file_upload_refused {project, path when the name is valid, reason}` from a fixed set (name, type, reserved, secret, exists, too_large, bad_base64, missing_folder, outside_root, busy, write). No content, base64, hash or absolute path is ever written.
- **Reason:** the owner chose to write uploads into the project folder (option 1). The research agents compared a single message with chunked upload and an HTTP upload on the files host; the critic chose the single message, because an oversize frame closes the whole socket (16 MiB, guard.go) and an HTTP entry would be a second write path outside D-062. The 8 MiB cap keeps the encoded frame well under the frame limit. The no-clobber link step is the answer to a race between the name check and the write.
- **Not decided here:** overwrite (refused in v1; a replacement with confirmation is a later option); a subfolder (root only in v1); Photos-library import (not in v1); and whether a file in the root is shown to the agent as an instruction file beyond the three reserved names (verify against Bob's loader).
- **Verified:** Go unit tests for the name and type rules, the size cap, the no-clobber write (including a dangling link), mode 0644, and the one-upload lock; a mutation that replaces the link with a rename fails the no-clobber test. Wire tests (`gateway/test/files-upload.test.mjs`, 8 tests): the happy path with mode and audit, each refusal's fixed text, an existing name, a symbolic link, bad base64 and an oversize decode, a missing folder, stat, and the stat hash matching an upload.
## D-109 Slide-over session drawer and Projects view on iOS
- **Date:** 2026-11-10
- **Decision:** On iOS the open session fills the main area, and a round menu button at the leading edge replaces the back button. The session list is a drawer that slides in from the left, opened by the menu button or an edge drag, over a dimmed scrim, with width min(0.86 x screen width, 380 pt). It starts open at cold launch when no session is open, and choosing a session or project closes it. A gateway server gets a Projects view in the main area (project list, empty state, New project, and a project screen with its sessions and New session) instead of a sheet, and the Projects row is shown even with no projects. Other servers show a "No session open" view when nothing is open. `navigationPath` stays the source of truth for the main area. macOS keeps its split view. Reduce Motion fades the drawer instead of sliding it.
- **Why:** A sheet put the projects behind a modal. A drawer keeps the session list one tap away while the session stays full width. The layout rules are pure functions (`DrawerLayout`), so they are unit-tested without a view.
- **Status:** unit tests pass. Verify: gestures and layout on a device, VoiceOver, and the macOS build.

## D-110 Project image carries a base toolset
- **Date:** 2026-11-10
- **Decision:** `deploy/bob-project.Containerfile` adds a base toolset, installed system-wide so it works with the per-project HOME the gateway mounts: bash, curl, wget, jq, ripgrep, less, unzip, zip, xz-utils, openssh-client, procps, findutils, sed, gawk, make, patch, file and tree; build-essential, pkg-config and libssl-dev; python3, python3-pip, python3-venv and python-is-python3 (Python 3.11 on bookworm); corepack for pnpm and yarn; Go 1.27.3 at `/usr/local/go`, with its SHA-256 checked for amd64 and arm64; and Rust 1.99.1 with rustup 1.29.3 (minimal profile, clippy, rustfmt) at `/usr/local/rustup` and `/usr/local/cargo`. At run time `RUSTUP_HOME=/usr/local/rustup` is set, `/usr/local/cargo/bin` and `/usr/local/go/bin` are on PATH, and `CARGO_HOME` is unset so cargo uses `$HOME/.cargo`. `PIP_BREAK_SYSTEM_PACKAGES=1` relaxes Debian's PEP 668 marker for pip only, so `pip install --user` works in the per-project home. Bob stays pinned to `@ibm/bob@2.0.9`, uid 10001, `WORKDIR /work`, `ENTRYPOINT ["bob"]`. `deploy/verify-project-image.sh` runs the image as the gateway does and checks each tool and one piece of real work per language.
- **Why:** The agent's work needs compilers and language runtimes, and the bind-mounted HOME hides anything installed under `/home/bob`, so every toolchain goes system-wide. The image grows from 139 MB to 510 MB.
- **Status:** verify. Built and checked on the Mac with Apple `container` as `localhost/acpcode-bob:2.0.9-tools1`. The Podman path, the amd64 build and a real Bob session with this image are not tested. The gateway config still names the old image.

## D-111 Approval notifications carry a short tool summary (amends D-038, FR-23, NFR-11 for approvals)
- **Date:** 2026-11-10
- **Decision:** An approval push is built by `push.BuildApproval`. Its body is `Approval needed: <summary>`, where the summary is the tool call's title with a verb from its kind, with line breaks turned into spaces and cut to 80 characters on a character boundary. The payload has category `APPROVAL` and a 512-byte limit. Turn-ended and session-failed pushes are unchanged (256 bytes, no summary). The app registers the `APPROVAL` category with no actions, so no notification can answer an approval (D-009). The app also posts a local notification for an approval that arrives over the live connection while the app is in the background, unless remote push is registered for that server or notifications are not allowed. It never asks for permission, and removes the notification when the approval closes. There is no watch app: Apple shows iPhone notifications on a paired Apple Watch when the iPhone is locked or asleep.
- **Why:** The owner asked that the notification, on the phone and the watch, says what is being approved. The title and kind are the smallest useful detail; file content, prompts and tool output stay out.
- **Known gap:** the gateway skips the APNs push to a device that is subscribed to the session. A backgrounded app with a live socket then gets no remote push, and the local one is suppressed because remote push is registered. The owner has not yet decided which rule to change.
- **Status:** verify. No device, paired watch or real APNs was used.

## D-112 Model selection for ACP servers that offer it
- **Date:** 2026-11-10
- **Decision:** An ACP agent can offer models in two ways. (1) A session config option with category `model` (or id `model`) is shown as the model picker, with the label "Model"; when both forms exist the config option wins, so a session never shows two model pickers. (2) A `models` object (`availableModels`, `currentModelId`) on `session/new` and `session/load` results is changed with `session/set_model`. The gateway forwards `session/set_model` unchanged, returns the agent's answer, and keeps the model the agent accepted so a later load of a live session reports it, the same as modes. The gateway never chooses a model. The picker is not disabled while streaming, as for modes.
- **Why:** The owner asked for model selection wherever the agent offers it.
- **Status:** verify. Neither `models` nor `session/set_model` was found in the upstream ACP schema files checked on 2026-11-10 (`schema/v1`, `schema/v2`, stable and unstable); form (2) follows the names agents have used and is untested against a live agent. Whether a session opened by `_acpcode/sessions/subscribe` receives the model list is not traced.

## D-113 All sessions in the drawer with an agent badge
- **Date:** 2026-11-10
- **Decision:** The iOS drawer lists the sessions of every connection the app already holds, newest first, each with a pastel badge for the agent builder (Bob, Claude, Codex, Gemini, opencode, oh-my-pi, Copilot, Qwen, Goose, or a stable hue from the name) and a line with the connection name. Sessions come from memory or the local cache; no connection is opened to build the list. A tap on another connection's session reuses the deep-link path, which selects that connection and then opens the session. For a gateway connection the project sections stay, and the other connections' sessions are listed below them. Folder grouping is unchanged.
- **Why:** The owner asked for one list of all agent sessions with a visual mark per agent.
- **Known limits:** the agent name comes from `initialize` in the current run and is not stored, so a connection that has not connected since launch falls back to its server name, the Codex flag, or the unknown badge. Session lists of a non-selected gateway are not cached, so they do not appear.
- **Status:** unit tests pass. Verify: the list and badges on screen with more than one connection.

## D-114 Settings panel holds connections and MCP servers
- **Date:** 2026-11-10
- **Decision:** Settings is a sheet with a round close button and grouped cards: Connections, MCP servers, Agent, App and Developer. Connections lists every server, with a status dot and a checkmark on the selected one. Each connection opens a detail screen with Use, Edit and Delete, plus read-only facts that show only whether a client certificate is stored, never a token, passphrase or key. Add and Edit reuse the existing `AddServerView`, and Delete asks the same confirmation as before. The MCP row pushes the existing `MCPServersView`. The Agent section appears only for a gateway and holds Claude connections and Git credentials. The existing menus and sidebar entries stay in place.
- **Why:** The owner asked for one panel where ACP connections and MCP servers are configured.
- **Known limits:** for a plain ACP server the MCP screen says its servers are sent when a session starts, but the app sends them only for a gateway. Skills and Usage are not linked because Settings cannot open them.
- **Status:** unit tests pass. Verify: the panel on screen, on iPad, and the macOS build.

## D-116 Several agents on one gateway, chosen per project
- **Date:** 2026-11-13
- **Decision:** The gateway config takes a `runners` map instead of one `agent` and one `runner.image`. Each runner has its own `command`, `envPassthrough`, optional `name` (default: its id) and `image`. `defaultRunner` names the runner a project gets when it names none; with one runner it may be left out. Ids match `^[a-z][a-z0-9-]{0,31}$`. A config with `agent` (and `runner.image`) still loads: it becomes one runner with id `default`. The `runners` form and `agent` cannot be mixed, and `runner.image` cannot be set beside `runners` (each runner has its own image). The runner `secretsFile` is only read in the single-agent form. The shared `runner` block keeps `kind`, `container`, `dns` and the container user.
  - **Projects.** A project records its runner in `projects.runner` (schema version 9). `_acpcode/projects/create` takes an optional `runner`: absent or null means the default; an unknown id or a non-string is `-32602`. `_acpcode/projects/list` returns `runner` on each project. The runner is fixed at creation.
  - **Start.** Each project's agent, its git commands and its one-off commands use that project's runner command and image. The container name is still `acpcode-<projectId>`, so a project keeps one agent at a time (D-025).
  - **Existing data.** A project with no runner (made before this change) is given the configured default once, at start, and keeps it (`AssignUnsetRunners`). At start the gateway refuses if any project names a runner the config does not list, and the error names the project. It never moves a project to another agent.
  - **Initialize.** The gateway's `_meta["acpcode/gateway"]` lists `runners` (id and name) and `defaultRunner`, even with one runner.
  - **Caches.** The initialize result from the agent is kept per runner. The default runner keeps the file name `agent-initialize.json`; other runners use `agent-initialize-<id>.json`. The phone's initialize gets the default runner's result.
  - **App.** The New Project sheet shows a Runner picker only when the gateway lists two or more runners, with the default selected. A project shows its runner name only in that case. A single-runner gateway looks the same as before.
  - **Not done.** A project cannot change runner later. Initialize shows one agent's capabilities (the default runner's), so an agent with different capabilities is not reflected per project.
- **Reason:** The owner wants one gateway to offer Bob and oh-my-pi, with each project using the agent it was made with. Fixing the runner at creation keeps a project's sessions with the agent that made them.

## D-117 Uploads: several files per send, 10 MiB per file, text, data, archive and non-macro Office types
- **Date:** 2026-11-15
- **Decision:** Supersedes the single-file part of FR-46 and the 8 MiB cap of D-115. Owner answers, 2026-11-15: accept the change to several files, raise the cap, and trust the uploaders (archives and Office files are allowed).
  - **Files per send.** The phone queues up to 20 files and sends them one after another, with no batch method and no gateway change to the sending rules. The gateway still allows one upload per project at a time. Up to 100 MB of private copies are held at once.
  - **Busy, refused, unknown.** A busy project (`-32000`) is retried up to 5 times, with a 2 s wait, and then the file is marked refused. Any other refusal marks that file and the queue goes on. An outcome the phone cannot confirm stops the queue, so a later file is never sent past a save the phone has not seen. The person checks it with `_acpcode/files/stat` first.
  - **Cap.** `maxUploadBytes` is 10 MiB decoded (13,981,016 base64 characters), inside the 16 MiB message cap (NFR-3). The same number is in `GatewayUploadRules.maxBytes` on the phone.
  - **Types.** Added to the allow-list: `yaml`, `yml`, `toml`, `xml`, `tsv`, `rtf`, `log`, `zip`, `docx`, `xlsx`, `pptx`. Still refused: scripts, HTML, SVG, macro-enabled Office files (`docm`, `xlsm`, `pptm`), binaries. The gateway does not extract an archive; the agent can. The owner accepted that risk.
  - **Recorded risk.** An archive can hold a `.bob/mcp.json` with `alwaysAllow` or a `.bob/skills/` file once the agent extracts it. D-089 already makes `alwaysAllow` a standing approval, so an upload is a new way to reach that. Revisit D-089 and D-115 before the upload path is used with a device other than the owner's.
- **Reason:** The owner asked for several files and archive types. Sending one file at a time keeps the gateway's single-upload lock and its no-overwrite rule unchanged.

## D-118 Session controls kept on the device
- **Date:** 2026-11-15
- **Decision:** Fix 1 of the 2026-11-15 plan. The phone keeps, per server and session, the `models`, `modes` and `configOptions` the agent returned at `session/new`. The record is the raw answer, changed in place when the person picks a model, mode or config value and the agent accepts it. It is parsed by the same parser as a live answer. The config options are now applied when a session is created in the app (they were not before). The store is `SessionControlStore` in UserDefaults, at most 100 sessions per server, the oldest dropped first. It never reaches the gateway.
- **Limit.** A session created on another device, or in Bob's CLI, has no record here, so its controls still do not appear. The owner chose to keep the state in the app and not to change the gateway's subscribe response (D-028 stays).
- **Reason:** A gateway session opened after a relaunch gets only `headSeq` from subscribe, so its controls were lost. Keeping the raw answer on the device restores them without waking the agent.

## D-119 Copy from a chat row: rendered text, shareable, one row at a time
- **Date:** 2026-11-15
- **Decision:** Fix 4 of the 2026-11-15 plan. A long-press Copy on a user prompt row and on an assistant text row copies that row's rendered text, the words shown without markdown syntax. Copy is per row, not per turn. The clipboard is set with no `localOnly` option and no expiration, so Universal Clipboard may share it. Empty text is not copied. Copy gives a success haptic, and each row has a VoiceOver "Copy message" action. Row heights and content hashes are unchanged.
- **Reason:** The owner asked for rendered text, one row per copy, and sharing between the person's devices. The earlier local-only setting was the default I chose; the owner changed it.

## D-120 Return sends the prompt, Shift+Return makes a new line, on iPad and macOS
- **Date:** 2026-11-15
- **Decision:** Fix 3 of the 2026-11-15 plan. In the prompt composer, a hardware-keyboard Return sends when the send action is enabled. Shift+Return inserts a newline. Return with the send action disabled inserts a newline, so a prompt can be drafted during a turn. Return during IME composition is left to the input method. Cmd+Return keeps its macOS menu shortcut. The composer on iOS is a `UITextView` wrapper, and on macOS an `NSTextView` subclass. Both use `PromptReturnKeyPolicy`, which is pure and unit tested. The on-screen keyboard is unchanged.
- **Not verified.** A hardware keyboard press has not been run in the simulator. The macOS build of the scheme stops in the ACPCodeLiveApproval target (macOS 13 availability errors in ApprovalIntents.swift), before the ACPCode target compiles. The two macOS composer files were type-checked on their own for macOS 14 and pass.
- **Reason:** SwiftUI's `TextEditor` inserts the newline before any key handler runs, so it cannot tell Return from Shift+Return.

## D-121 Markdown cache keyed by the entry's content hash and a theme version
- **Date:** 2026-11-15
- **Decision:** Fix 2 of the 2026-11-15 plan, the change the expected cause of the scroll cost. The markdown package cache keyed each lookup by hashing the whole message text and describing the whole theme, on every row configure. It now uses `ChatEntry.contentHash` and a theme version that the list increments whenever its theme changes. The thought theme is made once per theme version, not once per row. A signpost times the parse.
- **Not done.** The parse still runs on the main thread on a first configure. Moving it off the main thread waits for a trace that shows the parse dominates.
- **Reason:** The lead hypothesis from review (per-configure hashing and theme description on the scroll path). The change removes that work. Its gain is unmeasured until a trace on an iPad is recorded.

## D-122 A leaner runner: `runner.kind: "srt"` (Anthropic sandbox-runtime). Supersedes D-008 and D-051 for this kind only
- **Date:** 2026-11-22
- **Decision:** A new runner kind, `srt`, runs `bob acp`, git and the push commands as ordinary processes under `srt` (`@anthropic-ai/sandbox-runtime` 0.0.83, Seatbelt on macOS). There is no image, no VM and no DNS step. Podman and Apple `container` stay and are unchanged. Per process the gateway writes a settings file (0600, `<stateDir>/srt/`, written atomically, the one-off ones removed afterwards) and starts `srt -s <file> -- /usr/bin/env TMPDIR=<home>/tmp NODE_USE_ENV_PROXY=1 PATH=... /bin/sh -c 'cd "$0" && exec "$@"' <project> <argv>`.
  - **Reads:** denied for the gateway user's home, every project root, the state folder, `/tmp`, `/private/tmp`, `/var/folders` and `/private/var/folders`; allowed back for the project, its home and `runner.allowRead` (toolchains, e.g. `/opt/homebrew`). A sibling project, the database and the settings are unreadable.
  - **Writes:** the project folder and its home only. `.git/hooks` is never writable (srt's own rule). `.git/config` is writable only for git and the push commands (`allowGitConfig`), not for the agent, so the agent cannot plant a config that runs a program. `git init` passes `--template=`, so it copies no sample hooks.
  - **Network:** the agent gets `runner.allowedDomains` only (required, 1 to 64 lowercase host patterns, no IP literal, no bare `*`). Git gets none. A push command gets the git hosts only, and only when it needs the network. Node ignores srt's proxy variables unless `NODE_USE_ENV_PROXY=1`, so the runner sets it (Node 22.21 or later).
  - **Loopback:** `runner.allowLocalBinding` (default false) sets srt's `network.allowLocalBinding` for the agent's process only, never for git or push. On, the agent can reach every service on the Mac's loopback and bind local ports. It exists so an http MCP server on the Mac (D-019 allows `http` to loopback only) can work.
  - **Secrets:** unchanged rule (D-083): in the process environment, never in argv or a settings file. srt passes the environment through.
  - **Process control:** the agent and every one-off start in their own process group, and stop, idle stop and timeout kill the group, because killing `srt` alone leaves its children running. This also applies to the other runners' `terminate` where `Setpgid` is set.
  - **Git binary:** `/usr/bin/git` is a shim that starts `xcodebuild`; in the sandbox that costs about 3 s a call and a snapshot then misses the 5 s limit. The runner uses `/usr/local/bin/git` or the one in `xcode-select -p`.
  - **Working directory:** `srt` runs in the project's parent. It pins a literal `<cwd>/.git` as unwritable, so with the project as its directory `git init` could not create `.git`.
  - **Config checks:** `srt` is an absolute path outside the roots and the state folder (symbolic links followed, so the agent cannot replace the sandbox), `allowRead` entries are absolute with no globs and not `/`, unknown keys are refused. `weakerNetworkIsolation` (srt's `enableWeakerNetworkIsolation`) is an option, off by default.
- **Accepted weaker boundary (owner's decision, defaults taken):** the same user id, the same kernel, a Seatbelt profile and nothing more. D-008 and D-051 chose a container per project (separate user, separate filesystem, no host signal); this kind does not give that. A Seatbelt escape, a kernel bug, or anything reachable through an allowed read path or allowed domain is inside the boundary. Do not use it for an agent you do not trust more than the container allows.
- **Why:** an Apple `container` VM costs about 800 MB of host memory per running project on top of Bob, and about 9 s to start with 8 at once (NFR-15 not met). A sandboxed process adds only srt's own Node process (about 80 MB). Measured with 8 projects at once (RESULTS 2026-11-22, item 5): 3.3 GB tree RSS (2.7 GB footprint) against 6.2 GB for Apple, and a load median of 6.7 s against 9.2 s. NFR-15 (3 s p95 cold load) is still not met: the same 8 agents without srt load in 2.1 s, so the sandbox adds about 3 s to Bob's start. Bob itself is not smaller: `bob acp` reached about 1.9 GB RSS during a live tool turn under the host runner and under srt alike, so the saving is the VM overhead, not Bob's own memory.
- **Status:** verify. Items 2 to 5 of the test plan pass and item 6 passed in a shortened form; it becomes accepted when item 1 (a push to a real remote) passes and the owner is content with the shortened soak. Linux is out of scope. Tested on macOS 27, arm64, Node 24.5, srt 0.0.83, bob 2.0.9 (records in `docs/RESULTS.md`, 2026-11-22):
  - Go unit tests with a fake `srt` and live tests (`ACPCODE_TEST_SRT=<path to srt>`): filesystem confinement and signals, git has no network, `git init`, hooks and `.git/config`, and nine toolchain cases (`ACPCODE_TEST_SRT_TOOLCHAINS=1`).
  - `scripts/live-bob.mjs --runner srt`: 24 of 24 with real Bob. Bob needed `api.us-east.bob.ibm.com`, `bob.ibm.com` and `iam.cloud.ibm.com`.
  - Crash and orphans (item 2): no stuck lock; commands that Bob starts in their own process group are now signalled through the process tree, and a marker file reaps orphans after a gateway `SIGKILL`.
  - MCP (item 3): 25 of 25. http and https MCP entries need `allowLocalBinding` (Bob opens a local listener) and URLs must say `localhost`. A stdio MCP server that needs the network cannot reach it (Bob gives it a clean environment, so it never sees srt's proxy).
  - Toolchains (item 4): Go needs `weakerNetworkIsolation`, Rust needs `allowRead` of `~/.cargo/bin` and `~/.rustup`, Python and Node work, ssh fails at once, `git clone` in the agent is denied (hooks), and a malicious install script could not read `~/.ssh`, the sibling project or the state folder, or write `.git/hooks` or the home.
  - Concurrency (item 5): 24 of 24 loads at N=8, once the runner spaces srt launches 250 ms apart (eight at once lost one agent in 12 of 15 runs: srt's shell lookup has a 1 s timeout).
  - Soak (item 6): 30 turns, 5 idle stop and resume cycles, no leak, 0 Seatbelt denials; git calls p95 2.6 s with one project and 4.6 s with two busy projects (limit 5 s).
  - Not tested: a push over the network to a real remote (needs a throwaway repository and token), the 4-hour two-project soak, and Linux. See `docs/research/srt-test-plan.md`.
## D-123 The app runs on a Mac as "Designed for iPad"; a native macOS target is not built
- **Date:** 2026-11-26
- **Decision:** The `ACPCode` app target sets `SUPPORTS_MAC_DESIGNED_FOR_IPHONE_IPAD = YES`, so the iOS build runs on Apple silicon Macs. `SUPPORTED_PLATFORMS` is back to `iphoneos iphonesimulator`, and `MACOSX_DEPLOYMENT_TARGET` is removed. Three changes follow from running on a Mac:
  - **No Live Activity.** `ApprovalActivityController.sync` returns at once when `ProcessInfo.isiOSAppOnMac`. Approvals reach the owner through the local notifications that already exist.
  - **Dark status tones.** The Mac's system dark surfaces are lighter than iOS (row 323232, grouped 1E1E1E, against 1C1C1E and 000000), so `running`, `error` and `neutral` in dark mode failed 4.5:1 on the row with the fill (3.98, 4.14, 4.28). `ForkTokenTable.hex(_:_:onMac:)` returns lifted values for those three tones in `.dark` only (`88BBFF`, `FF9C94`, `B9B9BC`; 4.65 or more on every Mac dark surface). Light, and both high-contrast appearances, are unchanged, and they pass on the Mac measured surfaces. `ForkColor` passes `isiOSAppOnMac`.
  - **Two tests skip on the Mac.** `testThreadReadMergeFixturesFromArtifacts` and `testContentValuesAreNeverLogged` read the source tree through `#filePath`, which the Mac app sandbox refuses ("Operation not permitted"). They use `XCTSkipIf(isiOSAppOnMac)` and still run on the simulator.
- **Reason:** The owner chose Designed for iPad over a native build. A native macOS build would fail on the `ACPCodeLiveApproval` package (`ActivityAttributes` and `LiveActivityIntent` do not exist on macOS) and needs AppKit work in 35 files that use UIKit types. App Intents are left as they are.
- **Status:** verify. Unit tests: 626 on the simulator (0 failures), 626 on My Mac (0 failures, 2 skipped). Not checked: the app on screen on a Mac (window size, the drawer in a resizable window, hardware keyboard, mTLS client certificate from the Keychain), and the UI tests (`ACPCodeUITests`) on a Mac. The dark tones on the Mac were checked by the contrast numbers, not by eye. The Mac surface colours were read on macOS 27.0.1 with iOS SDK 27.2 and may change with a system update; `macDarkTokensMeetContrastOnTheMacDarkSurfaces` pins them.
- **Run on the Mac:** `xcodebuild -project ACPCode.xcodeproj -scheme ACPCode -destination 'id=<Mac id>,arch=arm64' -allowProvisioningUpdates DEVELOPMENT_TEAM=JNPGD7477Q -only-testing:ACPCodeTests test`. The destination name "Designed for [iPad,iPhone]" cannot be parsed (the comma), so use the device id from `-showdestinations`. The Mac must be registered on the team.

## D-124 Per-project auto-approve: the gateway answers a project's permission requests with an allow option. Amends D-009 for the projects that opt in
- **Date:** 2026-11-26
- **Decision:** A project has an `autoApprove` switch (schema 10, `projects.auto_approve`, off by default). With it on, `session/request_permission` from that project's agent (Bob, omp, any runner) is answered by the gateway at once, with the request's first `allow_once` option, or its first `allow_always` option when there is no `allow_once`. A request with neither is not auto-answered: it goes to the phones as before. There is no kind or rule filter: the switch is "allow everything" for the project.
  - **Switch.** `_acpcode/projects/setAutoApprove {projectId, enabled}` (boolean only, else `-32602`; unknown project `-32602`). The result is `{project}`. `projects/list` and `projects/create` carry `autoApprove` on each project. Only a full-scope token may call it (the intent and connector method lists do not name it).
  - **Where.** `agentRequest` calls `tryAutoApprove` before `addPermission`. The store is read on each request, so a change applies to open sessions at once; any read error means "ask the phone".
  - **Record.** The approval row is written and closed like any other, with `answered_by = "auto"` and the outcome. The phones get `_acpcode/approval_answered` with `answeredBy: "auto"`. No push is sent, since nobody has to act. Audit: `approval_auto` (project, reason `auto`) and `project_updated` with reason `auto_approve_on` or `auto_approve_off`. The tool call's title and input are not logged.
  - **Runners.** Not restricted: it works on every runner kind, including `srt` and `host`. The owner chose this knowingly. The switch does not weaken the runner's own boundary; it removes the phone as the last control before a shell for that project.
  - **Unchanged.** The timeout, the reject answer on timeout and cancel, the first-answer-wins rule, and every project with the switch off.
- **Reason:** The owner wants unattended work in a project without tapping each tool call. D-009 kept the phone as the last control; the owner accepts losing it for a project they choose, as D-089 and D-108 did for narrower cases. The switch is per project so one project cannot widen another.
- **Risk, stated:** With it on, the agent can run any tool the runner's sandbox allows with no review. Use it with the Podman or Apple runner for work that must not reach the Mac, and switch it off for a project that touches secrets. The switch is not tied to the runner kind.
- **Status:** gateway done and tested (Go unit tests, `approvals.test.mjs`). App: a toggle in the project settings (see the app section of the change log).

## D-125 A runner is chosen per session; an optional separate git worktree. Supersedes the "fixed at creation" part of D-116
- **Date:** 2026-11-27
- **Decision:** The runner is chosen for each session, not once for the project. Contract: `docs/design/per-session-runner.md`.
  - **Project default.** `projects.runner` stays and becomes the project's default runner. This supersedes the line in D-116 that says "The runner is fixed at creation" and the "Not done" line that says a project cannot change runner. D-116 is otherwise unchanged: the `runners` map, the ids, the single-agent form and the `defaultRunner` rule stand.
  - **Session runner.** `session/new` takes an optional `params._meta["acpcode/runner"]`, and `_acpcode/sessions/create` takes an optional `runner`. Absent or empty means the project's runner. An id that is not a configured runner is `-32602`. The gateway records the runner in `sessions.runner` (schema 11, NULL means the project's runner) when `session/new` succeeds, and only when it differs from the project's runner. A later request for that session goes to the runner it was made with. `_acpcode/sessions/index` returns `runner` on each row.
  - **Agents.** An agent is keyed by (project, runner). The key for the project's own runner is the project id, so existing lookups still find the default agent. Another runner uses `<projectId>@<runner>`. Two runners may run in one project at once. The lock file is per runner (`<home>/.acpcode-<runner>.lock`). A podman or apple container is named `acpcode-<projectId>` for the project's own runner and `acpcode-<projectId>-<runner>` for another. `HOME` stays per project. Stop, state, idle stop and shutdown reach every agent of a project. This changes the one-agent-per-project rule of D-016 and D-025 to one agent per project and runner.
  - **Separate worktree.** A git worktree is made only when the person ticks "Separate worktree". `_acpcode/projects/createWorktree {projectId, runner?}` makes it and registers it as a child project (`projects.parent_id`, `projects.branch`). The folder is a sibling of the parent: the parent's path plus `-<runner>-<8 hex>`. The branch is `acpcode/<runner>/<8 hex>`, from the parent's current HEAD. The child's runner is the one chosen (default: the parent's), and its name is `<parent name> (<runner name>)`. A project that is not a git repository with a commit, or that is itself a worktree, is refused with `-32602`. The app then sends `session/new` with `cwd` set to the child's path.
  - **Only under `srt`.** A worktree keeps its git directory in the parent's `.git/worktrees/<name>`, outside the worktree folder. The `srt` runner widens its write list for that: the worktree's own git directory, and in the common git directory only `objects`, `refs`, `logs` and `packed-refs`. It never allows `hooks` or `config`, so D-122 still holds: the agent cannot plant a hook or a config that runs a program. The other runner kinds do not get worktrees.
  - **Merge.** The person merges the branch back themselves. The gateway does not merge, rebase or push for a worktree. Removing a worktree project (`git worktree remove`, and its branch only when nothing is unmerged) is done only if a project remove call already exists; otherwise it is a later item.
  - **Wire.** `_acpcode/projects/list` returns `parentId` and `branch` for a worktree project, omitted when empty. Worktree projects are listed like any project.
- **Reason:** The owner wants to start a session with Bob or Claude Code in the same project, and to run two in one project without both editing the same files. A worktree gives each its own folder and branch. It is optional, because a single agent in a project needs no copy.
- **Not done:** a worktree is not removed unless a project remove call already exists. The initialize result shown to the phone is still the default runner's (D-116).
- **Naming rule (found in the wire suite, 2026-11-27).** Only an agent of a runner other than the project's own gets the runner in its container, lock and srt file names. The project's own agent keeps `acpcode-<projectId>` and `.acpcode.lock`. The supervisor marks the copy it hands the runner with `store.Project.Secondary` (never stored). The first build suffixed every name and broke the wire tests for podman, apple and the lock.
- **Status:** gateway and app built. Go: `go vet`, `gofmt` and `go test ./... -race` pass. App: `swift test` in `ACPClient` and the full `ACPCodeTests` suite pass (see RESULTS). Live, 2026-11-27: with the real `srt` sandbox and the real token, a session on the Claude runner in a project whose default is another runner answered a prompt, the sessions index showed both runners, an unknown runner got `-32602`, and `createWorktree` followed by a Claude session wrote `hello.txt` in the worktree and left the parent untouched. **verify:** the app on a device, the merge of a worktree branch by hand, a commit made from inside a worktree under `srt`, and a permission request answered from the phone.

## D-126 Claude Code as a runner, with per-runner secrets and per-runner `srt` domains
- **Date:** 2026-11-27
- **Decision:** Claude Code is added as a runner. Contract: `docs/design/per-session-runner.md`.
  - **Adapter.** The runner command is `claude-agent-acp` (npm `@agentclientprotocol/claude-agent-acp`), an ACP adapter that runs the `claude` CLI. The CLI is not an ACP agent by itself.
  - **Gateway.** The model calls go to the model gateway, not to Anthropic. The runner's environment is: `ANTHROPIC_BASE_URL=https://model-gateway.example.com`; `ANTHROPIC_AUTH_TOKEN` from the runner's secrets file; `ANTHROPIC_MODEL=claude-haiku-5-5`; `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`; and `CLAUDE_CODE_EXECUTABLE` for the path of the `claude` binary. The token goes in `ANTHROPIC_AUTH_TOKEN`, never in `ANTHROPIC_API_KEY`.
  - **Model.** `claude-haiku-5-5` is verified through the gateway. `claude-haiku-5-53` is refused with 403.
  - **Per-runner secrets.** `runners.<id>.secretsFile` is now allowed. D-116 said it was read only in the single-agent form. The rules are those of `agent.secretsFile`: an absolute path, a regular file, no group or other access, and it never sets `HOME` or `PATH`. A secrets file may hold any name the runner lists in `envPassthrough`; the non-secret values may sit in the same file. The runner side reads secrets only from the runner's own entry, never from `Config.SecretsFile`. In the single-agent form the one runner `default` gets the same values, so that form is unchanged.
  - **Per-runner `srt` lists.** `runners.<id>.allowedDomains` and `runners.<id>.allowRead` are the runner's own lists. When a list is absent, the runner gets the shared `runner.allowedDomains` or `runner.allowRead`. Under kind `srt`, every runner must end up with at least one domain. The Claude runner needs `model-gateway.example.com`; Bob needs its three hosts (D-122). A runner no longer opens another runner's hosts.
  - **Runner kind.** `srt` is the default kind for every runner, as the owner decided. Container images for a runner come later. The shared `runner.kind` still applies to all runners.
- **Spike evidence (2026-11-27, `claude-agent-acp` 0.113.0, recorded in RESULTS):** `initialize`, `session/new` and a prompt were answered through the model gateway with the models `claude-haiku-5-5`, Sonnet (served as `claude-sonnet-5-5`) and `claude-advantage-assist`. `claude-sonnet-4-5` and `claude-haiku-4-5` were refused with 403.
- **Reason:** The owner has a model gateway key for Claude Code and wants it next to Bob on one gateway. A per-runner secrets file keeps the Claude token out of Bob's environment. Per-runner domains keep each agent to its own hosts.
- **Risk, stated:** The token lets the holder call the model gateway as the owner. It lives in a 0600 file and in the runner's environment, so the agent and everything it runs can read it. Give the token's secrets file to the Claude runner only.
- **Found live, 2026-11-27.** Under `srt` the `claude` CLI failed at `session/new` with `EPERM ... mkdir '/tmp/claude-501'` (`temp_dir_unusable`). The gateway now sets `CLAUDE_CODE_TMPDIR` to the project home's `tmp` folder, next to `TMPDIR`, for every agent. Without it the sandbox refuses the CLI's own temp folder. Host-run spikes did not show this.
- **Status:** accepted for the gateway path. Run through the ACP Code gateway under the real `srt` sandbox with the real token and `claude-haiku-5-5`: a prompt answered `pong`, and a Claude session in a worktree wrote a file. **verify:** the same on a device, and a tool call that asks for approval.

## D-127 Delete a session from the app, and name a session from its first prompt
- **Date:** 2026-11-27
- **Decision:** The gateway gets `_acpcode/sessions/delete {sessionId}` and names a session from its first prompt.
  - **Delete.** Result `{deleted: true, agent: bool}`. Refused with `-32001` while the session has a turn running or an approval open. Unknown session is `-32602` with `data.reason: "unknown_session"`. When the agent has the session open, the gateway first sends it `session/delete` and waits at most 5 s; a refusal, a missing method or a silence does not stop the removal, and `agent` says whether it accepted. The session, its events, read markers, snapshots, usage and MCP rows are then removed whatever the agent said, so it leaves the index of every device. It never starts an agent. Before this, "Delete Session" worked only where the agent had no `session/list`, which is never the case on a gateway, and the gateway kept any session the agent refused to delete.
  - **App.** A gateway session has "Delete Session" in the sidebar context menu, the project screen swipe and the session menu. Each asks first. The phone's copy is removed only after the gateway says it is deleted (or does not know the session). A running session is refused, and the menu items are off while it runs.
  - **Title.** Bob sends `session_info_update` only after the first turn ends, so a running first turn showed "New Chat". The gateway now stores the first non-empty line of the first prompt (50 characters, then an ellipsis) when the session has no title (`SetSessionTitleIfEmpty`). The agent's own title replaces it. An empty agent title is ignored, as the app already did, so it cannot blank a row. The session screen falls back to the gateway's title, and the home reloads when a turn ends, not only every 15 s.
- **Reason:** The owner could not delete sessions from the app, and unnamed sessions made the list hard to use.
- **Not changed:** the app's own first-prompt title (30 characters) for non-gateway servers.
- **Status:** gateway: `go vet`, `gofmt`, `go test ./...` and `node --test test/sessions.test.mjs` pass. **verify:** on a device, and with real Bob (its answer to `session/delete`).

## D-128 Per-session auto-approve: a session's own setting overrides its project's switch. Amends D-124
- **Date:** 2026-11-28
- **Decision:** D-124 gains a second level. Each session stores a tri-state: inherit (NULL, the default), on (1) or off (0). The effective value of a session is its stored value when set, else its project's `autoApprove`. A permission request in that session is answered by the gateway with an allow option only when the effective value is on. D-124's option choice, the no-filter rule and the rest of the request handling are unchanged.
  - **Storage.** Schema version 12: `ALTER TABLE sessions ADD COLUMN auto_approve INTEGER`. Existing sessions read as inherit. Deleting a session removes the value with its row.
  - **Who may set it.** Full scope only. `_acpcode/sessions/setAutoApprove {sessionId, enabled}`: `enabled` is `true`, `false` or `null` (inherit); any other type is `-32602`. An unknown session is `-32602` with `data.reason: "unknown_session"`. Its result is `{sessionId, enabled, effective}`. At creation, `_acpcode/sessions/create` takes `autoApprove` (boolean or null) and `session/new` takes `_meta["acpcode/autoApprove"]`. The gateway reads the `_meta` key and removes it before the agent sees the request, and records the value only after the agent accepts the session. An intent or connector token that sends a non-null value is refused with `-32003`.
  - **Index.** Each `_acpcode/sessions/index` row carries `autoApprove` (true or false) only when the session has its own setting; it is omitted for inherit.
  - **Errors.** A read error on the session or the project means the phone is asked, as in D-124. An empty session id uses the project's switch.
  - **Audit.** Each change writes `session_updated` with the project and a reason: `session_auto_approve_on`, `session_auto_approve_off` or `session_inherit`. Tool-call content is never logged. A value that fails to save at creation writes `store_error`; the session is still created and reads as inherit.
  - **Open approvals.** A change applies to the next permission request. An approval already open is left as it is, as in D-124.
  - **App.** The client (ACPClient `setSessionAutoApprove`, `GatewaySession.autoApprove`, `createSession(autoApprove:)`, `GatewayAutoApproveMeta`) carries the tri-state. The UI is a new-session "Auto-approve" picker (On is confirmed first) and a session header menu and badge `gatewayAutoApprove.<sessionId>`.
- **Risk.** The same as D-124: a per-session "on" grants the same power as a per-project "on". Only the full scope may set it.
- **Status:**
  - Gateway store and migration: `go vet`, `gofmt` and `go test ./internal/store/... -race` pass.
  - Gateway behaviour: the Go unit tests in `internal/server/session_autoapprove_test.go` and `test/session-autoapprove.test.mjs` (7 wire tests) pass, and the D-124 `approvals.test.mjs` (7) still passes. `go test ./... -race` and the full wire suite still have failures that also occur on untouched `HEAD` (see RESULTS 2026-11-28).
  - App client and app: compiled and tested on the Mac. `swift test` in `ACPClient/` passes; `ACPCodeTests` passes (662 tests, 0 failures). The gateway `go test ./... -race` passes in full; the 5 failing wire tests also fail on a clean `HEAD` (see RESULTS 2026-11-28, later entry).
  - **verify:** on a device and with real Bob, that a session set on answers a tool call with no prompt, and that a session set off in an on project asks the phone.

## D-129 Large-text performance: coalesced chat saves, batched replay, incremental render, bounded caches, and a "Show more" cut
- **Date:** 2026-11-28
- **Decision:** The plan in `docs/design/text-performance-plan.md` is built in these parts. Each is a change in app code only; the gateway and the wire protocol are unchanged.
  - **P1.1 Coalesced chat saves.** While the last message streams, `AppViewModel.persistChatToStorage` no longer writes per chunk. `ChatPersistenceScheduler` writes at most once per 1.5 s per session (a throttle, not a debounce: a stream that never pauses still writes). A write is immediate at a turn boundary (nothing streaming). It is flushed when the app leaves the foreground (`ContentView` scene phase), before `loadChatFromStorage` and before a placeholder session is migrated, and dropped when the session's cache is cleared. **What is lost if the app is killed mid-turn:** up to 1.5 s of the streaming reply (the streaming message was never written; the finished messages before it are). For a gateway session the log on the gateway is the source of truth and replays on the next open.
  - **P1.2 Incremental storage writes.** `SessionStorage.saveMessages` matches rows by message id, updates only rows that differ, inserts new ones, deletes rows that left, and saves only when something changed. It still runs on the main-thread `viewContext`; a background context is not done.
  - **P1.3 Batched replay.** The subscribe answer carries `headSeq`; the gateway sends events up to it and holds live events until the replay is done (`subscribe.go`). Events up to `headSeq` are history: `ACPSessionViewModel.isReplayingHistory` skips `saveChatState`, and `handleChatUpdate` skips the list bump, until the last history event is applied. Then one save and one forced bump run. A subscribe error clears the flag.
  - **P1.4 Cheaper bookkeeping.** `bumpSessionTimestamp` skips when the session is already first in the list and was bumped under 3 s ago (`SessionBumpThrottle`), with no re-sort, publish or Core Data write. The replay-end bump is forced. The `updates` log keeps the newest 500 lines. **Visible change:** the log views show at most 500 lines. **Stale time:** while a session streams, its `updatedAt` can lag up to 3 s.
  - **P2.1 Latest-wins render.** `HighPerformanceChatListView.render` drops a queued pass when a newer `render` call replaced it (`LatestWinsGate`). Safe because every call carries the full message list.
  - **P2.2 Revision, not array compare.** `ACPSessionViewModel.chatMessages` has a `didSet` that stamps `chatRevision` from a global counter. `ChatTranscriptContainerView.updateUIView` compares revisions. A container given no revision keeps the array compare. Any new writer of `chatMessages` is covered, because the property is `private(set)` and `didSet` fires on every write.
  - **P2.3 Incremental mapping.** `ChatEntryMapper` keeps a per-message memo; a hit requires the stored `ChatMessage` to be `==` to the incoming one, so there is no version counter that can miss a change. `HTMLFencePrefilter` skips the HTML-fence regex when the text cannot match it (fuzz-tested). For an assistant message with no segments, entry ids are now stable between renders (they were random per render before).
  - **P3.1 "Show more".** A markdown, thought or plan entry over `maxMarkdownCharacters` (20,000 UTF-16 units, previously declared and unused) renders its first part with a "Show more" button. The cut never splits a Character, prefers a blank line then a line break, and closes an open code fence. The model text is unchanged. Expanding is per entry id and turns off auto-scroll to bottom. **Visible change** for very long replies.
  - **P3.3 Bounded caches.** The markdown package cache is an LRU of 1,024 entries and the height cache an LRU of 8,192. Both drop ids that left the transcript. The content size category is part of the height key. The width key is **not** bucketed to 8 pt (as `ipad-ux-plan.md` suggested): wrapped-text height depends on the exact width and a safe bucket could not be shown, so the exact width stays and the count is bounded.
- **Reason:** Code reading of the large-text path (O(history) per token for storage, O(events x history) per replay, O(transcript) per render). Nothing in it was profiled.
- **Not done:** P0.3 (iPad Instruments trace), P0.4 (Litext off-main thread safety, whether gateway sessions can drop local persistence), P2.4 (SwiftUI shell invalidation), P3.2 (throttled streaming parse), P3.4 (parse on first configure), all of Phase 4 (windowing, ListViewKit patch, gateway event compaction). `ChatEntry`'s full-text `hashValue` and `ChatScrollAnimationPolicy`'s O(n) loop are unchanged.
- **Risk:** Cap sizes (1,024, 8,192, 1.5 s, 3 s, 500) come from reasoning about entry counts, not measurement. `ForkMarkdownTheme.make()` fixes the markdown fonts when the theme is created, so a live Dynamic Type change still shows old-size markdown fonts until the theme is rebuilt (existing behaviour).
- **Status:** `ACPCodeTests` passes (741 tests, 0 failures) on the iPhone 17 simulator. No gain is measured on a device. **verify:** an Instruments trace on an iPad (open a long session, stream a long reply); the "Show more" row on screen at several text sizes; a force-quit mid-stream and reopen.

## D-130 Signpost intervals cover the remaining large-text path (N1, instrumentation only)
- **Date:** 2026-11-29
- **Decision:** The trace now shows every cost named in `docs/design/text-performance-next-steps.md` N1. All are signposts under subsystem `com.acpcode.app`, category `Chat`, in `ACPCode/Fork/Perf/ChatPerf.swift`. Behaviour is unchanged.
  - `heightFor` per row (`ChatPerf.interval`, the body moved into `rowHeight`), `ChatRenderDiff.make` (one interval covers all four callers), `storage save messages` in `SessionStorage.saveMessages`, and `write chat to storage` in `AppViewModel.writeChatToStorage`.
  - `session bump` covers the run path of `AppViewModel.bumpSessionTimestamp`. `session bump skipped` is an event on the throttle's skip path, so the skip rate is visible.
  - `gateway replay` runs from the subscribe answer (`gatewayReplayStarted`) to the last history event (`gatewayReplayAppliedEvent`). Its end message is the event count. A replay still open for a session when a new one starts is ended as `superseded`.
  - `markdown parse` is split by thread. A parse on main uses the name `markdown parse on main`, so main-thread parses are visible by name (the D-121 case).
  - `render pass dropped` is an event emitted by `LatestWinsGate.isCurrent` when a pass is stale, so it counts how often P2.1 fires.
- **Reason:** N2 needs these intervals in a device trace to decide which of N4 to N7 to do. The existing signposts did not cover per-row height, storage, bump, replay or dropped render passes.
- **Not done:** The replay start hook sits in `ServerViewModel.gatewayReplayStarted`, which the N1 ownership list did not include; it is a one-line hook. No device trace was recorded (that is N2).
- **Risk:** `ChatPerf.begin` and `end` are paired by hand. A path that starts a span and never ends it would show as an open interval. The replay span depends on `gatewayReplayStarted` and `finishGatewayReplay` being reached; a session that subscribes without history never opens one.
- **Status:** `ACPCodeTests` passes (744 tests, 0 failures) on the iPhone 17 simulator. `scripts/check.sh` fails at the gateway wire step with 5 failures; two of them match the known set, and the other three are not yet confirmed against `HEAD` (see RESULTS). **verify:** the intervals appear in an Instruments trace on a device (N2).

## D-131 Cheaper Server Logs line for gateway history events; one shared date formatter (from the N2 iPhone Air trace)
- **Date:** 2026-11-29
- **Evidence:** A Release Time Profiler trace on an iPhone Air (67 s, 32,669 main-thread samples) showed 35 main-thread hangs, growing from 250 ms to 11.9 s. `AppViewModel.logWire` was about 68% of main-thread time (inclusive), and `GatewayHomeLayout.sections` about 15.5%. Neither is on the list in `docs/design/text-performance-next-steps.md`.
- **Decision:**
  - **logWire.** An `_acpcode/event` of a session whose gateway replay is pending or running is not encoded into the Server Logs. The first such event writes one line (`← _acpcode/event [<id>]: history replay, events not listed in Server Logs`); the rest write nothing, so no `JSONEncoder` + `JSONSerialization` round trip, no `LogLine`, no `updatesCache` copy per event. "Pending" is `ServerViewModel.isGatewayReplayPending`: from the subscribe until the last history event is applied, which also covers events that arrive before the subscribe answer carries the head. A live event, or a session with no replay running, is logged in full as before. A failed subscribe clears the window, so the log goes back to full lines. `ChatPerf` interval `logWire` wraps the ACP overload so the next trace can confirm the fix.
  - **Dates.** `GatewayDates.parse` uses one `ISO8601DateFormatter` behind an `NSLock` (no reliance on the formatter's own thread safety). `GatewayHomeLayout.sections` parses each session's and each section's date once (decorate, sort, undecorate); before, every sort comparison parsed both dates.
- **Visible change:** the Server Logs no longer list each replayed history event's payload; a replay shows one line. Live events, requests, responses and every other method are unchanged. History payloads remain in the chat and in the gateway's own log.
- **Not done:** `logWire` for other high-volume traffic (live streaming chunks) is unchanged and still encodes each message. The `JSONRPCMessage` overload of `logWire` (Codex) is not changed. `truncateBase64InJSON` still runs `allSatisfy` over long strings for messages that are logged. `SidebarGatewaySections.body` still calls `sections()` on each body evaluation; it is cheaper now, not cached.
- **Risk:** the replay check reads `selectedServerViewModel`, so an event of a replay on a server that is not selected is logged in full (as before). If a replay is superseded by a new subscribe, the window is reset by `subscribeToGatewaySession`, so the summary line is written again for the new replay.
- **Status:** `ACPCodeTests` passes on the iPhone 17 simulator, including the new `WireLogCostTests.swift`. The speed gain is **expected, not measured**. **verify:** a second Instruments trace on the iPhone Air (open a long gateway session) with the `logWire` interval; the longest hang should fall well below the earlier 11.9 s.

## D-132 Date parse cache, section date computed once, outgoing subscribe not encoded into the Server Logs (from the second iPhone Air trace)
- **Date:** 2026-11-30
- **Evidence:** Second Release Time Profiler trace on the iPhone Air (build `C91FB66F`, fixed build of D-131, 113.5 s, 68,446 main-thread samples). The D-131 fixes cut the longest hang from 11.9 s to 1.41 s, but two main-thread costs stayed. `GatewayHomeLayout.sections` was 15.4% (10,522 samples): `ordered()` 5,334 and `GatewayProjectSection.lastActivity` (re-parsed every session's date on each read) 5,074, with the parse itself in ICU (`icu::SimpleDateFormat::parse`, `DateFormatSymbols::loadAllSymbols` 4,526). The outgoing path `willSendRequest` -> `logWire` was 16.4% (11,233 samples): the `_acpcode/sessions/subscribe` request went through `JSONRPCFormatter.compact` and `append`.
- **Decision:**
  - **Date cache.** `GatewayDates.parse` keeps a dictionary of source text to `Date?`, behind the existing lock, capped at 4,096 entries (the cache starts over when full; no recency tracking). The formatter, its options and the public API are unchanged, so results are the same as before for every input, and an unparsable text is remembered as nil. A hand-written parser for the fixed format was not added: it would need its own proof of identical results for time zones and leap seconds, and the cache already makes each text cost one ICU parse per process.
  - **Section date.** `GatewayProjectSection.lastActivity` is a stored property. `GatewayHomeLayout.sections` fills it from the dates it already read for the sort. The old initialiser `GatewayProjectSection(project:sessions:)` still exists and computes the same value, so call sites and tests compile as before.
  - **Outgoing requests.** `GatewayWireLog.outgoingSummary` (new, `ACPCode/Fork/Gateway/GatewayWireLog.swift`) gives a one-line Server Logs entry for an outgoing `_acpcode/sessions/subscribe` (`→ _acpcode/sessions/subscribe [<id8>, afterSeq N]: payload omitted`), and for any other outgoing request whose `params.sessionId` has a gateway replay pending (D-131's `isGatewayReplayPending`). One hook in the ACP overload of `AppViewModel.logWire`.
- **Visible change:** the Server Logs show no payload for an outgoing subscribe, nor for a request about a session while its history replays. Every other request, response and live event is logged as before.
- **Not done:** about 150,000 `logWire` calls in a 6 s window come from about 7,756 superseded subscribes (a probable resubscribe-on-gap loop), not from 7,755 replayed events. It is reported, not fixed; see RESULTS 2026-11-30. `SidebarGatewaySections.body` still calls `sections()` on every body evaluation (now cheap, not cached). The Codex overload of `logWire` and live streaming chunks are unchanged.
- **Risk:** a capped cache that resets could re-parse a hot text after 4,096 distinct texts; this costs one parse per text again, no more than before. The request summary reads `params.sessionId`; a request with another param name is logged in full.
- **Status:** `ACPCodeTests` passes on the iPhone 17 simulator (758 tests, 0 failures) and the ACPClient package passes (341 XCTest tests). The speed gain is **expected, not measured**. **verify:** a third trace on the iPhone Air with the same steps; `GatewayHomeLayout.sections` and `willSendRequest` should each fall well below the 15.4% and 16.4% above.

## D-133 Deterministic gateway simulation testing
- **Date:** 2026-12-20
- **Decision:** Add in-package Go tests that run the real `internal/server` under `testing/synctest` with fake phone connections, fake agent processes, seeded actions, and invariant checks. This layer sits beside the Node wire suite; D-021 still governs the wire suite. Use the standard library only initially, and keep the owner's invariant list unchanged unless a later decision supersedes it.
- **Reason:** Recorded timing and interleaving failures need exact fake-time reproduction instead of real-time flakes. Real process, socket, and random-byte I/O must be injected behind narrow seams; exact trace comparison applies only to single-action, simulator-driven steps, while concurrent bursts use repeated invariant checks and `-race`.

## D-134 A closed elicitation leaves a placeholder in the replay; one subscribe per session on a gap
- **Date:** 2026-12-23
- **Decision:** In an `_acpcode/event` replay, an `elicitation_request` that is already closed is sent as `_acpcode/skipped {sessionId}` at the same `seq`, instead of being left out. The plain reopen path is unchanged. The app has at most one gap subscribe in flight per session; an open or a reconnect still subscribes at once. Extends D-028 and D-090.
- **Reason:** A hole in `seq` made the app treat every later event as a gap and subscribe again, without end (`docs/design/long-thread-performance-plan.md`, C1). A placeholder keeps the numbering the app checks, and an app that does not know the method ignores it and moves on.

## D-135 The chat list shows the last 200 rows
- **Date:** 2026-12-23
- **Decision:** `docs/design/long-thread-performance-plan.md`, sections 3 to 5.
  - The list shows the last 200 rows (`ChatEntry`), with "Show earlier (N hidden)" adding 200. The model, storage, copy, diffs and turn numbers keep the whole transcript.
  - The window is held by entry id and only grows while the view is open. A replay (gateway subscribe, or a direct `session/load` until the next prompt) takes no new id, so it follows the newest rows, and keeps an id already held.
  - A tool call with an open approval is never cut off, and an edit that waits for approval renders as a tool card with its buttons, not in the file-change summary.
  - Markdown is parsed only for rows in the window and not for collapsed thoughts.
  - The composer draft is its own `ObservableObject`, so typing does not publish on the session, server or app models.
- **Reason:** Typing, scrolling, opening and rotating cost grew with the length of the thread. 200 is a starting value, not measured on a device.

## D-136 Streaming content does not redraw the app shell (long-thread plan, step 7, part 2)
- **Date:** 2026-12-23
- **Decision:** Built before the device trace, on the owner's request. Changes D-135's note that step 7 waits for a trace; the ListViewKit upgrade (part 1) is not built.
  - `ServerViewModel` and `CodexServerViewModel` no longer republish a session view model's changes. Session screens observe the session view model themselves.
  - The Server Logs lines live in their own `ServerLogStore`, observed by the log views.
  - The app model still publishes for every logged line except streaming content: ACP `session/update` (plain or inside `_acpcode/event`) and Codex `…delta` notifications.
- **Reason:** Each streamed chunk redrew the whole shell twice over, through the forwarding and through the log list published on the app model. Keeping the publish for all other lines is deliberate: connection state and other unpublished values are read by views that refresh through it.
- **Consequence:** A session list's last-message preview is stale while a reply streams: it refreshes on the next session bump (only when a chunk arrives 3 s or more after the last, D-129), on another event, or at the end of the turn. Codex has no per-chunk bump.

## D-137 The chat list moves to ListViewKit 4.12.2 (long-thread plan, step 7, part 1)
- **Date:** 2026-12-23
- **Decision:** Built before the device trace, on the owner's request. Follows D-135 and D-136.
  - `ListViewKit` goes from 1.1.8 to 4.12.2 (`https://github.com/Lakr233/ListViewKit`, MIT). It brings `Lakr233/DisplayLink`.
  - The adapter and diffable data source are replaced by one row registration per entry kind and `apply(_:animated:)`.
  - The first layout measures only the rows on screen; the others start at an estimate and the library then measures all of them in 2 ms slices on the main run loop, pausing while a person scrolls.
- **Reason:** 1.1.8 measures every row it has no height for, on the main thread: up to the whole window on open, and again after a width change (read in its source; not timed).
- **Consequence:** The same rows are measured as before, but no longer in one block. The scroll bar and scroll positions are approximate until rows are measured. Insert animations and the keyboard-resize behaviour are the library's, and differ from 1.1.8. 4.12.2 also adds the growth of a row cut off at the top of the screen to the scroll offset; the app undoes this when the list is not following the bottom, so the first row on screen keeps its place. Device behaviour is not verified.

## D-138 A productivity area with one workspace project, omp under srt only
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** The gateway gets an optional `productivity` config block. It makes one project of kind `productivity` (the workspace). Only the two configured `omp` runners (without and with shell) run there, only under `runner.kind: "srt"` with `allowLocalBinding: true`. Bob, Claude Code and container runners are not supported there. Phone MCP entries are refused there.
- **Reason:** The proxy is on loopback (FR-2); containers cannot reach it (RESULTS, MCP on the Apple runner). The sandbox and omp config are per process (D-125). Bob and Claude Code would ask a second time.
- **Amends:** D-084 and D-086 (phone MCP entries) inside the workspace only. Implements D-108 item 2 there.

## D-139 A gateway MCP proxy holds the credentials and enforces tool rules
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** A workspace session gets one MCP server: a proxy in the gateway on its own loopback port, with a per-session token kept in memory. The proxy connects to the servers of the D-107 list. The agent never gets their URL, command or secrets. Standard library only.
- **Reason:** Enforcement in omp's config can be changed by files the agent can write. Enforcement in the gateway cannot.
- **Supersedes:** Phase 6 owner decision 3 (2026-11-07: per-tool toggles deferred, PLAN 6.3, FR-42 "Could"). Reopens FR-42 for the workspace. Amends D-107 (entries are not sent to the agent there).

## D-140 Runs, Asks and Off; Runs is the owner's standing approval
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** Each tool has a class (`read`, `change`, `send`) and a rule. Rules are stored in the gateway and set in the app (Face ID in the app) or by CLI. New or changed tools are Off. A `send` tool cannot be Runs. A Runs call is forwarded with no prompt. A routine may only narrow. omp's `always-ask` overlay is a second layer and allows proxy tools so a person is not asked twice.
- **Reason:** The owner wants reads to run unattended. Writing the rule down once is a standing approval, so it is recorded as one.
- **Amends:** D-009 and the CLAUDE.md rule "The gateway must never approve a tool call": a second named exception beside D-089 and D-124. D-089 (`alwaysAllow`) does not apply in the workspace.

## D-141 Asks: held calls in sessions, stored proposals in runs, at-most-once execution
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** A live Asks call is held up to `H` (probe 10.4) in the existing approvals queue, options `allow_once` and `reject_once`. A run's Asks call is a stored proposal. Approval names the arguments' hash. The gateway executes it once, unchanged, marks `executing` before the call, never retries, and shows `unknown` after a crash. A rehearsal records every non-`read` call and can never execute. New simulation invariants: at most one upstream call per proposal; none without an approval of the same hash. This adds to the D-133 invariant list.
- **Amends:** D-031 (an approval may come from the gateway's proxy), D-133.

## D-142 No shortcut reaches the workspace
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** In the workspace, project and session auto-approve are off and cannot be set; connector grants do not list or reach it, including `AllProjects` grants; intent tokens are refused; the Live Activity and keyboard offer no answer for its approvals.
- **Amends:** D-124, D-128, D-095, D-096, and the Live Activity answer behaviour for these approvals.

## D-143 The gateway owns routine schedules
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** A 30 s wall-clock poll; IANA time zone; `UNIQUE(routine, slot)` written before a run starts; no overlap; no automatic retry once a run has started; at most one catch-up per routine, within 12 h; older slots are `missed`; a skipped local time runs at the next existing instant; a repeated one runs once. The gateway does not wake the Mac.
- **Reason:** Go timers do not advance while a Mac sleeps in a way that can be relied on (verify); a wall-clock poll does not depend on it.

## D-144 Routine definitions are versioned files in the state folder, sent as prompt text
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** `agent.md` and `SKILL.md` live under `<stateDir>/routines/<id>/v<n>/`. Each run sends their text in its first prompt. They are not written into the project and are not read as omp's own agent files. An edit makes a new version and pauses the routine until rehearsed. They hold no permissions.
- **Reason:** The agent can write the project and home; it cannot read or write the state folder.
- **Relates:** D-087 (project skills) is unchanged.

## D-145 Facts come from direct mapped reads; judgement comes from runs
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** Both sources, with a line between them. The gateway calls `read` and `runs` tools itself through owner-written per-server mappings and normalises events, tasks and messages. Clash, early, grouping and free time are computed from those. A run adds notes and proposals through `gateway_note`; they are shown as the assistant's.
- **Reason:** A structured result written by a model would be stale between runs, could be steered by mail text, costs minutes per refresh on a local model, and could invent an event. Direct reads alone cannot say "needs a call time by noon". Cost: one mapping per server, and a server that returns prose cannot feed Today.

## D-146 omp is pinned to 19.x with an overlay the agent cannot write
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** Upgrade from 18.2.3 to a pinned 19.x. Rely on its approvals only after the matrix probe is recorded. The gateway writes the `--config` overlay outside the agent's write paths. Built-ins are off in the `assistant` runner.
- **Relates:** closes D-108 item 5 when task 10.2 is recorded. D-108's acceptance of ungated writes stays for Code and does not apply to the workspace.

## D-147 Stdio MCP servers are children of the gateway, sandboxed unless the owner marks one `none`
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** A stdio server from the D-107 list is started by the gateway under its own `srt` settings: its own HOME, no project or state access, its own `allowedDomains`, secrets in the environment only.
- **Exception (owner, 2026-12-23):** an entry may be marked `sandbox: "none"` with the admin CLI, for servers that drive Mac apps with AppleScript. It then runs as the gateway user with no sandbox, with macOS Automation consent. The default stays `srt`. No socket method can set or change it. The gateway refuses to start such a server when its command, script or folder is inside a project root or the workspace, so a sandboxed agent cannot change code that runs outside the sandbox. Accepted risk: a flaw in such a server has the gateway user's full access.
- **Amends:** the CLAUDE.md rule "Run git and Bob in the project container, never in the gateway process" (these are child processes of the gateway, not in-process), and D-086 part 1 (stdio runs in the project sandbox) for the workspace.

## D-148 What is kept, and for how long
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** Proposal arguments and quoted text: 7 days after close. Routine run sessions: 30 days. Cached items: replaced on each refresh, deleted with the server. Phone cache: 7 days, data-protected, not backed up. Audit holds names, ids and counts only.

## D-149 Pushes for proposals and runs carry no content
- **Date:** 2026-12-23
- **Status:** recorded on the owner's go-ahead to build the gateway work (2026-12-23). The owner has not approved each entry one by one; say so to change one.
- **Decision:** "N actions need approval" and "Routine didn't run". No subject, address or routine name. Held-call approval pushes in the workspace use the tool's title only.
- **Amends:** D-111 for workspace approvals.

## D-150 Choices made while building routines
- **Date:** 2026-12-24
- **Status:** made while building, not approved entry by entry; say so to change one.
- **Decision:**
  1. Any save that changes a routine's files, schedule, servers, narrowing or limits makes a new version, turns it off, and needs a new rehearsal. A rename does not.
  2. A run uses the stricter of the tool rules at its start and the current ones. The routine's narrowing applies to the run and to its stored actions.
  3. A rehearsal uses the runner without shell. Only a turn that ends normally counts as rehearsed.
  4. A run's session gets no MCP server if it is loaded again.
  5. Until a model draft exists, a description is stored as the routine's instructions under a fixed header.
  6. At most two runs at once.
- **Reason:** Each takes the stricter answer where the plan did not fix one.

## D-151 A model drafts a routine with one tool; the owner picks its servers
- **Date:** 2026-12-24
- **Status:** the owner chose "build as written" for `docs/design/routine-model-draft.md`.
- **Decision:** `_acpcode/routines/draftStart`, `draftStatus` and `draftCancel` run one turn of the workspace omp runner without shell, whose only tool is the gateway's `gateway_draft_routine`. The owner picks the routine's servers; the model may only drop some. The model sets no rules, narrowing, limits or on/off. The result is saved off and needs a rehearsal. The draft session is hidden, unreachable from the phone and deleted afterwards. The description cap is 16 KiB. `routines/draft` stays as the plain fallback.
- **Reason:** Choosing a server widens what a run can do without asking, so untrusted text must not choose it.
- **Amends:** D-150 item 5 (a description is no longer only stored as text). Differs from the productivity plan 6.9, which let the model name servers.

## D-152 The app's look follows the productivity wireframes
- **Date:** 2026-12-24
- **Status:** the owner asked for the change; the single values below were chosen while building, say so to change one.
- **Decision:** `docs/design/design-alignment-plan.md`. The accent is plum (692C70), not violet and not system blue. Filled controls in dark mode use 7B4A9A, because white on the light dark-mode accent is 2.4:1. Secondary text is an opaque grey (5C5C62, AEAEB2): the system secondary label is about 3.4:1 on white, and the contrast test ignored its alpha. The drawer gets Code and Productivity areas; the app opens in Code. The iPad split layout is left to PLAN 15.
- **Reason:** The built screens had drifted from the wireframes.

## D-153 The drawer is one flat session list; project controls move to the project screen
- **Date:** 2026-12-24
- **Status:** the owner sent the drawer image and asked for the layout; say so to change it.
- **Decision:** The code drawer lists the gateway's sessions newest first, each with its project name and a status pill. It no longer groups them under project headers. The header's unread count, agent state, auto-approve menu, branch and git chip are on the project's screen. "New session" is a row, not a floating button. The bottom holds the other area's waiting bar and "Settings and connections". The agent capability card shows in developer mode only.
- **Not from the image:** "On this phone only" (D-106) and "Other connections" (D-113) stay. Today, Tasks and Spaces have no rows: the gateway has no data for them.
- **Amends:** D-113 (grouping), D-109.

## D-154 iPad: the session list is a column at regular width, and three screens have wide layouts
- **Date:** 2026-12-24
- **Status:** the owner asked for the iPad layouts (plan 6.16 to 6.18).
- **Decision:** At regular width of 700 pt or more the drawer is a fixed 320 pt column in both areas, with no menu button. In the productivity area the main area starts on Approvals. Today adds a day timeline from 700 pt; Upcoming shows 3 to 7 day columns and Routines a week grid from 700 pt. Large text keeps the phone layouts. An approval on Today opens in place and offers Approve only when every argument fits (6 arguments, 400 characters, 10 lines); it reads the proposal again and sends the hash of what it shows.
- **Differences from the designs:** the sidebar keeps Approvals, Routines, Tools and New session (no Today or Tasks rows without gateway data). "Worth planning now" has no "Plan it" or "Draft it" button, because `productivity/plan` does not exist. The run panel does not count mails or proposals, which the gateway does not report. The week grid has a switch column.
- **Amends:** D-109 (iPad), D-153.

## D-155 How Today, Upcoming and Tasks get their data
- **Date:** 2026-12-24
- **Status:** the owner asked for the data to be built; the choices below were made while building, say so to change one.
- **Decision:**
  1. The owner writes one mapping per server with `mcp-server mapping put`. The gateway calls only `read` tools whose rule is Runs, keeps the results in `gateway.db` (schema 15, `items`, `item_sources`), and refreshes every `refreshSeconds` and on demand. Removing a server removes its mapping and rows.
  2. `productivity/act` allows `task_add` and `task_done` only. A tap is the owner's approval of that one call: a tool whose rule is Asks or Runs is called, Off is refused (D-140). An answer that is an error or cannot be read is not success.
  3. `clientId` repeats are held in memory only, so a restart between a send and a resend could add a task twice.
  4. Dates are shown in the gateway's time zone.
- **Not built:** `productivity/source` and `plan`, messages, paging, `doneAt`, the changed notification.
- **Not verified:** any real mail, calendar or task server (PLAN 10.8). The mappings are tested on made-up data.
- **Amends:** D-145.

## D-156 A bottom tab bar switches between Code, Projects and Productivity
- **Date:** 2026-12-24
- **Status:** approved by the owner on 2026-12-24. Built 2026-12-24 (PLAN 16.1 to 16.4).
- **Decision:** `docs/design/area-tab-bar-plan.md`. Connected to a gateway, the app has three tabs: Code, Projects and Productivity (Productivity only when the gateway has the workspace). On a narrow screen the bar sits under the composer; on a wide iPad it sits at the foot of the side column. Code and Projects keep their own screen; Productivity always opens on Today. The drawer stays; where the bar shows, its Code / Productivity segment and waiting bar are removed and the tabs carry the counts. No bar for plain ACP or Codex servers or on macOS. The bar is custom, under the one `NavigationStack`, not a `TabView`.
- **Reason:** Switching areas takes two taps through the drawer and is not visible from a session.
- **Amends:** D-152 and D-153 (drawer areas and the waiting bar), D-109 (the drawer as the only way between screens), D-154 (the wide layout's productivity area starts on Today, not Approvals).

## D-157 Act claims are stored, and run sessions age from their last activity
- **Date:** 2026-12-24
- **Status:** chosen while building; say so to change one.
- **Decision:**
  1. A `clientId` claim is written to `gateway.db` before the upstream call (schema 16). A claim with no stored outcome answers `no_reply` and is never sent again. A finished outcome is kept 7 days, task title included.
  2. A `clientId` reused for a different request (identity, action, title, due, server or item) is refused with `client_id_reused`. The device is not part of the request (FR-25).
  3. A routine run's session is removed 30 days after its last record, load or event, not 30 days after the run ended. A session in use or with a pending proposal is kept. The run record stays, without the session id.
- **Amends:** D-155 item 3, D-148.

## D-158 Choices made in the second wave of outstanding tasks
- **Date:** 2026-12-24
- **Status:** chosen while building; say so to change one.
- **Decision:**
  1. `gateway_note` takes only ids the run's own mapped reads returned, 20 notes per run, 200 characters each. Rehearsals have no note tool. Notes on proposals and the "missing preparation" kind are not built.
  2. Health checks skip `sandbox: "none"` servers, so starting one never launches a Mac app on a timer. Their state is `unknown`.
  3. Paging of Later tasks is opt-in, so an app that sends no cursor still gets every task.
  4. An unreadable reply to a queued task is marked "couldn't confirm" and not resent.
  5. A project lock that looks held is retried for up to 500 ms. It is not explicitly unlocked, because a surviving child must keep it.
  6. Productivity pushes open Approvals (`actions_waiting`) or Routines (`run_failed`). There is no `today` push.
- **Amends:** D-145, D-149.

## D-159 The agent builder and the open items are folded into one build
- **Date:** 2026-12-24
- **Status:** the owner asked for the builder plan and the plan changes to be folded into the build. The values are the builder plan's own defaults; P-1 to P-9 were not approved entry by entry. Say so to change one.
- **Decision:** P-1 to P-9 of `docs/design/agent-builder-plan.md` are taken as the direction. Q-B2: host steps and promote need the device signature. Q-B4: a cloud harness only with the per-agent acknowledgement. Q-B5: if Apple events cannot be limited to Mail, stop and ask. The plan's stops stay: 17.1, a failed probe cell in 17.5, and 18.7 before any host installer.
- **Order:** (1) Phase 16. (2) 17.1 probes and the parts that do not depend on them (18.1a, 18.4). (3) The open items of phases 10 to 15 that need no owner or hardware. (4) 18.1 onward as 17.1 allows. Phase 7.2 to 7.9 is left out: each sub-phase needs its own approved plan.

## D-160 An irreversible tool never runs unattended
- **Date:** 2026-12-24
- **Status:** built from the builder plan (D-159); the narrowing of D-155 was chosen while building, say so to change it.
- **Decision:** Each tool has `reversible`, false until the owner says otherwise; a changed definition or class clears it. An irreversible tool is never Runs. A tap in the app (`productivity/act`) calls only a reversible tool that is not class `send`, because the tap approves a task and not the exact arguments. Schema 18 marks reviewed read tools reversible and turns other Runs rules into Asks.
- **Effect:** after an upgrade, adding and completing tasks is refused until the owner marks those tools reversible.
- **Amends:** D-140, D-145, D-155 item 2.

## D-161 Device keys for signed approvals
- **Date:** 2026-12-24
- **Status:** built; nothing calls the check yet.
- **Decision:** A device key (ECDSA P-256) is enrolled only on the host with `enrol-device`, for a full-scope token. A signature covers the gateway id, action, content hash, device, a single-use nonce and an expiry of at most 600 s. A key is never enrolled twice. The app must pin the gateway id shown at enrolment. A process running as the gateway user can still write the database, so the signature does not protect against it.
- **Amends:** D-159 (Q-B2).

## D-162 Planning sessions hold writes; assistant notes are labelled
- **Date:** 2026-12-25
- **Status:** chosen while building and reviewing; say so to change one.
- **Decision:**
  1. A session started by `productivity/plan` holds every tool call that is not class `read`, whatever its rule, because its prompt holds a task title from an upstream server. The mark is stored (schema 21) and survives a reload. `read` tools still run unprompted.
  2. A proposal note reaches the phone prefixed `Assistant's note: ` and is shown apart from the arguments. An owner edit removes it.
  3. A run note of kind `missing` flags its task or event (schema 20). Ids must be ones the run read.
  4. `routine put` and the running gateway share a file lock on routine writes.
- **Amends:** D-155, D-158 item 1 (proposal notes and `missing` are now built).

## D-163 The phone may change the gateway's MCP server list, with a device signature
- **Date:** 2026-12-25
- **Status:** the owner's answer ("Yes the phone can add gateway MCP servers"); the details are from `docs/design/goals-build-plan.md` section 5.
- **Decision:** `mcp/servers/put` and `delete` work from a full-scope socket when the change is signed by the device's enrolled key (D-161). `sandbox: "none"` stays host-only. A stored secret is kept on an edit only while the address or command is unchanged. The host command stays.
- **Risk, accepted:** someone with the unlocked phone and the owner's face or passcode can add a server.
- **Supersedes:** D-107 item 2 (host-only edits).

## D-164 Productivity may use other harnesses, each after its own proof
- **Date:** 2026-12-25
- **Status:** the owner's answer ("Yes it should").
- **Decision:** The workspace takes Claude Code beside omp, under `srt` only, and only with a current probe record in which every cell passed. Bob is not offered until a way to switch off its built-in tools is known.
- **Amends:** D-138 (omp only).

## D-165 The builder is an ordinary coding session plus an import
- **Date:** 2026-12-25
- **Status:** the owner's answer ("go simpler builder").
- **Decision:** An agent is written as files in an "Agents" project by any harness, then checked and imported by the gateway as a new version that is off. Tool code needs the device signature, is copied read-only, and runs under `srt` with its tools Off. Phases 17 to 21 are paused; what is built (18.1a, 18.4) stays.
- **Given up for now:** signed download and build steps, automatic tests on the exact harness, promotion records.
- **Supersedes:** D-159 for the builder's shape and order. D-160 and D-161 stay.

## D-166 Files and artifacts go over the socket; artifacts are found by time
- **Date:** 2026-12-25
- **Status:** chosen while planning; say so to change it.
- **Decision:** `files/list`, `files/read` in chunks and `artifacts/list` use the phone's own connection, so no second public host is needed. A file of any type can be read, except secret ones, because it is never served as a page. An artifact is a file modified during one of the session's turns.
- **Relates:** D-061 to D-063 stay for signed URLs.

## D-167 Isolation is a setting of each runner
- **Date:** 2026-12-25
- **Status:** chosen while planning; say so to change it.
- **Decision:** `runners.<id>.runner` may set its own kind. The shared block stays the default. The app shows the level and says that runners in one project share its files.
- **Amends:** D-116 (one shared runner block).

## D-168 Coding sessions reach gateway MCP servers through the proxy
- **Date:** 2026-12-25
- **Status:** chosen while planning; say so to change it.
- **Decision:** Where the runner can reach the gateway's loopback, a coding session gets the proxy and not the entries. Off is hidden, Runs passes, Asks and unreviewed tools are held. Other runners keep the entries of D-107. Project auto-approve does not answer these held calls.
- **Effect:** after an upgrade, tools of a gateway server in a coding session ask the owner until they are set to Runs.
- **Amends:** D-107 item 5.

## D-169 Four kinds of schedule
- **Date:** 2026-12-25
- **Status:** chosen while planning; say so to change it.
- **Decision:** Weekly, interval (15 minutes to a day), monthly and once, all under the D-143 rules. A `once` routine turns itself off.
- **Amends:** D-143.

## D-170 Details settled while building phases 22 to 27
- **Date:** 2026-12-25
- **Status:** chosen while building; say so to change one.
- **Decision:**
  1. A held tool in a coding session is one that asks, or one nobody reviewed. A tool the owner set to Off is refused. Schema 23 records that the owner chose Off, because a new tool is stored as Off too.
  2. If the proxy is configured but its port cannot be opened, a coding session on a loopback runner gets no gateway server. The entry and its secrets are never sent instead.
  3. `mcp-server put` on the Mac now also keeps a stored secret that is left out, while the URL or command is unchanged.
  4. Deleting a session marks it first, so a late event or a new turn cannot bring it back.
  5. `pair` prints no code off a terminal without `--force`, because the code is the token.
  6. Claude Code in the workspace gets no built-in tools and no settings files. It is proved with a scripted model and a control call; a silent agent fails.
  7. A routine keeps one runner, not one per version. Changing it makes a new version that is off.
- **Amends:** D-107, D-168, FR-55 (coding sessions).

## D-171 Sandbox and proof rules from the security reviews
- **Date:** 2026-12-25
- **Status:** fixes for defects that two review rounds and a live `srt` 0.0.83 test found. Items 1 and 2 were in the code before this build.
- **Decision:**
  1. Under `srt` the gateway names `.git/hooks`, `.git/config`, `.git/commondir` (and `.git` itself where there is no repository) as never writable by an agent. srt's own globs stop a write but not a rename: an agent could move `.git` away and move a repository of its own into its place, so its hooks and config would run at the owner's next git command. An agent can therefore not make a repository; the gateway's git init can.
  2. Extra git access is given only to worktrees the gateway made and recorded. Before, a `.git` file or a link inside it could open any folder for writing. A worktree the owner made by hand and registered no longer gets it.
  3. A push is refused unless `.git` is the real folder or the recorded link, checked again just before the network step.
  4. When any runner is isolated, git, snapshots and push for a project whose own runner is `host` use an isolated runner (the first `srt` one, else the first container one).
  5. An MCP edit that changes the URL, command, arguments or a variable must send every kept secret again.
  6. An imported agent tool's program is changed only by a new import. A change to its domains, entry or program sets its tools to Off again. Compiled files (`__pycache__`, `.pyc`, `.so`, `.node`) are refused.
  7. A Claude Code agent in the workspace takes only a fixed list of methods, and the phone's `_meta` and `additionalDirectories` are dropped. Its proof covers the whole package folder and `CLAUDE_CODE_EXECUTABLE`; a running agent is checked again at most every 10 s, a start always.
  8. Deny-list names are compared after Unicode folding, as the Mac's file system does.
  9. An agent folder made from a routine is imported as that routine's next version. The owner's stricter tool rules and the routine's runner survive an import.
- **Not covered:** a repository the agent makes in a subfolder, submodules, and any other file the owner runs from a project an agent can write.
- **Amends:** D-122, D-125, D-163, D-165, D-164.

## D-172 Productivity is turned on by a host command; the app only explains it
- **Date:** 2026-12-25
- **Status:** the owner approved the command and the message; the details are from `docs/design/productivity-setup-plan.md`, say so to change one.
- **Decision:**
  1. `productivity setup` on the gateway machine adds the block, the two omp runners and the workspace folder, after showing the change and asking. It writes only a config the gateway accepts, and keeps a backup.
  2. No socket method runs it or reads the config. The app shows the command with placeholders, not the machine's paths.
  3. The model settings are saved in the state folder without a key and copied into the workspace home at each omp start, so the agent cannot keep a change to them.
  4. `initialize` says `productivity: "on"` or `"off"`. While it is off the app shows the tab with the explanation, and the person can hide it.
- **Reason:** The config decides which programs run and what the sandbox may reach. A stolen phone or token must not change that. A hidden tab told the owner nothing.
- **Amends:** D-156 (the tab showed only when the workspace exists).

## D-173 The assistant has its model in ordinary projects too
- **Date:** 2026-12-27
- **Status:** the owner approved it.
- **Decision:** An ordinary project that starts one of the two omp runners of the `productivity` block (`runner`, `shellRunner`) gets the saved model settings, as the workspace does. Settings the project's home already has are kept: a `models.yml` that setup did not write, or a `config.yml` that chooses models. Other omp runners and other harnesses get nothing.
- **Reason:** The app offers these runners for every project, and there they answered "No model selected".
- **Limits:** Outside the workspace omp has no overlay, so it edits files in the project without asking (D-108), also on the runner without shell. The sandbox is the same.
- **Amends:** D-172 item 3.

## D-174 The app is released to TestFlight with an App Store Connect API key
- **Date:** 2026-12-27
- **Status:** the owner asked for a remote, API-driven build. The details were chosen while building; say so to change one.
- **Decision:** `scripts/testflight.mjs` builds, signs and uploads the app from the Mac. `docs/TESTFLIGHT.md` is the guide.
  1. The key is a team key with Admin access, in `~/.appstoreconnect/private_keys`, mode 0600. The script reads it to sign five-minute tokens, and `xcodebuild` reads it by path.
  2. The script itself only reads from Apple's API. `xcodebuild` registers the app ID, signs and uploads.
  3. An upload needs `--yes`. Builds are for internal testing only.
  4. The build number is set for each build and is not written to the project file.
  5. Standard library only; Node is already needed for the wire tests.
- **Risk, accepted by using it:** the key reaches every app in the owner's developer account, and any program that runs as the owner can read the file. Agents under `srt` cannot, because the owner's home is unreadable there (D-122).
- **Not chosen:** GitHub Actions, because the Admin key would sit with a public repository.

## D-175 An agent reaches named local ports, not all of them
- **Date:** 2026-12-27
- **Status:** approved with `docs/design/simplify-plan.md` ("build out the simplification plan"). Details for D-175 to D-181 are in `docs/design/simplify-build-plan.md`; say so to change one.
- **Decision:** With a version 2 config, an agent under `srt` gets `localhost:<port>` for the gateway proxy and for a model server on this Mac, and no local binding. The gateway decides this per agent in code. Bob and Claude Code keep all local ports until their probe has passed, because Bob opens a listener of its own.
- **Amends:** D-122 (`allowLocalBinding`), D-168.

## D-176 One short config file, written by `setup`
- **Date:** 2026-12-27
- **Decision:** The version 2 file names the projects folder, the address and the agents. The gateway knows the command, variables and hosts of Bob, Claude Code and the assistant. Program paths and devices live in the state folder. `setup` writes the file and converts an old one, with a preview and a backup; `doctor` checks it. What the short form cannot say goes under `advanced`; what cannot be converted stops the conversion.
- **Reason:** A person had to write 62 values and understand them at the first problem.
- **Kept:** Programs, folders and the sandbox are still set on the host only. No socket method reads or changes the config.
- **Removed:** signed file URLs (D-061 to D-064), `_acpcode/mcp/list` and `mcp/set` (D-084 to D-086, D-089), `productivity setup` and `status` as commands of their own.
- **Amends:** D-116, D-126, D-167, D-172.

## D-177 Pairing is one action, and the code is worth nothing alone
- **Date:** 2026-12-27
- **Decision:** `pair` shows a one-time code. The phone offers its key, both screens show six digits, and a "yes" typed at the Mac gives the phone its token and enrols its key in one step, with no restart. The code opens nothing else, lasts five minutes and takes one offer.
- **Reason:** The old code was the token itself, so a photo of it was enough, and the key needed three copies by hand.
- **Amends:** D-161 (a key was enrolled only from standard input; it is still accepted only at the Mac), D-170 item 5, FR-104.

## D-178 One MCP list and one choice per tool
- **Date:** 2026-12-27
- **Decision:** MCP servers live on the gateway only. The phone's own list is offered for moving once and then removed. Each tool is Off, Ask or Allow. Allow needs the reason "it only reads" or "it can be undone"; a tool that sends is never Allow. A new or changed tool asks, everywhere. Agents that cannot reach the proxy get no gateway tools, so no agent gets an MCP address or secret.
- **Weaker, on purpose:** in Productivity a new tool was off and is now Ask, so the model sees the name and description that the server wrote. Nothing runs without the owner.
- **Supersedes:** D-084, D-086, D-088, D-089. **Amends:** D-107 item 5, D-140, D-160, D-165, D-168, D-170 item 1.

## D-179 Acting without asking is for one session
- **Date:** 2026-12-27
- **Decision:** The project switch is removed, and every project and session returns to asking at the upgrade. A person may set one session to act without asking; the app never remembers or preselects it. The assistant is one agent; its shell is a switch in a Productivity session.
- **Reason:** A switch on a project is easy to forget.
- **Supersedes:** D-124. **Amends:** D-128 (no "inherit").

## D-180 The gateway keeps a task list of its own
- **Date:** 2026-12-27
- **Decision:** Tasks work without any server. A server can be used for tasks or the calendar instead: the gateway proposes how to read it, shows a sample, and the owner approves with the device key. An agent may add a task, which asks; it cannot finish or delete one.
- **Reason:** A mapping file written by hand stood between the owner and the first task.
- **Amends:** D-145, D-155.

## D-181 The old config format is read for one more release
- **Date:** 2026-12-27
- **Decision:** This build reads both formats. The next release removes the old one. A test counts the config values, keys, commands and example files, so they do not grow back.

## D-182 Details settled while building phase 30
- **Date:** 2026-12-28
- **Status:** chosen while building (`docs/design/simplify-build-plan.md`, stages 1 to 6); say so to change one. Each point was checked against the code before it was written here.
- **Decision:**
  1. The pairing digits protect the Mac, not the phone. A wrong phone gets no `yes`, and a relay cannot choose its values before it has seen both sides. A party that holds the secret and can read the TLS connection could still pair a phone with a false gateway, or read the token; TLS and the client certificate are the protection there. A second tap on the phone would close that, and it is not built, so pairing stays one yes (D-177).
  2. A second gateway on the same state folder runs without a control socket. The first one holds the lock. The second audits `control_unavailable` and keeps serving phones, so a fault in the control socket never stops the gateway that serves them.
  3. `pair` needs `--force` when its output or its input is not a terminal. The code is the way in, so it is not printed or read from a pipe by accident.
  4. A tool's send and off marks outlive its server. Removing a server, or changing its address or command, keeps those marks under the server's name or program, and the same server added again takes them back. The rest of the tool's rule is reset (`ForgetServer`, `AdoptMarks`).
  5. An approval is bound to the tool definition it was queued with. The executor refuses a call whose schema hash no longer matches, so a changed tool cannot run a call the owner approved for its old definition.
  6. A new tool of an imported agent asks, as every new tool does. A changed tool of an imported agent is Off until the owner looks at it (`resetChangedToolRules`).
  7. A request with positional params is refused with `-32602`. A phone's `_meta.claudeCode` is dropped before the agent sees the request, because the adapter passes it to the Claude Code SDK, which can start the programs it names.
  8. A permission request is answered by the gateway alone only when all three hold: the session is in a turn, the request comes from the agent of the session's own project, and the session's own setting is on. Anything else, including a read error, goes to the phones.
  9. An old config whose default is the shell runner (`assistant-shell`) starts with the normal `assistant` as default. The gateway names the change once in its audit log (`config_ignored`), and setup shows it in the conversion notes.
- **Reason:** These are the points where the build chose a rule that the plan did not spell out, or that a reader of the code could take another way. Recording them keeps the next change from undoing one by accident.
- **Adds to:** D-177, D-178 and D-179. Nothing is superseded.

## D-183 An agent speaks only for its own sessions
- **Date:** 2026-12-28
- **Status:** a fix from the final review of phase 30; say so to change it.
- **Decision:**
  1. The gateway checks the session id in every agent message. A session belongs to the agent (project and runner) it was recorded with. An update, title or usage for another agent's session is dropped. A form for one is refused. A permission request for one is still asked, but under the project that really asks and with no session. Each is audited as `foreign_session`.
  2. An agent that answers `session/new` with a session of another agent gets no session, and the phone gets an error.
  3. A notification from an agent whose method starts with `_acpcode/` is dropped: those come from the gateway only.
  4. `devices remove` and `revoke-token` signal the process in `gateway.pid` only if it started before that file was written. A crash leaves the file, and the pid may belong to another program.
- **Limit:** one agent process holds all sessions of its project and runner, so the gateway cannot tell them apart when the agent names the wrong one of its own.
- **Reason:** Agent output is untrusted (ARCHITECTURE 3). Before this, an agent could write into another project's chat, or show its own request as another project's.
- **Adds to:** D-026, D-179, D-182 item 8.
