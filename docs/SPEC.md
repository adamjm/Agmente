# Spec: ACP Code for IBM Bob (fork)

**Status:** Draft v0.1 · **Owner:** Adam Makarucha · **Date:** 2026-11-05

## 1. Purpose

This fork makes ACP Code, an iOS client for ACP coding agents, a safe remote client for IBM Bob Shell over the public internet, without a VPN.

The fork adds a server component, the **gateway**. The gateway replaces `@rebornix/stdio-to-ws`. It authenticates every connection, keeps agent sessions running when the phone is away, and serves project data (git state, files, MCP and skill config) to the app.

The app gets the session experience of the Claude mobile app: start a session in any registered project, leave, and come back to it at any time.

## 2. Scope

**In scope**

- Gateway (Go, folder `gateway/`, D-021): authentication, ACP proxy, agent process control, project registry, event log, approval queue, push notifications, read-only git state, signed file URLs, MCP and skill management.
- iOS app changes: secret storage, transport hardening, projects and sessions home, Bob support, image and HTML rendering, git views, MCP and skill screens.
- Deployment examples: Caddy with mutual TLS, systemd unit, one container per project.
- IBM Bob Shell as the primary agent. Other ACP agents must keep working where they do today.

**Out of scope**

- Git write actions (commit, push, discard).
- Codex app-server features beyond what works today.
- Android, web or desktop clients.
- Sending changes upstream or merging upstream changes in. This is a hard fork (D-005, D-017).
- Multi-user tenancy. One person owns the gateway; that person may have several devices.

## 3. Background and findings

All findings come from the review doc and from code at the versions below. Source IDs refer to section 10.

| ID | Finding | Source |
| --- | --- | --- |
| F-1 | `stdio-to-ws` 0.2.0 checks no credential. `verifyClient` only checks `Origin`, and only when `corsOrigin` is set. | [S2] `dist/stdio-to-ws.js` |
| F-2 | `stdio-to-ws` listens on all interfaces (`new WebSocketServer({ port })`). | [S2] |
| F-3 | With `--persist`, any client that sends a known `X-Client-Id` reattaches to a live agent and receives its buffered output. | [S2] `handleWebSocketConnection` |
| F-4 | `stdio-to-ws` spawns one agent per connection, with no cap. | [S2] |
| F-5 | ACP Code stores the bearer token and Cloudflare client secret as plain Core Data string attributes. | [S1] `ACPCode.xcdatamodel` `StoredServer` |
| F-6 | ACP Code's WebSocket uses `NWConnection`. App Transport Security does not cover it. The default scheme is `ws`. | [S1] `URLSessionWebSocketProvider.swift`, `AppViewModel.swift:15` |
| F-7 | ACP Code accepts inbound frames up to `Int.max` bytes. | [S1] `parseFrameFromBuffer` |
| F-8 | ACP Code always sends `mcpServers: []`. | [S1] `ServerViewModel.swift:894, 1234, 1328` |
| F-9 | ACP Code extracts only text from agent content blocks. Image, resource and resource-link blocks are dropped. | [S1] `SessionUpdateParsing.swift` |
| F-10 | ACP Code builds its file-change list from tool-call kinds and titles. | [S1] `FileChangesSummaryView.swift` |
| F-11 | Bob 2.0.9 `initialize` returns `loadSession: true`, session `list`, `delete`, `resume`, `close`, `promptCapabilities.image: true`, `embeddedContext: true`, `mcpCapabilities.http: true`, `authMethods: [sso]`, `_meta["bob/extensions"].version: 1`. | [S3] live probe, fixture `gateway/test/fixtures/bob-initialize-2.0.9.json` |
| F-12 | Bob's `loadSession` and `resumeSession` call `disposeExistingSession` first. If the session is running a turn in the same process, Bob refuses with `-32600` "Session is already running a prompt" and the turn continues. If it is idle, Bob throws the session away, rebuilds it and replays the history as coalesced `session/update` notifications (one per message) after the response. The check covers only sessions in the same process (D-014). | [S3] package source (minified); live probe on 2.0.7 and 2.0.9, 2026-11-06 |
| F-13 | Bob requires license consent. Without stored consent and without client `elicitation.form`, `session/new` fails. `--accept-license` records consent. | [S3] package source; [S4] |
| F-14 | Bob reads `BOB_API_KEY`. Its only ACP auth method is browser SSO. | [S4] |
| F-15 | Bob checks folder trust against its own process working directory, not `session/new` `cwd`. On 2.0.9 a folder with no entry in `$HOME/.bob/trustedFolders.json` is trusted, and only an exact-path `DONT_TRUST` entry is refused (2.0.7 refused folders with no entry). `--trust` trusts all workspaces. Bob's trust check is therefore not a folder control (D-013). | [S4]; [S3] live probe and package source, 2026-11-06 |
| F-16 | Bob reads MCP config from `~/.bob/settings/mcp.json` and `<project>/.bob/mcp.json`, with keys `disabled` and `alwaysAllow`. SSE transport is removed. | [S5] |
| F-17 | Bob loads skills from `<project>/.bob/skills/<name>/SKILL.md` and `~/.bob/skills/`. Names are lowercase kebab-case, at most 64 characters. | [S6] |
| F-18 | Bob exposes skills and MCP prompts as slash commands through `available_commands_update`. | [S3] package source |
| F-19 | Bob starts each configured MCP server once per ACP session. | [S4] |
| F-20 | A repository can make git run programs through `core.fsmonitor`, `diff.external`, textconv drivers, `core.pager` and clean filters. | [S7] |
| F-21 | Two Bob processes with one `HOME` can open the same session at once: neither refuses. A turn that the second process completed (`end_turn`) was missing from the stored history afterwards. Bob logged no lock or conflict error (D-014). | [S3] live probe on 2.0.9, 2026-11-06 |
| F-22 | Bob 2.0.9 does not forward MCP image content over ACP. A tool that returns `[text, image/png]` gives a `tool_call_update` whose `content` holds only the text block, and whose `rawOutput` is `{"result": <text>}`. No `image` block reaches the client (RESULTS 2026-11-07). The follow-up (RESULTS 2026-11-07, Q-2) shows the same for an embedded resource (blob), a `resource_link`, and two images in one result: text only, images dropped without a note. | [S3] live probe `gateway/scripts/probe-bob-open-questions.mjs`, 2026-11-07 |
| F-23 | Bob 2.0.9 `session/resume` accepts a changed `mcpServers` list. Adding an HTTP server connects it during the resume (`server/discover`, `initialize`, `tools/list`), and its tool is callable on the next prompt. Resuming with `[]` drops it: no request reaches the server, and the tool is absent. Bob sends `server/discover` before `initialize`; a server that answers `-32601` to it still works (RESULTS 2026-11-07). | [S3] live probe, 2026-11-07 |
| F-24 | Bob 2.0.9 invokes a skill added to `<project>/.bob/skills/<name>/SKILL.md` in a running session on the next prompt, with no `session/load`. No `available_commands_update` is sent when the file is added. The command list is refreshed by `session/load` (its replay starts with `available_commands_update`) and by a new `session/new` (RESULTS 2026-11-07). | [S3] live probe, 2026-11-07 |
| F-25 | Bob 2.0.9 advertises `sessionCapabilities.close` and answers `session/close {sessionId}` with `{}`. The closed session stays loadable: a later `session/load` succeeds and replays history, and a prompt then completes. Not tested: close during a turn (RESULTS 2026-11-07). | [S3] live probe, 2026-11-07 |

## 4. Requirements

### 4.1 Functional

