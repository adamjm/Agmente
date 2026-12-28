# Architecture

Read with [SPEC.md](SPEC.md). Decision IDs (D-n) refer to [DECISIONS.md](DECISIONS.md).

## 1. Layers

| Layer | Component | Job | Folder |
| --- | --- | --- | --- |
| Edge | Caddy | Terminate TLS. Require a client certificate (mutual TLS). Forward to loopback. | `deploy/Caddyfile` |
| Gateway: admission | `server.go`, `auth.go` | Reject before upgrade: Origin, rate limit, token, capacity. | `gateway/internal/server/` |
| Gateway: protocol guard | `guard.go`, `jsonv` | One JSON object per message; `cwd` inside roots; size caps; re-serialized as one line. | `gateway/internal/` |
| Gateway: agent control | `agent.go`, `runner.go`, `supervisor.go`, `client.go` | One agent per project and runner (host, podman, apple or srt runner, a lock per runner), id remapping, routing by cwd and sessionId, per-socket send queues. | `gateway/internal/server/` |
| Gateway: config and audit | `config`, `audit` | Validate the config file; one JSON audit line per event on stderr. | `gateway/internal/` |
| Gateway: sessions (phase 3) | `projects.go`, `store`, `subscribe.go`; approvals and idle close planned | Project registry, event log, subscribe and replay (D-028), approval queue, idle close. | `gateway/internal/server/`, `gateway/internal/store/` |
| Gateway: project data (phases 3, 6, 22, 24) | `git.go`, `gitexec.go`, `snapshot.go`, `watch.go`, `files_browse.go`, `files_read.go`, `upload.go`, `skills.go`, `mcp_servers.go` | Read-only git (D-034, D-035), files over the socket (D-166), skills, the MCP server list. | `gateway/internal/server/` |
| Gateway: notify (phase 3) | `push/`, `push_deliver.go` | APNs payloads (D-038), token-based auth, HTTP/2 send, cleanup and retry (D-053); triggers and suppression (D-054). | `gateway/internal/push/`, `gateway/internal/server/` |
| Gateway: setup and devices (phase 30) | `setup`, `pair`, `doctor`, `devices`; config, `devices.json`, `control.sock` | Write the config and program paths; pair a phone over the control socket and `/pair`; list and remove phones. Pure checks in `config`, the commands in `setup` | `gateway/internal/setup/`, `gateway/internal/pairing/`, `gateway/internal/control/`, `gateway/internal/devices/` |
| Project runtime | One container per project and runner | Run `bob acp` (or another runner's agent) and git as the project user. Podman on Linux, Apple `container` on a Mac (D-079), or `srt` processes on a Mac (the default; D-122, a weaker boundary). | `deploy/` (planned); Mac: `docs/REFERENCE.md` |
| App: transport | `ACPCodeTransport` (one WebSocket client, D-017), wrapped by `ACPClient` and `AppServerClient` | WebSocket, TLS, SPKI pinning, client certificate, 16 MiB message cap, connect timeout. | `ACPCodeTransport/`, upstream folders |
| App: security | Keychain store | Tokens, client identity, MCP headers. | `ACPCode/Security/` (new) |
| App: features | Home, Git, Preview, MCP, Skills screens | UI for the gateway features. | `ACPCode/Fork/` (new) |

Rule: new app code goes in new files under `ACPCode/Fork/` and `ACPCode/Security/`. Edits to upstream files stay small hooks (D-005).

## 2. Data flows

### 2.1 Connect and admission (phase 1)

```
Phone ──TLS + client cert──▶ Caddy :8443 ─▶ Gateway 127.0.0.1:8788  (HTTP upgrade request)
                               │                 │
                     no/invalid cert         1. Origin header?        ── yes ─▶ 403, close
                     ─▶ TLS alert              2. address locked out?  ── yes ─▶ 429, close
                                               3. token hash match?    ── no ──▶ 401, count failure, close
                                               4. under connection cap? ── no ──▶ 429, close
                                               5. upgrade (no agent yet; agents start per project on a routed request, D-025)
```

No agent process starts during admission. Every reject writes one audit line.

### 2.2 Message path and guard (phase 1)

```
Phone message ─▶ size ≤ maxMessageBytes? ── no ─▶ close 1009
             ─▶ exactly one JSON object?  ── no ─▶ close 1007
             ─▶ has params.cwd?           ── yes ─▶ realpath inside a root? ── no ─▶ JSON-RPC error -32602 to phone (not forwarded)
             ─▶ write line to agent stdin ─▶ stdin full? ── yes ─▶ pause socket until drain

Agent stdout line ─▶ length ≤ maxMessageBytes? ── no ─▶ drop, audit, close 1009
                  ─▶ valid JSON?               ── no ─▶ drop (agent log noise), audit
                  ─▶ send to phone ─▶ phone slow (buffer > max)? ── yes ─▶ pause agent stdout
Agent exits ─▶ pending requests get JSON-RPC -32000 "agent exited"; sockets stay open; next request starts a new agent after the exit (D-025)
Phone closes ─▶ the project's agent keeps running (D-025; D-006 superseded)
Phone slow (send queue over 2 × maxMessageBytes + 1 MiB) ─▶ close that socket 1013
```

### 2.3 Turn while the phone is away (phase 3)

```
Phone A ─prompt─▶ Gateway ─▶ bob acp (project container)
Phone A disconnects                       │
                                          ├─ session/update ─▶ event log (seq n, n+1, …)
                                          ├─ session/request_permission ─▶ approval queue
                                          │        └─▶ APNs push "approval needed"
Phone A or B reconnects ─▶ subscribe(afterSeq = last seen) ─▶ replay n…head ─▶ live stream
Phone answers ─▶ queue: first answer wins ─▶ response to bob
                └ second answer ─▶ "answered elsewhere"
No answer by timeout ─▶ queue selects a reject option (or `cancelled` if the request has none) ─▶ bob
```

Lifecycle (FR-45, D-016): a project's container starts on its first request (about 1.5 s until an existing session is loaded, RESULTS 2026-11-06) and stops after every session is idle for the idle time. A pending approval or a subscriber keeps it running. A request during a stop waits for the exit, then starts a new container with the same name. Files and `HOME` live on volumes, so Bob still has its sessions.

Failure path: the agent process dies. The gateway marks its sessions `error`, logs an event, and restarts the agent on the next request. After a restart, and only then, it forwards one `session/load` for a session the phone opens, keeps the agent's replay out of the log, and holds other requests for that session until a fence shows the replay is over (FR-20, F-12, D-029). A load or resume for a session that is live is answered by the gateway from its cached result and the log. Reason: a load on a live session is refused while a turn runs, and when idle it rebuilds Bob's session (MCP servers restart, F-19) and replays history that would enter the event log twice. The new agent starts only after the old process has exited, so two Bob processes never share a task store (F-21, D-014).

### 2.4 Read-only git (phase 3)

```
Phone ─git/status─▶ Gateway ─▶ container exec (project user):
                                 git --no-pager --no-optional-locks
                                     -c core.fsmonitor=false -c core.hooksPath=/dev/null
                                     status --porcelain=v2 --branch -z
                               env: GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
                               timeout 5 s ─▶ kill, error "git timeout"
                               output > cap ─▶ truncate, truncated:true
Phone ─git/diff(path)─▶ path in last status? ── no ─▶ error
                      ─▶ git … diff --no-ext-diff --no-textconv -- <path>
                      ─▶ path on deny-list? ── yes ─▶ name only, content hidden
```

Turn snapshot (D-036): list the files, hash them with `git hash-object --no-filters -w`, build a temporary index with `git update-index --index-info`, then `git write-tree`, at turn start and turn end. It never runs `git add`, so no clean filter runs (T-27); git still runs in the container.

### 2.5 Files and agent HTML (phases 5 and 22, changed in phase 30)

The signed file URLs and the files host are removed (D-176). The phone lists and reads a project's files, and uploads one file, over its own socket (D-115, D-117, D-166). Paths keep the rules of D-063: inside the project, no link out, no secret name.

Agent HTML is shown in a sandboxed web view with no network and no script bridge (D-074, D-075).

### 2.6 Tools: one list, one choice, one proxy (phase 30)

```
Mac admin ─mcp-server put─▶ gateway: mcp-servers.json, mcp-secrets.json (mode 0600)
Phone ─servers/put, delete (device-signed)─▶ the same list; a sandbox "none" entry is host-only
Coding session on host or srt ─▶ one server "gw" ─▶ proxy ─▶ per tool: Off hidden · Allow runs · Ask held for the owner
Container session ─▶ no gateway server at all
Bob's own <project>/.bob/mcp.json and <home>/.bob/settings/mcp.json ─▶ read by Bob, not by the gateway
```

- **No phone list.** A phone's `mcpServers` in `session/new`, `session/load` and `session/resume` is removed before the agent sees the request. The gateway audits how many entries it held (`mcp_phone_ignored`, a count only). `_meta.claudeCode` is dropped too (D-178; `mcp_guard.go`).
- **One choice per tool.** Off, Ask or Allow. Allow means the tool only reads, or what it does can be undone. A tool that sends never runs by itself. A new or changed tool asks. A tool the owner set Off stays Off.
- **When the owner is not asked.** Two cases only. The gateway answers an agent's permission request itself in a session whose own "act without asking" setting is on (D-128, D-179), never in the workspace. The proxy runs a tool set to Allow without holding it (D-140, D-178). Everything else goes to the phones. No project has a switch (D-179).
- **Approvals are bound to the definition.** A held call records the schema hash it was queued with, and the executor refuses it if the definition has changed since.
- **Removal and re-address keep the restrictions.** Removing a server, or changing its address or command, keeps its send and off marks under the same name or program (`ForgetServer` and `AdoptMarks`, D-178). Everything else asks again.
- **The proxy is the only way in.** The agent sees only the proxy. A server's address, command and secrets never reach the agent or the phone (K5).
- **Bob's own files are Bob's.** `projects/list` shows `ownMcp` for a project whose `.bob/mcp.json` holds servers. The gateway reads the file with the D-063 rules and never follows it out of the project.

### 2.7 Runner per session (phase 9, in progress)

Contract: `docs/design/per-session-runner.md`. D-125 supersedes the "fixed at creation" part of D-116, D-126 adds the Claude Code runner.

```
Phone ─session/new(cwd, _meta["acpcode/runner"]?)─▶ Gateway
        runner id absent or empty ─▶ the project's runner (projects.runner, the project's default)
        runner id not in the config ─▶ JSON-RPC error -32602 (not forwarded)
        agent key = (project, runner)
            the project's own runner ─▶ key "<projectId>"          container "acpcode-<projectId>"
            any other runner         ─▶ key "<projectId>@<runner>"  container "acpcode-<projectId>-<runner>"
        no agent for the key? ─▶ start one: runner command, runner's secrets file, runner's domains and read paths
        session/new succeeds ─▶ record sessions.runner, only when it differs from the project's runner
Phone ─prompt, subscribe, load for an existing session─▶ route by sessions.runner, else the project's runner
```

- **Agent key.** The key for the project's own runner is the project id, so code that looks up a project's agent still finds the default one. Another runner uses `<projectId>@<runner>`. Two runners may run in one project at once, each with its own process.
- **Lock and names.** The lock file is per runner (`<home>/.acpcode-<runner>.lock`), so two runners in one project do not collide. Container names (podman, apple) are `acpcode-<projectId>` for the project's own runner and `acpcode-<projectId>-<runner>` for another. `HOME` stays per project.
- **Whole-project actions.** Stop, state, idle stop and shutdown reach every agent of a project.
- **Session records.** `sessions.runner` is NULL when the session uses the project's runner (schema 11). `_acpcode/sessions/index` returns the effective runner on each row.

```mermaid
flowchart LR
  P[Phone] -->|"session/new + _meta acpcode/runner"| G[Gateway]
  G -->|"runner absent: project default"| K{"agent key (project, runner)"}
  K -->|"project's own runner"| A1["agent: key = projectId"]
  K -->|"another runner"| A2["agent: key = projectId@runner"]
  A1 --> R1["srt: Bob, Bob secrets, Bob domains"]
  A2 --> R2["srt: claude-agent-acp, claude.env, model gateway domain"]
  G -->|"session recorded"| DB[("sessions.runner")]
```

### 2.8 Separate worktree (phase 9, in progress)

```
Phone ─_acpcode/projects/createWorktree {projectId, runner?}─▶ Gateway
        project is a git repository with a commit? ── no ─▶ -32602
        project is itself a worktree project?     ── yes ─▶ -32602
        runner kind is srt?                       ── no ─▶ refused
        git worktree add -b acpcode/<runner>/<8 hex> <parent path>-<runner>-<8 hex>   (from the parent's current HEAD)
        register child project: parent_id = parent, branch = acpcode/<runner>/<8 hex>, runner = chosen runner
        ─▶ result: the child project object
Phone ─session/new(cwd = child path, _meta["acpcode/runner"])─▶ the child's agent, in the sibling folder
```

- **Optional.** The app makes a worktree only when the person ticks "Separate worktree". Otherwise the session uses the project folder.
- **Sibling folder.** The path is the parent's path plus `-<runner>-<8 hex>`, inside the same project root, so the cwd rule (FR-6) holds with no new root.
- **Child project.** It is listed like any project, with `parentId` and `branch`. Its name is `<parent name> (<runner name>)`. A worktree project cannot have a worktree.
- **Sandbox allowances (srt only).** A worktree's git directory is `<parent>/.git/worktrees/<name>`, outside the worktree folder, and its objects are in the parent's `.git`. Under srt the agent's write list for a worktree project is widened by: the worktree's own git directory; and, in the common git directory, `objects`, `refs`, `logs` and `packed-refs`. `hooks` and `config` are never writable (D-122), so the agent still cannot plant a program that git or the person runs later. The parent's working files stay unwritable for the child's agent, apart from those git paths.
- **Merge.** The gateway never merges. The person merges the branch back, for example with `git merge acpcode/<runner>/<8 hex>` in the parent.

### 2.9 Runner secrets and domains (phase 9, in progress)

Each runner entry may carry `secretsFile`, `allowedDomains` and `allowRead` (D-126). At config load, an absent `allowedDomains` or `allowRead` takes the shared `runner` value, and the result is held on the `AgentRunner`. The runner side reads them only from there.

- **Secrets file.** Absolute, a regular file, no group or other access (0600), and it never sets `HOME` or `PATH`. Its names must be in the runner's `envPassthrough`. The gateway passes the values in the process environment, never in argv, a settings file or a log (D-083).
- **Claude Code runner.** `claude-agent-acp` runs the `claude` CLI. Its file holds `ANTHROPIC_AUTH_TOKEN` (the secret), and the non-secret `ANTHROPIC_BASE_URL`, `ANTHROPIC_MODEL`, `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS` and `CLAUDE_CODE_EXECUTABLE`. Under srt it may reach only `model-gateway.example.com`.
- **Bob next to it.** Bob's key and hosts stay in Bob's entry. A runner does not see another runner's secrets file or hosts.

### 2.10 Bottom tab bar (phase 16, not built)

Plan: `docs/design/area-tab-bar-plan.md`, D-156. App only.

```
tap a tab ─▶ save navigationPath for the old tab ─▶ restore the new tab's path (Productivity: Today)
serverSessionId changes ─▶ tab = productivity if the session's project is the workspace, else code
                         ─▶ update that tab's path only
```

A tab switch sends nothing to the agent and answers no approval. Reopening a session uses the normal open path (subscribe, D-039).

### 2.11 Productivity area (phases 10 to 15, in part)

- **Workspace and proxy.** A workspace session runs `omp` under `srt` and gets one MCP server, the gateway proxy, with a per-session token on loopback. The proxy applies each tool's rule. Upstream URLs and secrets stay in the gateway (D-139, D-140).
- **Proposals.** An `asks` call is held in a live session, or stored in a run and executed at most once after approval of its hash (D-141).
- **Routines.** The gateway schedules runs and keeps versioned definitions in the state folder (D-143, D-144). A run can attach short notes, with the gateway tool `gateway_note`, to events and tasks it read itself.
- **Tasks.** The gateway keeps its own task list (`own_tasks`) and works with no server. A server can be used for tasks or for the calendar instead: `source/propose` reads the tool, shows a sample, and `source/set` stores the mapping after the device signs it (D-180). A task the agent adds asks first; no tool finishes or deletes one. The host's `mapping put` still works, unlisted.
- **Change notice and health.** Sockets that read a productivity method get `_acpcode/productivity/changed {what}`, with no content. Server health is checked with `initialize` and `tools/list` only. `sandbox: "none"` servers are not checked.
- **Retention.** A sweep removes old run sessions and the items of unmapped servers (D-157).
- **Setup.** Listing `assistant` in `agents` turns Productivity on. `setup` finds the programs, saves the model settings in `<stateDir>/productivity/omp` and makes the workspace folder. `initialize` says `productivity: "on"` or `"off"`.
- **App.** When the gateway cannot be reached, the app shows its protected copy with its age and offers no approval. New tasks wait in a queue. After a cold launch with no connection the area is not shown (open).

Trust: results from upstream tools and notes written by a model are untrusted text. The app shows a note as plain text, marked as the assistant's.

### 2.12 Files, one MCP list, builder and harness proof (phases 22 to 27)

Contract: `docs/design/goals-build-plan.md`. Decisions D-163 to D-169.

```
Phone ─files/list, files/read, artifacts/list─▶ Gateway: path rules of D-063, no secret content ─▶ chunks on the same socket
Phone ─mcp/servers/put (signed)─▶ device key check ─▶ mcp-servers.json, mcp-secrets.json ─▶ tool catalogue, new tools unreviewed
Coding session on host or srt ─▶ one server "gw" ─▶ proxy ─▶ rule: Off hidden · Runs passes · Asks or unreviewed held for the owner
Agents project ─▶ any runner writes <slug>/ ─▶ builder/check (hash) ─▶ builder/import (same hash) ─▶ new routine version, off
                                                     tools: device signature ─▶ read-only copy under <stateDir>/agent-tools/<hash>
```

- **Files.** The bytes go to the app and are never served as a page, so any file type can be read. A file that changes between chunks is refused, not mixed.
- **Which runners get the proxy.** A runner that can reach the gateway's loopback: the sandbox, on the port it is given (D-175). A container cannot reach it, so it gets no gateway server at all, and its secrets are never sent (K5, D-178).
- **Agent tools.** The code is hashed again before each start and runs under `srt` with an empty HOME. A changed file does not start.
- **Isolation.** Each runner can have its own kind. Runners in one project still share its folder and HOME, so the weakest one sets the level for the project.
- **Harness proof.** A workspace harness other than omp starts only while a probe record in which every cell passed matches the installed binary.

### 2.13 Pairing a phone and its devices (phase 30)

```
Mac: pair ─▶ control.sock (the owner's uid only) ─▶ window: 32-byte secret, kept as its hash, 5 minutes
Phone ─▶ wss /pair, Authorization: Bearer <secret>      (no other path accepts the secret)
Gateway ─▶ hello {commit}                               commit = SHA-256(domain, gatewayId, nonce)
Phone ─▶ offer {name, publicKey}                        only after a valid hello
Gateway ─▶ check {nonce, gatewayId}                     the phone checks the commit first
Both screens ─▶ six digits from SHA-256(domain, gatewayId, nonce, key hash, secret hash)
Mac: person types yes ─▶ device + key stored in one step ─▶ paired {token} ─▶ close
```

- The code works once and for five minutes. The first valid offer takes the window; a second socket with the secret gets `used`.
- The digits protect the Mac: a wrong phone gets no `yes`, and a relay cannot choose its values before it has seen both sides. They do not protect the phone, which accepts what TLS brings. TLS and the client certificate do that (D-177).
- The device id and a hash of its token are kept in `<stateDir>/devices.json`; its public key is kept in the database. Removing a device closes its sockets and revokes its key, and the running gateway reloads at once.

## 3. Trust boundaries

1. Internet to Caddy: only clients with a certificate from your client CA pass.
2. Caddy to gateway: loopback only. `trustProxy` is on when `address` is set, because a proxy stands in front. The gateway then trusts `X-Forwarded-For` only from a loopback peer, and uses only the last entry, which the proxy wrote.
3. Gateway to agent: the agent is untrusted output. Its lines are size-capped and parsed. It runs as another user in a container, or under `srt` with a Seatbelt profile (D-122). Each runner gets only its own secrets and hosts (D-126). An agent speaks only for the sessions recorded with it, and never sends the gateway's own `_acpcode/*` messages (D-183).
4. Repository content: untrusted. It can carry git config that runs programs (F-20).
5. Agent HTML and images: untrusted. Sandboxed in the app (FR-37, FR-39).

## 4. Design choices

- Go gateway with one dependency, `coder/websocket`, checked by a wire-level test suite in Node. See D-021, which supersedes D-001.
- ACP on the wire, plus `_acpcode/*` methods. See D-002.
- Mutual TLS at Caddy and hashed bearer tokens at the gateway. See D-003.
- Phases ordered so that no-credential work comes first; sessions and git are built against a fake agent. See D-004.
- Gateway lives in `gateway/` in the fork. See D-005.
- Phase 1 keeps one agent per connection; phase 3 moves to one per project. See D-006.
- Event log in SQLite through `modernc.org/sqlite`, WAL, `synchronous=NORMAL`, in `gateway/internal/store`. See D-023, which supersedes D-007.
- Git and Bob run in the project container. See D-008.
- A runner is chosen per session, and an agent is keyed by (project, runner). See D-125, which supersedes the "fixed at creation" part of D-116.
- Claude Code runs as a runner through `claude-agent-acp`, with per-runner secrets and domains. See D-126.
- The gateway never approves on its own. See D-009; the two exceptions are in section 2.6 (D-128, D-140, D-179).
- The overlay replaces `CLAUDE.md` and leaves the upstream `README.md`. See D-010.
- The shared `.claude/` files are tracked in git. See D-011.
- One short config file, written by `setup` and read in its old form for one release. Phones and program paths live in the state folder (D-176, D-177, D-181).