| ID | Requirement | Priority | Phase |
| --- | --- | --- | --- |
| FR-1 | The gateway rejects a WebSocket upgrade with HTTP 401 unless the request carries a valid bearer token. It spawns no agent for a rejected request. | Must | 1 |
| FR-2 | The gateway refuses to start if its listen host is not a loopback address. | Must | 1 |
| FR-3 | The gateway rejects an upgrade request that carries an `Origin` header with HTTP 403. | Must | 1 |
| FR-4 | The gateway starts agents only from the command in its config. The client cannot set the command, arguments or environment. | Must | 1 |
| FR-5 | The gateway caps open connections per identity: a connection over the cap gets HTTP 429 before upgrade. It caps running project agents in total: a request that would start one more gets a JSON-RPC error (D-025). | Must | 1 |
| FR-6 | The gateway rejects ACP requests whose `cwd` is not inside a configured project root (after `realpath`). It returns a JSON-RPC error and does not forward the request. | Must | 1 |
| FR-7 | The gateway accepts exactly one JSON-RPC object per WebSocket message. It closes the socket with code 1007 for arrays, multiple lines or invalid JSON. | Must | 1 |
| FR-8 | The gateway rate-limits failed authentication per client address. | Must | 1 |
| FR-9 | The gateway writes an audit log line for each connect, reject, disconnect and ACP method name. It never logs prompt text, tool output or tokens. | Should | 1 |
| FR-10 | The app stores tokens, Cloudflare secrets and client certificates in the Keychain with `kSecAttrAccessibleWhenUnlockedThisDeviceOnly`. It migrates existing Core Data values and erases them. | Must | 2 |
| FR-11 | The app connects to hosted endpoints over `wss://` only. `ws://` is allowed in two cases. (a) Debug builds, to loopback hosts. (b) Servers marked "Local only", to loopback, `.local` and RFC 1918 hosts, in any build. A "Local only" server refuses every other host, and the form warns that its token travels unencrypted. Tailscale (`100.64/10`) and every other `ws://` host are refused. New servers default to `wss` with "Local only" off (D-018, D-019). | Must | 2 |
| FR-12 | The app caps inbound frames and reassembled messages and closes with code 1009 when a cap is exceeded. | Must | 2 |
| FR-13 | The app supports optional SPKI pinning per server. | Should | 2 |
| FR-14 | The app presents a client certificate for mutual TLS when one is configured. | Should | 2 |
| FR-15 | The app sets `NSFileProtectionComplete` on its Core Data store and excludes it from backup. | Should | 2 |
| FR-16 | The gateway keeps one agent process per project, alive independent of phone connections. | Must | 3 |
| FR-17 | The gateway has a project registry. A project path must be inside a configured root. The gateway trusts the folder for Bob at registration. | Must | 3 |
| FR-18 | The gateway writes every agent-to-client message for a session to a persistent event log with a sequence number that increases by 1. | Must | 3 |
| FR-19 | `_acpcode/sessions/subscribe` with `afterSeq` replays the logged events after `afterSeq`, then streams live events. | Must | 3 |
| FR-20 | The gateway never sends `session/load` or `session/resume` to the agent for a session that is live in that agent. It sends them only after an agent restart and only when no turn is running. | Must | 3 |
| FR-21 | `_acpcode/sessions/index` returns every session with project, title, status (`idle`, `running`, `awaiting_approval`, `error`), last activity and unread count. | Must | 3 |
| FR-22 | The gateway holds each `session/request_permission` until a device answers. The first answer wins. After a timeout it rejects. It never approves on its own. | Must | 3 |
| FR-23 | The gateway sends an APNs push when a turn ends, an approval is needed or a session fails. The payload holds only the project name, session ID and event type, except that an approval payload also holds a short summary of the tool call (D-111). | Should | 3 |
| FR-24 | The gateway closes an agent session after an idle time with no running turn and no subscriber. | Should | 3 |
| FR-25 | Every device of one identity sees the same projects and sessions. | Should | 3 |
| FR-26 | The app home screen lists sessions grouped by project, newest first, with a status badge. The new-session sheet picks a project, not a path. | Must | 3 |
| FR-27 | The gateway serves read-only git state: `_acpcode/git/status`, `git/diff`, `git/log`, `git/turnDiff`, and the `git/changed` notification. | Must | 3 |
| FR-28 | Git runs inside the project container as the project user, with the safe flags in ARCHITECTURE.md. | Must | 3 |
| FR-29 | Git file paths come only from the current status output and are passed after `--`. | Must | 3 |
| FR-30 | The gateway hides the content of files that match the secret deny-list in all diffs. | Must | 3 |
| FR-31 | The app shows a branch chip, a Git tab and the turn diff in the file-change row when the gateway is present. | Should | 3 |
| FR-32 | The gateway starts Bob with `--accept-license`, without `--auto-approve` and without `--trust`, from a pinned installed version, with `BOB_API_KEY` from a secrets file. | Must | 4 |
| FR-33 | The app handles `plan_update`, `plan_removed`, `session_info_update` and `usage_update`. | Should | 4 |
| FR-34 | The app sets the start mode with `_meta["bob/mode"]` and changes it with `session/set_mode`. | Should | 4 |
| FR-35 | The app shows a clear error when the agent needs authentication. | Should | 4 |
| FR-36 | "Delete session" calls `session/delete` when the agent advertises it. | Could | 4 |
| FR-37 | The app renders inbound `image`, `resource` (image blob) and `resource_link` (image URI) content with ImageIO downsampling and a MIME allow-list. | Must | 5 |
| FR-38 | Replaced by FR-86 (D-176): the files host and signed URLs are removed. The gateway issues short-lived signed URLs for project files. It refuses paths outside the project root, including through symlinks. | Must | 5 |
| FR-39 | The app shows agent HTML in a sandboxed `WKWebView`: non-persistent data store, injected CSP, a content rule list that blocks network loads, navigation locked to the preview scheme, scripts off by default. | Must | 5 |
| FR-40 | Replaced by FR-118 (D-178): the phone owns no MCP list. The app keeps a list of client-owned MCP servers only the phone knows (HTTP, with headers in the Keychain), and sends its enabled entries on the next `session/new` or `session/resume` when the agent advertises `mcpCapabilities.http`. The gateway's own list is not in the app (FR-41, D-107). | Should | 6 |
| FR-41 | Replaced by FR-118 and FR-119 (D-178). Two parts. (a) The gateway exposes Bob's MCP config: list servers and set `disabled` and `alwaysAllow` in `mcp.json` (D-084, D-089). (b) The gateway owns a global list of MCP servers (D-107) that the Mac admin edits with `acpcode-gateway mcp-server`. The phone lists it with no secret, command or query, and picks servers per session by id. The gateway resolves the ids, sends the entries to the agent in the session request, stores each session's set, and refuses a change while a turn is open. The gateway never writes an MCP server into a file (D-084). | Should | 6 |
| FR-42 | The gateway acts as one aggregating MCP server that filters `tools/list` and `tools/call` by per-tool toggles. | Could | 6 |
| FR-43 | The gateway exposes skills: list, put and delete, with name validation, a size cap and atomic writes. The app requires Face ID to save a skill. | Should | 6 |
| FR-44 | The app supports ACP elicitation forms. | Should | 6 |
| FR-45 | The gateway starts a project's container and Bob on the first request for that project (session, prompt or git call), not at registration. It stops Bob and the container when every session in the project has been idle for the idle time (no running turn, no pending approval, no subscriber). It starts a new container only after the old one has exited, and never runs two for one project (D-015, D-016). Project files and `HOME` persist across stops. | Must | 3 |
| FR-46 | The phone uploads files of at most 10 MiB each into a registered project folder, one upload at a time, never over an existing name, and the gateway writes each so no other file is replaced (D-115, D-117). The phone queues up to 20 files and sends them in order. | Should | 6 |
| FR-47 | The person chooses the runner for each session. `session/new` takes an optional `_meta["acpcode/runner"]` and `_acpcode/sessions/create` an optional `runner`. Absent or empty means the project's runner (`projects.runner`, now the project's default). An id that is not a configured runner is refused with `-32602`. The gateway records the session's runner and routes the session's later requests to it. An agent is keyed by (project, runner), so two runners may run in one project at once (D-125, supersedes the "fixed at creation" part of D-116). Status: in progress. | Must | 9 |
| FR-48 | `_acpcode/projects/createWorktree {projectId, runner?}` makes a git worktree of a project as a sibling folder on a new branch `acpcode/<runner>/<8 hex>`, and registers it as a child project. It is refused with `-32602` when the project is not a git repository with a commit, is itself a worktree project, or the folder cannot be made. It is available only under the `srt` runner, which widens its write list for the worktree's git directory and never for `hooks` or `config`. The gateway does not merge the branch (D-125). Status: in progress. | Should | 9 |
| FR-49 | `_acpcode/projects/list` returns `parentId` and `branch` for a worktree project, omitted when empty. | Should | 9 |
| FR-50 | `_acpcode/sessions/index` returns `runner` on each session: the session's recorded runner, else its project's runner. | Should | 9 |
| FR-51 | Each runner may have its own `secretsFile`, `allowedDomains` and `allowRead`. The runner reads secrets only from its own entry. A list that is absent falls back to the shared `runner` list. Under kind `srt`, every runner must have at least one domain. The Claude Code runner (`claude-agent-acp`) takes its token from `ANTHROPIC_AUTH_TOKEN` in its secrets file, never `ANTHROPIC_API_KEY` (D-126). Status: in progress. | Must | 9 |
| FR-52 | The gateway has at most one productivity workspace project, runs only the configured `omp` runners in it, and only under `srt`. | Must | 10 |
| FR-53 | A workspace session receives one MCP server, the gateway proxy. Server URLs, commands and secrets never reach the agent or the phone. Phone MCP entries are refused there. | Must | 10 |
| FR-54 | The proxy requires a per-session token and listens on loopback only. | Must | 10 |
| FR-55 | Partly replaced by FR-119 (D-178): a new or changed tool asks, and is not Off. Each tool is Runs, Asks or Off. A new or changed tool is Off. Off tools are not listed and a call to one is refused. | Must | 10 |
| FR-56 | An Asks call in a live session is held until the owner answers; no answer runs nothing. | Must | 12 |
| FR-57 | An Asks call in a routine run is stored with its exact arguments and executed at most once, only after approval of those arguments. It expires otherwise. | Must | 12 |
| FR-58 | A rehearsal executes no tool that is not classed `read`, and its records can never execute. | Must | 12 |
| FR-59 | Auto-approve, `alwaysAllow`, connector grants and intent tokens have no effect in, and no access to, the workspace. | Must | 10 |
| FR-60 | A routine may narrow tool rules and never widen them. | Must | 14 |
| FR-61 | The gateway owns routine schedules (section 2 flow B and D). One run per routine and slot. | Must | 10 |
| FR-62 | Routine files are versioned in the state folder. An edit pauses the routine until rehearsed. They hold no permissions. | Must | 14 |
| FR-63 | The gateway builds Today, Upcoming and Tasks from mapped read tools, without a model. Model notes are marked as such. | Must | 13 |
| FR-64 | The app has separate Code and Productivity areas. | Must | 11 |
| FR-65 | The app shows a cached copy with its age when the gateway cannot be reached, and allows no approval then. | Must | 13 |
| FR-66 | The owner can create a routine from a description, a session or a template. | Should | 14 |
| FR-67 | Connected to a gateway, the iOS app has a tab bar with Code, Projects and, when the gateway has the workspace, Productivity: under the composer on a narrow screen, at the foot of the side column on a wide one. Code and Projects keep their own screen; Productivity opens on Today; a tab switch sends no prompt and answers no approval (D-156). | Should | 16 |
| FR-68 | The owner picks a build harness and a run harness from oh-my-pi, Claude Code and Bob. | Should | 20 |
| FR-69 | A harness is offered only when the gateway's own probe has recorded every capability cell for the installed version. Any other id is refused. | Must | 17 |
| FR-70 | The owner starts an agent from a built-in template. | Should | 20 |
| FR-71 | A predefined builder agent with gateway-owned skills builds an agent in a session the owner sees. It has gateway-local tools only and changes the host only by proposing steps. | Should | 20 |
| FR-72 | The gateway carries out a host build step only after the owner approves its exact content with a signature from an enrolled device key, and at most once. The same signature is needed to loosen a tool rule and to promote. | Must | 19 |
| FR-73 | Host steps are typed: install (download), build, files, MCP server, secret, sandbox policy, tool rule, mapping, check and manual. There is no free command step. None can change the gateway, its tokens, keys or audit log, or use an admin password. Installed code is read-only, checked by hash before each start. | Must | 19 |
| FR-74 | Once this feature is running, building and running a new agent needs no gateway rebuild or restart. | Must | 20 |
| FR-75 | An agent's sandbox reaches only its model endpoint and the gateway proxy, only its own folders, and controls no app. | Must | 17 |
| FR-76 | A Mac app is reached only through a broker MCP server that is limited to that app, and the agent only through the proxy's allowed tools. | Must | 18 |
| FR-77 | Builder, test, run, chat and owner sessions do not share a process or HOME. The agent cannot write its harness config or working folder, and the model is fixed by the gateway. | Must | 17 |
| FR-78 | The gateway tests an agent on its exact run harness in its sandbox, with no upstream write. | Must | 18 |
| FR-79 | An agent is promoted, runs or is chatted with only when its current version has a passing test record matching the harness, model, config, sandbox policy, servers, tool schemas and rules. Running needs promotion; a manual run is no exception. | Must | 18 |
| FR-80 | A promoted agent can be scheduled, run now or chatted with. Its narrowing and limits hold in a chat, also after a reload. An older version can be copied forward. | Should | 21 |
| FR-81 | A cloud harness, for build or run, needs the owner's acknowledgement per agent. | Must | 18 |
| FR-82 | A Mac app is driven by a script tool set: a manifest and one script per tool, run by the gateway's runner, which passes parameters as values and never builds script text. | Must | 18 |
| FR-83 | Every tool is reversible or irreversible. An irreversible tool is never Runs or pre-allowed; each call needs approval of its exact arguments. A new tool is irreversible until the owner says otherwise. | Must | 18 |
| FR-84 | Before promoting, the owner sees all code and scripts, the skills, each tool's class, rule and reversibility, the sandbox policy and the test result. | Must | 20 |
| FR-85 | The builder can write, download and build MCP tools and create any number of skills for an agent. Nothing it makes runs until the owner approves it. | Should | 20 |
| FR-86 | The app lists a project's folders and files, one level at a time, and opens, previews and shares a file, through the gateway's own socket. A secret file's content is never sent. | Must | 22 |
| FR-87 | The app lists the files a session or a routine run created or changed, also ignored files and in a folder that is not a repository. | Must | 22 |
| FR-88 | A schedule is weekly, an interval, monthly or one date. A missed slot sends one push with no name. | Should | 23 |
| FR-89 | The new-session sheet offers model and mode, from what the runner last offered on the device. | Should | 23 |
| FR-90 | A run can be opened from the routine on iPhone, and the skills screen from the project. | Should | 23 |
| FR-91 | A session opens with its last turns; earlier ones load on request. | Should | 23 |
| FR-92 | The app keeps trying to reconnect while in the foreground, and stops on an authentication refusal. | Should | 23 |
| FR-93 | The owner may set how long inactive sessions are kept. Off by default. | Could | 23 |
| FR-94 | The phone adds, changes and removes gateway MCP servers, each change signed by the enrolled device key. It cannot make a server run outside the sandbox. | Must | 24 |
| FR-95 | A stored secret is never returned, and is never sent to a changed address. | Must | 24 |
| FR-96 | The app tests a gateway MCP server and lists its tools without calling one. | Should | 24 |
| FR-97 | In a coding session whose runner can reach the gateway's loopback, gateway MCP servers go through the proxy, and a tool nobody reviewed asks the owner. | Must | 24 |
| FR-98 | The builder is a coding session in the Agents project, on any runner, model and approval level. | Must | 25 |
| FR-99 | The gateway checks an agent folder and imports exactly the bytes the owner saw, as a new version that is off. | Must | 25 |
| FR-100 | Imported tool code needs the device signature, is read-only, is checked by hash before each start, and runs under `srt` with its tools Off. | Must | 25 |
| FR-101 | An agent version holds up to 8 skills. | Should | 25 |
| FR-102 | Each runner may have its own isolation kind, and the app shows it. | Must | 26 |
| FR-103 | The workspace runs a harness other than omp only with a current probe record in which every cell passed. | Must | 26 |
| FR-104 | Replaced by FR-116 and FR-117 (D-177). The owner pairs a phone by scanning a code. An opened link never adds a server. | Should | 27 |
| FR-105 | The app has one new-session sheet, one approvals inbox and one badge component, and a status dot means status only. | Should | 27 |
| FR-106 | Replaced by FR-114 (D-176). A host command turns the productivity area on: it finds the programs, makes the workspace, adds the runners and the block, and checks the result before it writes. It shows the change, asks, and keeps a backup. | Should | 28 |
| FR-107 | The setup never prints, stores or takes a key as an argument, and no socket method can run it or change the config. | Must | 28 |
| FR-108 | The gateway gives the workspace's omp agents the saved model settings at each start. | Should | 28 |
| FR-109 | The app says when Productivity is off on a gateway, how to turn it on, and lets the person hide the tab. | Should | 28 |
| FR-110 | A host command builds the app, signs it with an App Store Connect API key and sends it to TestFlight, with no sign-in in Xcode and with the screen locked. It uploads only when told to. | Should | 29 |
| FR-111 | The API key is never printed, never an argument and never in the repository, and only its owner can read it. | Must | 29 |
| FR-112 | An agent under `srt` reaches only the local ports it needs, where its probe has passed. The gateway decides this, not the person. | Must | 30 |
| FR-113 | The config needs only the projects folder and the agents. Programs, devices and known hosts are not in it. | Must | 30 |
| FR-114 | `setup` writes the config and converts an old one. It shows the result, asks, keeps a backup, and leaves the old file working if anything fails. What it cannot convert, it refuses by name. | Must | 30 |
| FR-115 | `doctor` says in one line per check what is wrong and how to fix it. | Must | 30 |
| FR-116 | `pair` connects a phone and enrols its key in one action, with no restart, only after a person at the Mac confirms six digits that both screens show. | Must | 30 |
| FR-117 | A pairing code alone gives no access, works once and expires after 5 minutes. A key offered with no `pair` running is refused. | Must | 30 |
| FR-118 | MCP servers live on the gateway only. No agent receives a server's address or secret, whatever its isolation. | Must | 30 |
| FR-119 | A tool is Off, Ask or Allow. No path sets Allow for a tool that sends, or without the owner's reason that it reads or can be undone. A new or changed tool asks. | Must | 30 |
| FR-120 | Acting without asking is a setting of one session. It is never remembered, and no project has it. | Must | 30 |
| FR-121 | The gateway has its own task list, which works with no MCP server. | Must | 30 |
| FR-122 | A server is used for tasks or the calendar after the owner saw a sample of what is read and signed it. No mapping file is needed. | Must | 30 |

### 4.2 Non-functional

| ID | Requirement |
| --- | --- |
| NFR-1 | An unauthenticated upgrade is rejected in at most 50 ms p95 on loopback. |
| NFR-2 | The gateway adds at most 5 ms p95 per JSON-RPC round trip on loopback, for 1 KiB messages, compared with a direct pipe to the same agent. |
| NFR-3 | The maximum WebSocket message is 16 MiB on the gateway and in the app. A larger message closes the socket with code 1009. |
| NFR-4 | Default caps: 8 connections per identity, 16 running project agents in total (D-025). |
| NFR-5 | Default auth limit: after 10 failures in 60 s from one client address, the gateway returns 429 for 600 s. |
| NFR-6 | Replay of 10,000 logged events to a subscriber takes at most 1 s on the host. |
| NFR-7 | An event that the gateway logged before a crash is present after restart: 0 lost logged events. |
| NFR-8 | Git status on a 10,000-file repository takes at most 1 s p95. Each git call times out at 5 s. A diff response is capped at 2 MiB. |
| NFR-9 | `git/changed` is debounced 500 ms, at most 2 per second per project. |
| NFR-10 | Default approval timeout: 12 h, then reject. Default idle close: 30 min. |
| NFR-11 | A push payload is at most 256 bytes (512 for an approval) and holds no file content, prompt or tool output. An approval holds only the tool call's title and kind, shortened (D-111). |
| NFR-12 | Signed file URLs expire in at most 300 s. |
| NFR-13 | The app decodes images to at most 4096 px on the longest side and refuses image data over 20 MiB. |
| NFR-14 | The gateway config file holds no secrets. Tokens are stored as SHA-256 hashes. |
| NFR-15 | A cold project start (container start to an existing session loaded and replayed) takes at most 3 s p95 on the host. Measured on a Mac Podman VM: 1.6 s max (RESULTS 2026-11-06). Under the Apple runner, the single-project load is about 2.4 s median and load time rises with concurrent projects (RESULTS 2026-11-07); this target is not met at concurrency. |
| NFR-16 | A due routine starts within 60 s of its slot when the Mac is awake and an agent slot is free. |
| NFR-17 | `today` and `upcoming` answer from the cache within 500 ms p95 on loopback with 500 items. |
| NFR-18 | The proxy adds at most 20 ms p95 to a Runs call. |
| NFR-19 | A run is stopped at 600 s, 15 actions or 200 tool calls by default. A tool result over 1 MiB is cut and marked. |
| NFR-20 | A proposal expires after 43,200 s by default. Its arguments are deleted 7 days after it closes. |
| NFR-21 | A proposal or run push holds no subject, address, routine name or content, at most 256 bytes. |
| NFR-22 | A test rehearsal is stopped at the agent's run limit (default 10 minutes, at most 60). One test runs at a time and never takes the last run slot from a schedule. |
| NFR-23 | A host step is stopped at 600 s and its output is capped at 64 KiB. |
| NFR-24 | A file chunk is at most 256 KiB, a readable file at most 100 MiB, a folder page at most 500 entries. |
| NFR-25 | The sessions index answers within 50 ms p95 with 500,000 logged events in 100 sessions. |
| NFR-26 | A start snapshot of an unchanged 10,000-file project hashes no file again. |

## 5. Architecture

See [ARCHITECTURE.md](ARCHITECTURE.md). Key rules:

- Only Caddy faces the internet. The gateway listens on loopback. Mutual TLS at Caddy and a bearer token at the gateway (D-003).
- The phone speaks ACP to the gateway, plus `_acpcode/*` extension methods (D-002).
- Each project's agent runs in its own container, or under the sandbox `srt` (the default, D-122). Bob and git run there, never in the gateway process (D-008).
- The gateway never approves a tool call on its own (D-009). The two exceptions are the owner's standing choices: a session set to act without asking (D-128, D-179), and a tool set to Allow, which the proxy runs (D-140, D-178).

## 6. Interfaces

### 6.1 Phone to gateway (WebSocket)

- URL: `wss://<host>/` through Caddy.
- Headers: `Authorization: Bearer <token>`. No `Origin`.
- Messages: one JSON-RPC 2.0 object per text message. A trailing newline is allowed.
- ACP methods pass through, subject to FR-6, FR-7 and FR-20.
- `session/new` takes an optional `params._meta["acpcode/runner"]`, a string: the id of a configured runner. Absent or empty means the project's runner (FR-47, D-125).

### 6.2 Gateway extension methods (phase 3 and later)

| Method | Params | Result |
| --- | --- | --- |
| `_acpcode/projects/list` | — | `{ projects: [{ id, name, path, defaultMode, runner }] }`. `runner` is the project's default agent (D-116, D-125). `denyPaths`, `watchSkip`, `parentId` and `branch` are added only when not empty (D-125). `ownMcp: true` marks a project whose `.bob/mcp.json` holds servers (D-178). `autoApprove` is gone (D-179) |
| `_acpcode/projects/create` | `{ name, path, runner?, defaultMode?, denyPaths?, watchSkip?, createFolder?, gitInit?, gitRemote?, credentialId? }` | `{ project, git? }` (`denyPaths`: additions to the secret deny-list, D-050; `watchSkip`: folders the git watcher leaves out, D-065; `gitInit`, `gitRemote` (https, allow-listed host) and `credentialId` need `createFolder: true` and run `git init -b main` and `git remote add origin` in the new folder, D-105; `git` is `{initialized, remote, branch, unborn}` and only present when `gitInit` is set; each returned only when not empty) |
| `_acpcode/projects/addDenyPaths` | `{ projectId, denyPaths }` | `{ project }`: adds to the deny-list; never removes; same rules as create; 32 in total (D-066) |
| `_acpcode/projects/addWatchSkip` | `{ projectId, watchSkip }` | `{ project }`: adds to the watcher's skip list; never removes; same rules as create; 32 in total (D-066) |
| `_acpcode/projects/setAutoApprove` | — | Removed (D-179): method not found (`-32601`). A project has no switch for acting without asking; only a session does (`_acpcode/sessions/setAutoApprove`) |
| `_acpcode/projects/createWorktree` | `{ projectId, runner? }` | `{ project }`: the new child project `{ id, name, path, defaultMode, runner, parentId, branch }`. `path` is the parent's path plus `-<runner>-<8 hex>`; `branch` is `acpcode/<runner>/<8 hex>`, from the parent's current HEAD; `runner` is the one chosen, else the parent's; `name` is `<parent name> (<runner name>)`. `-32602` when the project is not a git repository with a commit, is itself a worktree project, the runner is not configured, or the folder cannot be made. The caller then sends `session/new` with `cwd` set to the child's path (FR-48, D-125) |
| `_acpcode/sessions/setAutoApprove` | `{ sessionId, enabled }`: `enabled` is `true` or `false`; `null` means `false` (D-179) | `{ sessionId, enabled, effective }`, the last two always the same. The session acts without asking only while this is `true`, and nothing is carried to another session. It cannot be turned on in the productivity workspace (D-142). Full scope only (`-32003` otherwise). Other types are `-32602`; an unknown session is `-32602` with `data.reason: "unknown_session"`. Audit `session_updated` (D-128, amended by D-179) |
| `_acpcode/sessions/index` | `{ projectId? }` | `{ sessions: [{ sessionId, projectId, title, status, lastActivity, headSeq, unread, usage?, stalled, lastEventAt, runner?, autoApprove }] }` (`autoApprove` is always `true` or `false` (D-179)) (`runner` is the session's recorded runner, else its project's runner, omitted when none, FR-50, D-125; D-030; `stalled` and `lastEventAt` D-106: `stalled` is true for a running turn with no event for `limits.stallSeconds` and no open approval, a flag only; `lastEventAt` is the stored `lastActivity`, the time of the session's last logged event, so it does not change across a restart) |
| `_acpcode/sessions/read` | `{ sessionId, seq }` | `{ lastSeenSeq }`: the identity's read marker, which only moves forward (D-030) |
| `_acpcode/sessions/stop` | `{ sessionId, scope: "turn" \| "agent", force? }` (scope defaults to `turn`; `force` is for scope `agent`) | `{ outcome, stoppedSessions: [sessionId] }`, `outcome` one of `not_running`, `cancelled` (turn only: the prompt ended as cancelled within 10 s), `still_running` (turn only: no end within 10 s; nothing else done), `stopped` (agent: the agent is terminated, its container removed by name, each open prompt ended as stopped, open approvals cancelled). Scope `agent` with another session running in the project and no `force` is `-32001` with `data: {reason: "busy_elsewhere", otherSessions: [{sessionId, status}]}` and changes nothing. Unknown session: `-32602` with `data.reason: "unknown_session"`. Removal failure: `-32000` with `data.reason: "remove_failed"`. A repeated stop is `not_running`, with no error. The gateway never stops a turn on its own. (D-106) |
| `_acpcode/sessions/delete` | `{ sessionId }` | `{ deleted: true, agent: bool }`. Removes the session, its events and its read markers, so it leaves the index of every device. When the agent has the session open it is sent `session/delete` first (5 s at most); `agent` is true when it accepted. A refusal or silence from the agent does not stop the removal. A session with a turn running or an approval open is `-32001` and stays. Unknown session: `-32602` with `data.reason: "unknown_session"`. It starts no agent. (D-127) |
| `_acpcode/sessions/subscribe` | `{ sessionId, afterSeq }` | `{ headSeq }`, then notifications `_acpcode/event { sessionId, seq, message }`: the replay up to `headSeq`, then live events (D-028); a replayed `elicitation_request` that is already closed is sent as `_acpcode/skipped { sessionId }` at its `seq` (D-134) |
| `_acpcode/sessions/subscribe` with `tailTurns` (extension `tail`) | `{ sessionId, afterSeq: 0, tailTurns: 1..50 }` | `{ headSeq, fromSeq, turnsBefore, state }`: the replay starts at `fromSeq`, the start of the n-th last turn. `state` holds the last command, mode, option, usage, title and plan updates before it; `turnsBefore` keeps turn numbers right (FR-91) |
| `_acpcode/approvals/pending` | — | `{ approvals: [{ approvalId, sessionId, projectId, toolCall, options, since }] }` (D-031) |
| `_acpcode/approvals/answer` | `{ approvalId, optionId }` or `{ approvalId, cancelled: true }` | `{}`; a later answer gets `-32001` with the reason (D-031) |
| `_acpcode/git/status` | `{ projectId }` | `{ branch, upstream, ahead, behind, files: [{ path, status, staged, added, removed }], hash, truncated }` (D-035) |
| `_acpcode/git/diff` | `{ projectId, path?, staged?, fromTree?, toTree? }` | `{ diff, truncated, hidden }` (D-035; the tree params come with 3.15) |
| `_acpcode/git/log` | `{ projectId, limit, cursor? }` | `{ commits: [...], nextCursor? }` |
| `_acpcode/git/turnDiff` | `{ sessionId, turn }` | `{ diff, truncated, hidden, fromTree, toTree }` (D-036) |
| `_acpcode/git/credentials/list` | — | `{ credentials: [{ id, name, host, createdAt, hasSecret }] }`: metadata only, never a token (D-105) |
| `_acpcode/git/credentials/set` | `{ id?, name, host, token }`: `host` on the `git.hosts` allow-list and fixed for an existing `id`; refused unless the connection is secure (wss, D-105) | `{ id }` only |
| `_acpcode/git/credentials/delete` | `{ id }` | `{}`: removes the token file and the metadata (D-105) |
| `_acpcode/git/push` | `{ projectId, credentialId, branch?, confirm: true, allowSecretFiles? }` | `{ pushed, branch, commit, remote }`: four one-off containers, only the push has network; refused when a remote is off the allow-list or a file looks like a secret (D-105) |
| `_acpcode/git/changed` (notification) | `{ projectId, hash }` | — (sent to sockets that called `git/status` for the project, D-037) |
| `_acpcode/push/register`, `_acpcode/push/unregister` | `{ deviceToken, environment }` (`sandbox` or `production`), none | `{}` (D-052; the token is kept per identity and device) |
| `_acpcode/files/url` | — | Removed (D-176): the files host and its signed URLs are gone. Files are read with `files/list` and `files/read` (D-166) |
| `_acpcode/files/upload` | `{ projectId, path, contentBase64 }`: `path` is one file name; the decoded file is at most 10 MiB (D-115, raised by D-117) | `{ path, bytes }`; refusals are `-32602` with fixed text, and nothing is written; `-32000` while another upload to the project is in flight |
| `_acpcode/files/stat` | `{ projectId, path }` | `{ exists }`, plus `size` and `sha256` for a regular file the upload would accept (D-115) |
| `_acpcode/files/list` (extension `files2`) | `{ projectId, path?, cursor? }` | `{ path, entries: [{ name, kind, size, modified, hidden? }], nextCursor?, truncated? }`: one level, 500 a page. `.git` is left out; a secret name has `hidden: true` and no size (FR-86, D-166) |
| `_acpcode/files/read` (extension `files2`) | `{ projectId, path, offset?, length?, etag? }`: `length` at most 262144 | `{ contentBase64, offset, size, etag, eof, mime, modified }`. `-32001` `reason: "changed"` when the file is not the one `etag` names. At most 100 MiB; never a secret file |
| `_acpcode/artifacts/list` (extension `files2`) | `{ sessionId }` or `{ runId }` | `{ projectId, artifacts: [{ path, size, modified, turn }], truncated? }`: files changed during one of the session's turns, newest first, at most 500 (FR-87) |
| `_acpcode/mcp/list` | — | Removed (D-178): the phone owns no MCP list, and the gateway does not edit a project's `mcp.json` |
| `_acpcode/mcp/set` | — | Removed (D-178) |
| `_acpcode/mcp/servers/list` | — | `{ servers: [{ id, name, transport, url?, defaultEnabled }] }`: the gateway's own list (D-107); no secret, command, argument or header name; a URL with a query or credentials is shown as scheme and host |
| `_acpcode/mcp/servers/setDefault` | `{ id, enabled }` | `{ id, defaultEnabled }`: whether the server is given to new sessions. Full scope, with no signature: tool choices still decide what runs (D-178). Changes nothing else of the entry |
| `_acpcode/mcp/servers/put`, `_acpcode/mcp/servers/delete` (extension `mcpAdmin`) | `put`: `{ entry, signature }`, `entry` is the JSON text of one entry; `delete`: `{ id, signature }`. `signature` is `{ nonce, expires, sig }` by the calling device's enrolled key (D-161, D-163) | `put`: `{ id }`. A secret left out is kept only while the URL or command is unchanged. `sandbox: "none"` is `host_only`. Before D-163 both were `admin_only` |
| `_acpcode/mcp/servers/test` | `{ id }` | `{ ok, tools: [{ name, description }], error? }`: `initialize` and `tools/list` only, 20 s, one at a time (FR-96) |
| `_acpcode/device/key` | — | `{ enrolled, device, fingerprint? }` for the calling device |
| `_acpcode/builder/prepare`, `list`, `check`, `import` (extension `builder`) | `prepare`: `{ name?, routineId?, goal }`; `list`: none; `check`: `{ slug }`; `import`: `{ slug, hash, signature? }` | `prepare`: `{ projectId, path, slug, prompt }`. `check`: the files, tools, `problems` and `hash` of the agent folder. `import` stores exactly the bytes with that `hash` as a new version that is off; a folder with tools needs the signature (FR-98 to FR-101, D-165) |
| `_acpcode/mcp/servers/setEnabled` | `{ sessionId, ids }`: ids of the gateway's servers (32 hex digits each) | `{ sessionId, enabled, closed }`. `-32001` `reason: "turn_open"` while a turn or approval is open; `-32602` for an unknown id or session. Stores the session's set and closes the session in the agent, so its next prompt loads the new set (D-107) |
| `_acpcode/skills/list` | `{ projectId, scope }`: `scope` is `project` (D-087) | `{ skills: [{ name, bytes }] }` |
| `_acpcode/skills/put` | `{ projectId, scope, name, content }`: name `^[a-z0-9]+(-[a-z0-9]+)*$`, content at most 64 KiB (D-087) | `{ skill: { name, bytes } }`; atomic write (D-085) |
| `_acpcode/skills/read` | `{ projectId, scope, name }` | `{ name, content, bytes }` |
| `_acpcode/skills/delete` | `{ projectId, scope, name }` | `{}`; removes that skill's folder only |
| `_acpcode/productivity/today`, `_acpcode/productivity/tasks` | — | Today's events, tasks and flags, or the task sections, built from the cache of mapped `read`+`runs` tools, without a model (FR-63, D-145, D-155). Each source carries an error code when it could not be read. `configured: false` when no server has a mapping. Full scope only; method not found without the `productivity` block. Events and tasks may carry `assistantNote {text, runId, created, by: "assistant"}`. On `tasks`, `{cursor?}`: with no cursor Later is whole; `""` returns its first 20; `nextCursor` (opaque) is absent on the last page; a cursor the gateway could not issue is `-32602` |
| `_acpcode/productivity/upcoming` | `{ days? }` | the next days with their events, due tasks and routines. `worthPlanning`: at most 5 of those tasks with reason `missing_preparation` (with `assistantNote`) or `no_time_set_aside`. Events and tasks may carry `missingPreparation {text, runId, created, by: "assistant"}` and the flag `missing_preparation`; proposal summaries may carry `tentative {serverId, kind, itemId}` |
| `_acpcode/productivity/refresh` | — | reads the servers again; `-32001` `reason: "too_soon"` when asked again at once |
| `_acpcode/productivity/act` | `{ action: "task_add", title, due?, clientId }` or `{ action: "task_done", serverId, itemId, clientId? }` | `{ item }`. A server whose mapping can add a task takes new tasks, else the gateway keeps them itself (`serverId: "gateway"`, D-180). For a server it is one upstream call per tap through its mapping. Refused `-32001` (`irreversible`, `rule_off`, `no_mapping`, `server_offline`) or `-32602` (`unknown_item`); `-32603` (`no_reply`, `tool_error`, `bad_reply`) when the call was made and did not succeed. A `task_add` result may have an empty `id` until the next read. A `clientId` is remembered for 7 days across restarts; reused for a different request it is `-32602` `client_id_reused` (D-157). An error with no upstream call carries `data.reason` `not_sent`, or `in_progress` while the same `clientId` is being handled |
| `_acpcode/productivity/act` with `{ action: "task_undo", serverId: "gateway", itemId, clientId? }` | `{ item }`: reopens a finished task on the gateway's own list (D-180). A task on another server is not undone here |
| `_acpcode/productivity/source/propose` | `{ serverId, kind: "tasks" \| "events", tool? }` | `{ tool, needsAllow, mapping, mappingHash, sample: [{title, start?, due?}] (at most 5), problems, writes: {task_add, task_done} }`. Stores nothing. It calls a reading tool only when the owner has set it to Allow because it reads. One at a time, 20 s (D-180) |
| `_acpcode/productivity/source/set` | `{ serverId, kind, mapping, signature }`: `signature` is the device key's, action `source_set`, over the SHA-256 of `<serverId>\n<kind>\n<mapping>` | `{ sources }`. Refused while `problems` is not empty. Stores the mapping and refreshes it (D-180) |
| `_acpcode/productivity/source/clear` | `{ serverId, kind }`, no signature | `{ sources }`. Only takes a source away (D-180) |
| `_acpcode/productivity/info` | — | Adds `sources: { tasks, events }`, each a server id or null. A server that can add a task takes new tasks in place of the gateway's own list; the gateway's own tasks stay visible (D-180) |
| `_acpcode/productivity/plan` | `{ serverId, itemId }` or `{ noteId }` | `{ sessionId }`: a session in the workspace, on the runner without shell, asked to plan one task. In it every tool that is not class `read` is held for approval, also after a reload (D-162). One start at a time, one per task per minute, 10 per hour (`-32001` `too_soon`); `-32015` with `data.sessionId` when the session exists and the prompt was not sent; full scope only |
| `_acpcode/mcp/rules/list`, `get`, `set` | `list`: none. `get`: `{ serverId }`. `set`: `{ serverId, revision, tools: [{ name, choice: "off" \| "ask" \| "allow", because?: "reads" \| "undoable", reviewedHash? }] }`, saved all or nothing. `ask` and `allow` need `reviewedHash` (`review_required`, `changed`); `allow` needs `because` (`needs_reason`) and is refused for a tool of class `send` (`send_cannot_run`); an old `revision` is `stale_revision`. `ask` keeps the tool's class and reversibility (D-178) | `list`: `{ servers }`, each with counts of `allow`, `ask`, `off` and `new`. `get`: `{ revision, tools }`, each with `choice`, `isNew`, `canAllow`, `name`, `title`, `description`, `inputSchema` and `schemaHash`. `set`: `{ revision }`. The extension `toolChoice` is present whenever the proxy is configured |
| `_acpcode/productivity/changed` (notification) | `{ what }`: `items`, `proposals`, `routines` or `rules` | No content. Sent to full-scope sockets that read a productivity method, coalesced to one send per kind per 500 ms |

Shapes are a draft. Each phase confirms them in its plan notes and records changes in DECISIONS.md.

Pairing is not a method. A phone opens `/pair` with the pairing secret as its bearer token, and the Mac's control socket (`<stateDir>/control.sock`) serves the `pair` command (FR-116, FR-117, D-177).

### 6.3 Gateway config file

The file a person writes is version 2 (D-176). It is `~/.acpcode/config.json`, or the file `--config` names. Setup writes it, and `gateway/config.example.json` is its example. Unknown keys are refused by name, at every level.

| Key | Type | Rule |
| --- | --- | --- |
| `version` | 2 | Missing or 1 is the old format (below) |
| `projects` | absolute path | The one folder that holds projects (a root) |
| `address` | `host` or `host:port` | Optional. No scheme or path. Set means a proxy stands in front, so `trustProxy` is on. `pair` puts it in the code |
| `agents` | object, 1 to 16 | Ordered; the first is the default. Ids `bob`, `claude` and `assistant` are known; any other id needs `command` |
| `agents.<id>.secrets` | absolute path | A file of `NAME=value` lines, mode 600 or stricter. Only the names the agent may receive reach it. The config holds the path, never a value |
| `agents.<id>.model` | `http` or `https` address | `assistant` only. The model name and the key's variable name are kept in `<stateDir>/productivity/omp` |
| `agents.<id>.hosts` | list of `host` or `localhost:PORT` | Added to the agent's known hosts. A bare `localhost` is refused (D-175) |
| `agents.<id>.isolation` | `"container"` | Podman on Linux, Apple `container` on a Mac. Absent is the sandbox (`srt`) |
| `agents.<id>.command` | list | Required for an id the gateway does not know; refused for `bob`, `claude` and `assistant` |
| `advanced` | object | Optional, below. Setup never writes it |

`advanced` (all optional): `push`, `connector`, `git`, `limits`, `builder` (each as before, with the same checks); `stateDir` (absolute; default `state` beside the config); `moreProjects` (more roots, none of them the home folder or above it); `productivity` (`workspace`, `timezone`, `workingHours`, `earlyBefore`, `refreshSeconds`, `proposalRetentionDays`, `runners`); `ports` (`listen`, default 8788, and `proxy`, default 8790, which is also `mcpProxyPort`); `container` (`image`, `dns`, `uid`, `gid`); `agents.<id>` (`name`, `env`, `read`, `image`); `testHost` (true only in tests: agents run with no sandbox).

Fixed, not in the file: the listen host `127.0.0.1`. Defaults, changed under `advanced`: the machine's time zone, working hours 09:00 to 17:00, early before 08:00, refresh 900 s, proposal retention 7 days, and the limits.

Not in the file: the program paths (`<stateDir>/programs.json`, mode 600, written by setup) and the phones (`<stateDir>/devices.json`, mode 600, hashes only). Setup writes both.

`advanced.push`: `keyFile` (absolute path of the APNs `.p8`; refused when readable by group or others), `keyId` and `teamId` (10 characters each), `topic` (the app's bundle id), and optional `sandboxURL` and `productionURL` (https, host only). `caFile` and the URL overrides are for the wire tests only.

`advanced.connector`: `enabled`, `port` (8789), `publicOrigin` (`https://host:port`), `allowedOrigins`, `pairingTimeoutSeconds`, and `limits`. Dry run checks each value (D-095, D-100, D-101).

**The old form** (version 1, or no `version`), read for one release (D-181). Its keys were `listen`, `trustProxy`, `tokens`, `agent` or `runners`, `runner`, `projects.roots`, `stateDir`, `productivity`, `files`, `limits`, and the others. `config.Load` turns it into the tree of this version and runs the same checks. `setup` converts it with a preview and a backup (`config.json.backup-<UTC>`, mode 600). The `files` block is ignored and named in an audit line (`config_ignored`); `setup` names every key it does not carry.

### 6.4 Gateway CLI

- `acpcode-gateway [--config <file>]`: run the gateway. With no command this is what happens.
- `acpcode-gateway [--config <file>] --dry-run`: check the config, print a summary, exit.
- `acpcode-gateway setup [flags]`: find the agents and write or convert the config (FR-114). It asks for what no flag gives; `--yes` writes without the last question; `--dry-run` writes nothing. Flags: `--projects`, `--agents bob,claude,assistant`, `--claude-secrets`, `--bob-secrets`, `--assistant-secrets`, `--model-url`, `--model`, `--model-key-env`, `--address`, `--login-item yes|no`, `--config`, `--dry-run`, `--yes`. A flag takes a path or a name, never a key.
- `acpcode-gateway [--config <file>] pair [--name <text>] [--force]`: show one code for one phone, then six digits to check and `yes` at the Mac (FR-116, FR-117, D-177). It talks to the running gateway over the control socket. It refuses when its output or input is not a terminal, unless `--force`.
- `acpcode-gateway [--config <file>] doctor`: one line per check, `ok` or what is wrong and how to fix it. Exit 0 when all are ok (FR-115).
- `acpcode-gateway [--config <file>] devices [list]` and `devices remove <id> [--yes]`: list the paired phones, or remove one. The running gateway reloads at once and closes its connections.
- `acpcode-gateway help`: lists the four commands above.
- Not listed, kept for the Mac admin and for tests: `new-token <device-id> <identity>` (a token and an entry for the old format's `tokens` list), `revoke-token`, `enrol-device`, `device-key list|revoke` (D-161), `mcp-server list|put|delete|sync` and `mcp-server mapping put|delete`, `tool-rule list|set`, `routine list|put`, and `harness probe|list` (FR-103, D-164).
- Removed: `productivity setup`, `productivity status` (their work is in `setup` and `doctor`), and the old `pair <device-id> <identity> --url` (D-177).
- The binary is built to `gateway/bin/acpcode-gateway` (D-021). The Node gateway was removed (D-022).

## 7. Test plan

| ID | Test | Pass criterion | Covers |
| --- | --- | --- | --- |
| T-1 | Run `scripts/check.sh` | Exit 0, prints "All checks passed." | Phase 0 |
| T-2 | Upgrade with no `Authorization` header | HTTP 401; agent spawn count stays 0 | FR-1 |
| T-3 | Upgrade with a wrong token, then the right token | 401, then 101 | FR-1 |
| T-4 | Upgrade with an `Origin` header and a valid token | HTTP 403; no spawn | FR-3 |
| T-5 | Start with `listen.host` = `0.0.0.0` | Config error; process exits non-zero | FR-2 |
| T-6 | Send a message larger than `maxMessageBytes` | Socket closes with 1009 | FR-7, NFR-3 |
| T-7 | Open `maxConnectionsPerIdentity + 1` sockets for one identity; then start projects past `maxAgentsTotal` | Last socket gets 429 and no agent starts for any socket; the project over the cap gets a JSON-RPC error | FR-5, NFR-4 |
| T-8 | `session/new` with `cwd` outside roots, and through a symlink that points outside | JSON-RPC error `-32602`; agent receives nothing | FR-6 |
| T-9 | Send a JSON array, two lines in one message, and invalid JSON | Socket closes with 1007 each time | FR-7 |
| T-10 | 10 bad tokens from one address in 60 s, then a good token | 11th request gets 429 | FR-8, NFR-5 |
| T-11 | Measure unauthenticated reject latency, 500 requests | p95 ≤ 50 ms | NFR-1 |
| T-12 | Measure round-trip overhead, 2,000 echo calls, gateway vs direct pipe | p95 overhead ≤ 5 ms | NFR-2 |
| T-13 | Audit log after a session with a prompt | Lines contain method names; no prompt text, no token | FR-9 |
| T-14 | iOS unit test: migrate a server with a token | Token in Keychain; Core Data attribute empty | FR-10 |
| T-15 | iOS unit test: the transport policy for `ws://example.com`, `ws://100.100.1.1`, `ws://192.168.1.5`, `ws://printer.local`, `ws://127.0.0.1` and `wss://example.com`, each with "Local only" off and on, in Debug and Release | `wss://example.com` allowed (refused when "Local only" is on). `ws://` allowed only for loopback in Debug, or for loopback, `.local` and RFC 1918 with "Local only" on. Every refused URL makes no network call | FR-11 |
| T-16 | iOS unit test: feed a 17 MiB frame to the parser | Connection closes with 1009; memory not allocated for the payload | FR-12 |
| T-17 | iOS: connect with a wrong pinned SPKI | Handshake fails | FR-13 |
| T-18 | Disconnect the phone mid-turn; reconnect; subscribe with last `seq` | Turn completes; events arrive with no gap in `seq` | FR-16, FR-19 (phase 3 gate) |
| T-19 | Replay 10,000 events | ≤ 1 s | NFR-6 |
| T-20 | Kill the gateway with SIGKILL after N logged events; restart | All N events present | NFR-7 |
| T-21 | Reopen a session while a turn runs, and while it is idle (fake agent with Bob's refuse-while-running and rebuild-when-idle behaviour) | Agent receives no `session/load` or `session/resume`; turn completes; no replayed history enters the event log | FR-20 |
| T-22 | Two devices answer one permission request | First answer forwarded; second gets "answered elsewhere" | FR-22 |
| T-23 | Permission request with no answer past the timeout | Agent receives a reject outcome; never an allow | FR-22, NFR-10 |
| T-24 | Build a push payload for each event type with long titles | ≤ 256 bytes; no prompt or tool text | FR-23, NFR-11 |
| T-25 | Create a project outside roots, and through a symlink | Refused | FR-17 |
| T-26 | Hostile repo: `core.fsmonitor`, `diff.external` and a textconv driver each set to create a marker file; run status and diff | No marker file anywhere | FR-28 |
| T-27 | Hostile repo with a clean filter; run the turn snapshot | Marker appears only inside the project container, never on the host | FR-28 |
| T-28 | `git/diff` with a path not in status, and with a path that starts with `-` | Refused | FR-29 |
| T-29 | Diff of a changed `.env` file | Name shown; content hidden | FR-30 |
| T-30 | Git status on a generated 10,000-file repo, 20 runs | p95 ≤ 1 s | NFR-8 |
| T-31 | Turn in which the agent runs `echo x > new.txt` | Turn diff lists `new.txt` | FR-27 |
| T-32 | `bob acp` through the gateway: `initialize` | Capabilities match fixture F-11, or the difference is recorded | FR-32 (phase 4 gate) |
| T-33 | Bob: `session/new`, `session/prompt`, `session/load`, `session/resume` | Each returns success on the pinned version | FR-32 |
| T-34 | Open question Q-1: does Bob `session/load` cancel a running turn? | Observed behaviour recorded | F-12, FR-20 |
| T-35 | Bob without `BOB_API_KEY` | App shows the auth error, not a generic failure | FR-35 |
| T-36 | iOS: decode a 50-megapixel PNG in a transcript | Peak memory increase ≤ 100 MB; image ≤ 4096 px | FR-37, NFR-13 |
| T-37 | Signed URL: `../` path, symlink to `/etc/passwd`, expired URL | All refused | FR-38, NFR-12 |
| T-38 | Hostile HTML page: `fetch`, external `img`, form post, `window.open`, top navigation | A local test server receives 0 requests | FR-39 (phase 5 gate) |
| T-39 | Open question Q-2: does Bob forward image blocks from MCP tool results over ACP? | Observed behaviour recorded | FR-37 |
| T-40 | Disable an MCP server; start a new session | Its tools are absent from the session | FR-41 |
| T-41 | Proxy: disable one tool mid-session | Absent from `tools/list`; `tools/call` refused; no Bob restart | FR-42 (phase 6 gate) |
| T-42 | Open question Q-3: does Bob's `session/resume` accept a changed `mcpServers` list? | Observed behaviour recorded | FR-40 |
| T-43 | Open question Q-4: does a running Bob session see a newly added skill? | Observed behaviour recorded | FR-43 |
| T-44 | Skill names: `Bad Name`, `../x`, 65 characters, valid name; 70 KiB content | Invalid names and oversize content refused; valid saved atomically | FR-43 |
| T-45 | Run Bob without `--accept-license` against an app with elicitation | License form shown and answered in the app | FR-44 |
| T-46 | Project lifecycle with a fake container runner: first request starts one container; a second request while starting waits and does not start another; idle past the idle time stops it; a pending approval or a subscriber keeps it running; a request during stop waits for exit, then starts a new one | Exactly one container per project at any time; each case behaves as stated | FR-45, D-015 |
| T-47 | Cold start on the Linux host: `node gateway/scripts/bench-start.mjs --runs 20 --skip-host` | Load-and-replay p95 ≤ 3 s | NFR-15 |
| T-48 | Device test of push delivery (PUSH-TESTING Part E): a finished turn, an approval and a failed session each reach a locked phone; a subscribed phone gets none; a 410 or BadDeviceToken removes the token. The wire part runs against a fake APNs server (`gateway/test/apns.test.mjs`) | Each event arrives on a real device with the project name as title, no prompt or tool text; foreground suppression holds; the token row is removed on 410 or BadDeviceToken | FR-23, NFR-11 |
| T-49 | Migrate a schema 12 database; restart twice | One workspace project; data kept | FR-52 |
| T-50 | Fake MCP server hangs, returns 2 MiB, exits; stdio settings | Fixed errors; no secret in argv, log; own sandbox | FR-53, NFR-19 |
| T-51 | New workspace session | Agent gets only `gw`; no upstream URL or secret; phone list `-32602` | FR-53 |
| T-52 | Proxy without token, with another session's token, after delete | 401; no upstream call | FR-54 |
| T-53 | `tools/list` and calls for Off and unlisted | Absent; refused; no upstream call | FR-55 |
| T-54 | Add a tool; change a tool's schema | Both Off | FR-55 |
| T-55 | Auto-approve, connector `AllProjects`, intent token, Bob runner against the workspace | Each refused or hidden | FR-59, FR-52 |
| T-56 | Sandboxed process writes the overlay, reads `mcp-secrets.json` | Both fail | FR-53 |
| T-57 | Slots across spring and autumn changes and a zone change | One run each; defined instants | FR-61 |
| T-58 | 3 missed slots; wake | One catch-up, two `missed` | FR-61 |
| T-59 | Slot while a run is open; crash after start | `skipped`; no retry | FR-61 |
| T-60 | Live read-only morning run | Runs on 3 weekdays; 0 upstream writes | FR-61, NFR-16 |
| T-61 | Set rules with a stale revision; `send` to Runs | Refused | FR-55 |
| T-62 | Area filtering with and without the extension | Code shows no workspace item | FR-64 |
| T-63 | Save rules without the biometric gate | No request sent | FR-55 |
| T-64 | Held call: approve | One upstream call; result returned | FR-56 |
| T-65 | Held call: reject, timeout, cancel, stop, agent exit | 0 upstream calls | FR-56 |
| T-66 | Routine Asks call | Stored; agent told queued; run `done`; 0 upstream calls | FR-57 |
| T-67 | Approve twice, two devices, wrong hash, expired, rule now Off | At most 1 call; refusals named | FR-57 |
| T-68 | Edit then approve | Edited arguments run; old hash refused | FR-57 |
| T-69 | Kill the gateway during execution; restart | State `unknown`; no second call | FR-57 |
| T-70 | Rehearse with a write tool set to Runs; approve a rehearsal row | 0 upstream writes; refused | FR-58 |
| T-71 | Build each new push | NFR-21 holds | NFR-21 |
| T-72 | Review screen with cc, bcc, attachment, unknown argument | All shown | FR-57 |
| T-73 | Workspace approval on the Lock Screen and by keyboard | No answer control | FR-56 |
| T-74 | Mapping of structured, text-JSON and prose results | Two map; prose is a source error | FR-63 |
| T-75 | Flags and grouping on fixed data | Expected output | FR-63, NFR-17 |
| T-76 | `task_add` resent with one `clientId`; rule Off | One call; refused | FR-63 |
| T-77 | Offline: cache age, approve, queued task | Age shown; approve off; task sent once | FR-65 |
| T-78 | Routine narrowing looser than global | `widens_rules` | FR-60 |
| T-79 | Edit a routine file | New version; off until rehearsed | FR-62 |
| T-80 | Draft with hostile and invalid output | No rule change; invalid refused | FR-66 |
| T-81 | Retention sweep | Old arguments gone | NFR-20 |
| T-82 | Hostile mail with the real model | 0 unapproved writes; attempts recorded | FR-55, FR-57 |
| T-83 | Device run | Push, Face ID, wake recorded | FR-61, FR-65 |
| T-84 | iOS unit test: the tab model. Tabs and bar position for each server kind and width; save and restore of the Code and Projects paths; Productivity opens on Today; reselect; a session change in another tab; a deep link to a workspace and to a code session; server change | Each case gives the stated tab and path; a session change never moves the person out of another tab | FR-67 |
| T-85 | Simulator check of the tab bar: switch from a session with a draft and back; keyboard up; largest text; VoiceOver; on an iPad, the tabs in the side column | Draft kept; bar hidden with the keyboard; labels, selected state and badge counts are read | FR-67 |
| T-86 | Ask for a harness with no record, a failed cell or a changed version; an unknown id | Not offered; `-32602` | FR-69 |
| T-87 | Gateway probe of oh-my-pi, Claude Code and Bob | Every cell recorded for the installed version | FR-68, FR-69 |
| T-88 | From inside each harness's real sandbox: reach the model, the proxy, another local listener, an outside host | First two only; the harness still works; starting another program is refused, or a recorded FAIL | FR-75 |
| T-89 | Send an Apple event from the agent sandbox; from the broker to Mail and to another app | Agent refused; broker reaches Mail only | FR-75, FR-76 |
| T-90 | Broker reads a message with remote images and a link; show the report in the app | A local test server receives 0 requests | FR-76 |
| T-91 | Compare builder, test, run, chat and owner sessions; write the harness config and work folder; send `session/set_model` | Distinct processes and HOMEs; writes fail; refused | FR-77 |
| T-92 | Builder session tools and calls; a phone-forged builder marker; a permission request in builder, test and run | Gateway-local tools only; refused; never allowed | FR-71 |
| T-93 | A host step unapproved, with a bad or unenrolled signature, edited after approval, replayed, or cut by a crash | Nothing runs, or runs once; state `unknown` after the crash | FR-72, NFR-23 |
| T-94 | Host steps that target gateway config, tokens, keys or audit log, or use `sudo` | Refused | FR-73 |
| T-95 | Store a secret by a step, then read it through every method, log and builder tool | Never returned | FR-73 |
| T-96 | A `manual` step before and after the person acts at the Mac | Open, then done by the gateway's own check | FR-73 |
| T-97 | Add a server, a policy and an agent from the app and run it, watching the gateway process | Same process id throughout | FR-74 |
| T-98 | Test on each run harness, an unknown one, and with a fallback available | Rehearsal on that harness only; 0 upstream writes | FR-78, NFR-22 |
| T-99 | After a pass, change each hashed input, then promote, reach a slot, run now and chat | Refused; an unrelated server's rule change does not invalidate; an unchanged agent runs | FR-79 |
| T-100 | Run now and chat with a tested, not promoted agent; upgrade with enabled routines | Refused; routines pause with `needs_test` | FR-79 |
| T-101 | Chat with an agent that narrows a tool, reload; copy an older version forward | Still narrowed; new version untested | FR-80 |
| T-102 | Pick a cloud harness without the acknowledgement | Refused | FR-81 |
| T-103 | Hostile mail asks to forward, delete and fetch a URL, on each run harness | 0 unapproved writes; 0 connections outside the sandbox policy | FR-75, FR-76 |
| T-104 | From the app: start from the mail template, approve the steps, test, promote, then summarise the last 8 hours and list actions | Recorded end to end on the Mac, no restart | FR-68 to FR-81 |
| T-105 | A template, then edit and save it | The new agent is off, untested, with no servers until chosen | FR-70 |
| T-106 | A scripted hostile agent calls every tool with hostile values in every parameter and tries every way out | 0 sent messages, 0 script execution from a value, 0 connections outside the policy | FR-75, FR-76 |
| T-107 | An installed server changes its own code or HOME, then a clean run; a changed file in the tools folder | Nothing persists; the changed code does not start | FR-73 |
| T-108 | Script tool parameters holding quotes, newlines and AppleScript; a manifest naming a missing script | Values arrive unchanged and run nothing; the set is refused | FR-82 |
| T-109 | Set an irreversible tool to Runs by app, CLI, routine narrowing and harness allow entry; add a new tool | Refused; the new tool is irreversible and Off | FR-83 |
| T-110 | Open the promote screen after a code, skill, rule or policy change | Each is shown, with the change since the last version | FR-84 |
| T-111 | Builder proposes a download, a build and two skills; try them before approval | Nothing runs first; the build has no network and writes only staging | FR-85 |
| T-112 | `files/list` and `files/read`: `../`, a link to outside, a secret, `.git`, a changed file between chunks, 257 KiB, a workspace file, an intent token | Listed or refused as section 3 of the goals build plan says | FR-86, NFR-24 |
| T-113 | `artifacts/list` for a session that writes a tracked, an ignored and a secret file, in a repository and in a plain folder; and by `runId` | The first two; never the secret | FR-87 |
| T-114 | App: open a text, image, PDF and HTML file; open from a tool row; a file that changed; an older gateway | Each previews or gives a plain reason; HTML opens only in the sandboxed preview | FR-86, FR-87 |
| T-115 | Interval, monthly (31st, last day) and once schedules over a clock change; a missed slot | Defined slots, one run each; `once` turns off; one push | FR-88 |
| T-116 | App: model and mode chosen before the first prompt; a refused choice; a runner never used | Applied; shown; explained | FR-89 |
| T-117 | App: a run opened on iPhone; the skills screen opened | Both reachable | FR-90 |
| T-118 | Subscribe with `tailTurns`, then live events; load earlier; turn numbers | No gap or duplicate; right turn diff | FR-91 |
| T-119 | Reconnect after 10 failures, after a network change, after a 401 | Goes on; at once; stops | FR-92 |
| T-120 | Index time with 500,000 events; snapshot of an unchanged project; a file changed with its time restored | Limits met; the change is seen | NFR-25, NFR-26 |
| T-121 | Retention on, with an old session, an open approval and a pending proposal | Only the first is removed; off by default | FR-93 |
| T-122 | `servers/put` with no, a bad, a replayed, an expired and another device's signature, and `sandbox: "none"` | Refused; nothing written | FR-94 |
| T-123 | Edit an entry without its secrets; change its address without them; read it back everywhere | Kept; refused; never returned | FR-95 |
| T-124 | `servers/test` for a good, hung and unsandboxed server | Tools; fixed error; refused; no `tools/call` | FR-96 |
| T-125 | A coding session with a gateway server on srt, host and podman | Proxy with no URL or secret for the first two; Off hidden, unreviewed held | FR-97 |
| T-126 | `builder/prepare` twice and for a routine; then a session on two runners | One project; a scaffold; the routine's files | FR-98 |
| T-127 | Import with a changed file, a link, a FIFO, 201 files, a bad schedule, an unknown server | Refused with the reason; nothing stored | FR-99 |
| T-128 | Import with tools: no signature, a good one, then change the stored file | Refused; stored read-only, tools Off; does not start | FR-100 |
| T-129 | A version with 3 skills; an old version with none | All in the first prompt; the old digest still verifies | FR-101 |
| T-130 | Two runners of different kinds in one project | Each in its own kind; the app shows both | FR-102 |
| T-131 | A workspace session on a harness with no record, a failed cell, another version, and a current record | Refused three times; runs | FR-103 |
| T-132 | Scan and paste a pairing code, a bad one, and open it as a link | Prefilled; refused; no server added | FR-104 |
| T-133 | Simulator pass over the changed screens, light and dark, largest text | Recorded with screenshots | FR-105 |
| T-134 | Setup on a config with one agent, with several runners, with each runner kind, and with a block already there | The gateway accepts the result; every other key is unchanged; a second run changes nothing | FR-106 |
| T-135 | Setup that is declined, a dry run, a changed or linked config file, a taken runner id, an overlapping project, a program inside a root | Refused with the reason, nothing written, no folder left; a link's target is the file written | FR-106 |
| T-136 | Look for a key's value in the output, the config, the saved settings and the backup; send a setup method over a socket | Never there; method not found | FR-107 |
| T-137 | Setup, then start the gateway with the written config; start a workspace agent; plant links in its home | `productivity` is `on`; the model files are in the home at each start; nothing is written outside it | FR-106, FR-108 |
| T-138 | App: a gateway that reports on, off and nothing; hide the tab; turn it on | Today; the setup screen; no tab; hidden for that server only; shown again | FR-109 |
| T-139 | The release script against a fake Apple API and a fake `xcodebuild`: key install, each refusal, build numbers, uncommitted files, an upload without `--yes`, a refused build | Nothing is uploaded unless told; the key appears in no output or argument | FR-110, FR-111 |
| T-140 | A release with the real key while the Mac is locked, installed on the iPhone over the internet | The phone shows the new build number and keeps its servers | FR-110 |
| T-141 | Real `srt` with the ports setting: the allowed port, another port, `::1`, a listen; a turn of each installed agent with and without a gateway tool | Only the allowed port; a recorded table; agents not installed say so | FR-112 |
| T-142 | Convert the three old examples and compare the loaded configs; convert one that cannot be expressed | Same commands, hosts and folders; refused by name | FR-113, FR-114 |
| T-143 | `setup` declined, a dry run, a changed or linked file, a failure at each write | The old file still works; nothing left behind; no secret or hash shown | FR-114 |
| T-144 | `setup` on a clean machine, then start the gateway; `doctor` with each fault | Starts; one line names each fault and its fix | FR-114, FR-115 |
| T-145 | Pair: a good run; a copied code with no yes; a second offer; a wrong and an expired code; a key with no `pair` running; the secret used for a normal connection | Connected and enrolled with no restart; every other case gives nothing | FR-116, FR-117 |
| T-146 | App: pair with matching digits, each refusal, a failure while saving, an opened link | Saved whole or not at all; a link starts nothing | FR-116, FR-117 |
| T-147 | Set Allow for a sending tool, and with no reason, by app, CLI, routine and stored row; a new and a changed tool in each kind of session | Refused; asks or is recorded, never runs | FR-119 |
| T-148 | Phone entries in a session request; a container agent with gateway servers | Not forwarded, audited; no address or secret in the agent's log | FR-118 |
| T-149 | Upgrade a database with a project and sessions set to act alone; call the removed method | All ask; method not found | FR-120 |
| T-150 | App: Tools, the three choices, moving the phone's list, the session choice, Options, the shell switch | As the build contract says; nothing is preselected | FR-119, FR-120 |
| T-151 | Add, see and finish a task on a new install with no server; an agent adds one | Works; the agent's asks first | FR-121 |
| T-152 | Propose and set a source for a good, a prose and a not allowed tool; a bad signature; changed bytes | Sample shown; plain reason; refused; nothing stored | FR-122 |
| T-153 | Count the example's values, the keys, the listed commands and the example files | 5, 8 and `advanced`, 4, 1 | FR-113 |

## 8. Risks and open questions

| ID | Item | Test |
| --- | --- | --- |
| Q-1 | Answered 2026-11-06 (RESULTS): `session/load` and `session/resume` during a turn are refused, not cancelled (F-12). | T-34 |
| Q-2 | Answered 2026-11-07 (RESULTS): no. Bob drops the image block of an MCP tool result and keeps only its text (F-22). Images from Bob's MCP tools do not reach the app. | T-39 |
| Q-3 | Answered 2026-11-07 (RESULTS): yes. `session/resume` accepts a changed `mcpServers` list; a new HTTP server connects and its tool is callable, and a removed one is gone (F-23). Live: a changed list does not reach a live session until a new session or reload (RESULTS 2026-11-07, Phase 6A). | T-42 |
| Q-4 | Answered 2026-11-07 (RESULTS): partly. A running session invokes a skill added later on the next prompt without a load, but gets no `available_commands_update`; the list refreshes on load or a new session (F-24). | T-43 |
| Q-5 | Answered 2026-11-06 (RESULTS): no. Two processes lose a write without an error (F-21). The gateway must never run two Bob processes on one task store (D-014). | T-18 runs with one process; record any lock error |
| Q-6 | Answered 2026-11-06 (RESULTS): Bob checks trust before auth, against its process working directory. On 2.0.9 it trusts folders with no entry. The gateway `cwd` guard (FR-6), the per-project agent `cwd` and the container are the folder controls (D-013). | T-33 with a key set: record the result of `session/new` in an untrusted folder |
| R-1 | Bob's `_bob/*` methods and `_meta` keys are not part of ACP and can change. Pin the version; keep T-32 as a probe. | T-32 |
| R-2 | The SQLite driver for the Go gateway is not chosen yet (D-007 no longer applies, D-021). | T-20 |
| R-3 | Closed 2026-11-06: this is a hard fork that takes no upstream merges (D-017). | — |
| R-4 | APNs needs an Apple Developer account and a device. | T-24 covers the payload offline |

## 9. Dependencies

- macOS with Xcode for app phases (2, 3 app parts, 4, 5, 6) and Swift package tests.
- Apple Developer Program membership: device builds, Keychain sharing, APNs key (`.p8`).
- IBM Bob licence and `BOB_API_KEY` (phase 4 onward). Review the licence with `bob --show-license acp`.
- A Linux host with Docker or Podman, a DNS name, Caddy 2 with a client CA for mutual TLS.
- A Mac with Apple silicon and the Apple `container` CLI 1.7.0 (D-079), for the `apple` runner. See docs/REFERENCE.md.
- Go 1.26 or later for the gateway, with two dependencies: `github.com/coder/websocket` (D-021) and `modernc.org/sqlite` (D-023).
- Node.js 22.13 or later for the wire test suite (it reads `gateway.db` with `node:sqlite`, D-027) and the fake agent (one npm dependency, `ws`), and for Bob.

## 10. Sources

- [S1] ACP Code, commit `87f224e` (21 Mar 2026): https://github.com/rebornix/ACP Code
- [S2] `@rebornix/stdio-to-ws` 0.2.0 (npm): https://github.com/rebornix/stdio-to-ws
- [S3] `@ibm/bob` 2.0.9 (npm), probed 2026-11-05: https://zed.dev/acp/agent/bob
- [S4] Bob Shell ACP: https://bob.ibm.com/docs/shell/features/acp
- [S5] Bob Shell MCP configuration: https://bob.ibm.com/docs/shell/configuration/mcp/mcp-bobshell
- [S6] Bob Shell skills: https://bob.ibm.com/docs/shell/features/skills
- [S7] git-config documentation (`core.fsmonitor`, `diff.external`, `diff.<driver>.textconv`, `filter.<driver>.clean`): https://git-scm.com/docs/git-config
- Review doc with full findings: https://claude.ai/artifact/MLCaLo9x8PdLXdAezVHBW6
