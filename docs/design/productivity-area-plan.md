# Productivity area: implementation plan

**Status:** draft, not approved. **Date:** 2026-12-23. **Owner:** Adam Makarucha.
**Readers:** the owner (sections 1, 2, 9, 11, 12) and the engineer who builds it (all sections).
**Direction:** the 18 wireframes in [productivity-wireframes/](productivity-wireframes/). Option 1 "Today" view, with "Upcoming" added.

Words used here:

- **Proxy**: a new MCP server inside the gateway. It sits between the agent and the real MCP servers.
- **Rule**: Runs, Asks or Off, per tool.
- **Held call**: an Asks call in a live session. The agent waits.
- **Proposal**: an Asks call in a routine run. It is stored. The agent does not wait.
- **Workspace**: the one gateway project that holds productivity sessions.

## 1. Summary, purpose and scope

### 1.1 Summary for the owner

We add a Productivity area beside Code. The gateway holds your mail, calendar and task MCP servers and their sign-ins. The agent (oh-my-pi) never sees them: it talks to a proxy in the gateway that enforces your Runs, Asks and Off rules. Scheduled routines read on their own and queue changes. Nothing that asks is done until you approve the exact arguments on the phone. The first slice is one read-only scheduled morning run.

Before you approve, read these seven points. Each is a case where the code or the evidence limits the design.

| # | Finding | Effect |
| --- | --- | --- |
| C-1 | The live `omp` runner may run tools with no prompt today. omp's `tools.approvalMode` defaults to `yolo` (confirmed in source at v18.2.3), `deploy/omp-config/config.yml` sets none, and `omp` is enabled on the live gateway (RESULTS 2026-11-27). D-108 says phone MCP servers are refused for `omp` and repo config is disabled for it; no gateway code or deploy file does either (searched `gateway/` and `deploy/`). D-108 item 5 (approval probe) has no recorded result. Not checked on the live install: its folder (`~/acpcode`) was not on the machine used on 2026-12-23. | Task 10.2 probes this first. Until then, treat `omp` as unguarded. |
| C-2 | The sandbox network is not "the model and your tools only". The live srt config has `allowLocalBinding: true`, which the local model needs (RESULTS 2026-11-27). D-122: this opens every loopback service on the Mac. The setting is one value for all runners (`config.Runner.AllowLocalBinding`). A Unix-socket shim for the proxy would not remove it, because the model is also on loopback. | The wireframe text changes (section 12). Residual risk in section 10. |
| C-3 | The proxy works only with `runner.kind: "srt"`. The gateway listens on loopback only (FR-2), and an Apple container cannot reach the Mac's loopback (RESULTS, MCP on the Apple runner). | Productivity needs `srt`. Container runners are out of scope. |
| C-4 | A sandbox and an omp config belong to a process, not to a session. An agent process is keyed by (project, runner) (D-125). | The "Shell commands" switch selects one of two configured runners. It is not a per-session setting inside one process. |
| C-5 | "Works for any runner" holds for enforcement only. Bob and Claude Code ask for their own permission on an MCP call, so a proxy call would ask twice. | Version 1 supports `omp` only. |
| C-6 | A rehearsal that records only Asks calls can still change data, if a write tool is set to Runs. | Rehearsal records every call to a tool not classed `read` (amends design position 5). |
| C-7 | "Executes once" cannot be guaranteed. A crash between the call and its record leaves the outcome unknown. | Execution is at most once. A crashed execution shows "Unknown: check the service" and is never retried. |

### 1.2 Purpose

Let one owner review mail, calendar and tasks from the phone, have the assistant prepare changes, and approve each change.

### 1.3 In scope

- A Productivity area, separate from Code, selectable in the drawer and the iPad sidebar.
- MCP servers registered on the gateway (D-107) and attached from the app.
- A gateway MCP proxy with per-tool rules.
- Sandboxed productivity sessions with held calls.
- Routines: schedule, run, rehearsal, proposals, versioned agent and skill files.
- Today, Upcoming, Tasks, Routines, Tools and Builder screens on iPhone and iPad.

### 1.4 Out of scope

- Runners other than `omp` under `srt`.
- Adding servers or signing in from the phone. That stays on the Mac.
- Waking a sleeping Mac.
- Running a routine on the phone.
- A second user. One owner (SPEC 2).
- A web search or browser tool.
- A mail client: no inbox list, no free compose.
- Dynamic Island or widget changes for productivity.

### 1.5 CLAUDE.md rules this work touches

| Rule | How | Where recorded |
| --- | --- | --- |
| "The gateway must never approve a tool call" | A Runs rule makes the proxy forward a call with no prompt. A phone approval makes the gateway execute a stored call later. | D-140, D-141 |
| "Never add a code path that lets an unauthenticated request spawn a process" | The scheduler starts agents with no request. The proxy can start stdio MCP servers. Both start only from owner configuration, and the proxy needs a session token. | D-143, D-147, T-52, T-78 |
| "Run git and Bob in the project container, never in the gateway process" | Stdio MCP servers become child processes of the gateway, each under its own `srt` sandbox unless the owner marks one `sandbox: "none"` (AppleScript servers). | D-147 |
| "Standard library first" | MCP client, proxy and scheduler use the Go standard library. No new dependency. | D-139 |
| "Put new app code in new files under `ACPCode/Fork/`" | New folder `ACPCode/Fork/Productivity/`. | section 6 |
| "Gateway wire tests are wire-level"; D-133 invariant list | New simulation invariants need a decision. | D-141 |
| "Cite the doc page or version for every claim about external behaviour" | omp claims in section 3. MCP claims cite protocol revision 2025-11-25 (the one the connector uses, D-095). | |

## 2. How it fits together

```mermaid
flowchart LR
  P[Phone or iPad] -->|"wss, _acpcode/*"| G[Gateway]
  P -.->|APNs| P
  subgraph Mac
    G -->|ACP over stdio| A["omp under srt (workspace project)"]
    A -->|"MCP over http://localhost, session token"| X[Proxy in gateway]
    A -->|loopback| M[Local model server]
    X --> R{Rule}
    R -->|Off| H[not listed, refused]
    R -->|Runs| S[MCP servers: http, or stdio under srt or unsandboxed]
    R -->|Asks, live| Q[Approvals queue]
    R -->|Asks, routine| PR[(Proposals)]
    PR -->|approved by phone| S
    T[Scheduler] --> A
    G -->|direct mapped reads| S
    G --> DB[(gateway.db and state folder)]
  end
  X --- K[("mcp-secrets.json: agent cannot read")]
```

The proxy listens on its own loopback port. It does not share a listener with the phone (8788) or the connector (8789).

### 2.1 Flow A: live sandboxed session with an Asks call

1. The person picks tools and the Shell switch, then "Start session".
2. The app sends `session/new` with `cwd` = workspace path, `_meta["acpcode/runner"]`, `_meta["acpcode/mcpEnabled"]`, and no `mcpServers`.
3. The gateway creates a proxy token bound to the chosen server ids. It replaces `mcpServers` with one entry, `gw`, type `http`, URL `http://localhost:<port>/mcp`, header `Authorization: Bearer <token>`.
4. The agent lists tools. The proxy returns only Runs and Asks tools of the chosen servers.
5. The agent calls `mail_send_message`. The rule is Asks.
6. The proxy holds the HTTP request and opens an approval (`acpcode-perm-<n>`) with options `allow_once` and `reject_once`. The arguments are in `toolCall.rawInput`.
7. The approval reaches subscribers, the inbox and push. No auto-approve path can see it (it is not an agent `session/request_permission`).
8. Allow: the proxy forwards the call and returns the result. Reject, timeout or cancel: the proxy returns a tool error "The owner did not approve this call."
9. If omp times out the call first (unknown, task 10.4), the gateway closes the approval as `agent_timeout` and runs nothing.

### 2.2 Flow B: routine run to approved proposal

1. The scheduler finds a due slot and inserts `routine_runs` (unique on routine and slot). If the insert fails, it does nothing.
2. It checks: routine enabled, current version rehearsed, no other run of this routine open, servers reachable.
3. It opens a session (the same path as `_acpcode/sessions/create`), runner `omp`, with a proxy token marked `run`.
4. The first prompt is the text of `agent.md`, then `SKILL.md`, then a generated header (date, time zone, limits).
5. Reads with rule Runs go through. An Asks call is stored as a proposal. The agent gets the text `Queued for the owner's approval (proposal <id>). It has not been done.`
6. The agent may annotate a proposal with `gateway_note` (summary, source id, tentative time).
7. The turn ends. The run is `done`. A push says how many actions wait.
8. The person opens a proposal. The app shows every argument. "Send reply" sends `_acpcode/proposals/approve` with the `argsHash` it showed.
9. The gateway marks `executing`, calls the tool once with the stored arguments, then records `executed` or `failed`.
10. No answer by `expires`: state `expired`. Nothing runs.

### 2.3 Flow C: rehearsal

1. "Rehearse now" creates a run with trigger `rehearsal` and slot `rehearsal:<uuid>`.
2. Same as flow B, except: every call to a tool not classed `read` is recorded with `rehearsal = 1` and is never executable, whatever its rule. `proposals/approve` refuses such a row (`-32001`, `reason: "rehearsal"`). The executor also refuses it.
3. The agent gets the same "Queued" text as in a real run.
4. On a `done` rehearsal the gateway sets `rehearsed_version`. "Turn on" is then allowed.

### 2.4 Flow D: Mac asleep and wake

1. The app cannot connect. It shows its cached copy with the cache time and the last time the gateway answered. Nothing can be approved or changed. A new task is queued on the phone.
2. The Mac wakes. The scheduler's next wall-clock poll sees missed slots.
3. Per routine: the latest missed slot runs once if it is at most `catchUpSeconds` old (default 43,200). Every other missed slot gets a row with state `missed`.
4. Proposals past `expires` become `expired` before anything else is served.
5. The gateway refreshes the data cache.
6. The phone reconnects, sends queued tasks (each shows its result), and reloads.

## 3. oh-my-pi findings

Source: `github.com/can1357/oh-my-pi`, paths under `packages/coding-agent/src/`, tags v18.2.3 (our pin, `deploy/omp-project.Containerfile`) and v19.8.11. Read on 2026-12-23. Nothing was run. The version of the `omp` binary that the live srt gateway uses (`~/acpcode/tools/omp`) is **unknown**; task 10.1 records it.

| Topic | v18.2.3 | v19.8.11 | Status and source | What it means |
| --- | --- | --- | --- | --- |
| Approval level of MCP tools | `write` | `write` | confirmed in source: `mcp/tool-bridge.ts:691` (v18), `:892` (v19). `readOnlyHint` does not change it | Server annotations cannot make a tool safe in omp |
| `tools.approvalMode` default | `yolo` | `yolo` | confirmed in source: `config/settings-schema.ts:4282` (v18), `tools/settings.ts:452` (v19) | We must set `always-ask` ourselves |
| How a prompt reaches the client | session UI; in ACP it is form elicitation | ACP `session/request_permission` (`session/acp-tool-approvals.ts:93`), except `always-ask-cached` mode, restricted folders and provider safety checks (`wrapper.ts:558-561`) | v18 UI path confirmed in source; elicitation route reported, verify. v19 confirmed in source | v18 prompts send no push and no `awaiting_approval` (D-090). v19 uses our inbox, and the auto-approve switches would answer it |
| Options offered | select Approve or Deny | `allow_once`, `allow_always` ("Always allow in this session"), `reject_once` | confirmed in source | A second-layer prompt can grant a session-wide allow. The overlay must make prompts for proxy tools not happen |
| Per-tool policy | `tools.approval.mcp__<server>_<tool>: allow\|deny\|prompt`, exact name, no per-server wildcard, 64-character cap with a hash | same | reported, verify | The proxy keeps names short and stable |
| Is a `deny` tool hidden from the model | unknown | unknown | not determined | Off tools are hidden by the proxy, not by omp |
| Config layers, low to high | home `config.yml`, project `.omp/config.yml`, `--config` overlay, runtime flags | same | reported, verify. No guard found against a project file setting `yolo` | The agent can write home and project. Tasks 10.5, 10.6 |
| MCP servers in ACP sessions | only `session/new.mcpServers`, not `mcp.json` on disk | same | reported, verify | One proxy entry per session is possible |
| Built-in tools | `--tools <list>` or `--no-tools`; `tools.approval.bash: deny` | same | reported; not verified for v18 | Productivity runner turns built-ins off. Task 10.7 |
| Subagents | run `yolo`; the parent `task` call is the only gate | same | reported, verify | `task` stays off |
| Docs vs source | `docs/approval-mode.md` at HEAD still says form elicitation | source disagrees | confirmed in source | Trust the source and the probe |
| Timeout of an approval wait | n/a | unknown | not determined | Task 10.2 |
| MCP call timeout while the gateway holds a call | unknown | unknown | not determined | Task 10.4 decides how long a held call may wait |

D-108 describes an ACP permission gate for bash, destructive edit, delete and move, read from 18.18.3. Whether 18.2.3 has it is **unknown**. Task 10.2 records it.

## 4. Data model

### 4.1 Schema steps

The store is at schema 12 (`gateway/internal/store/store.go`, `schemaV1` to `schemaV12`). This work adds three steps. Each migrates in place. Migration tests that rebuild old shapes must drop the new tables and columns (as in D-067).

| Step | Task | Change |
| --- | --- | --- |
| v13 | 10.10 | `projects.kind`; tables `tool_catalog`, `tool_sources`, `routines`, `routine_versions`, `routine_runs` |
| v14 | 12.1 | table `proposals` |
| v15 | 13.2 | tables `items`, `item_sources` |

### 4.2 Columns

`projects.kind TEXT`: NULL means `code`; `productivity` marks the workspace.

`tool_catalog` (primary key `server_id, tool_name`):

| Column | Type | Meaning |
| --- | --- | --- |
| server_id, tool_name | TEXT | id from the D-107 list; the server's own name |
| title, description | TEXT | from `tools/list`. Untrusted text |
| input_schema | TEXT | JSON |
| schema_hash | TEXT | SHA-256 of name, description and input schema |
| class | TEXT | `read`, `change` or `send` (leaves your account or destroys). Set by the owner; seeded `change` |
| rule | TEXT | `runs`, `asks`, `off`. New rows are `off` |
| reviewed_hash | TEXT | hash the owner reviewed. If it differs from `schema_hash`, the tool acts as `off` |
| first_seen, updated | TEXT | RFC 3339 UTC |
| updated_by | TEXT | identity/device or `cli` |

`tool_sources` (primary key `server_id`): `rules_revision INTEGER`, `reachable INTEGER`, `error_code TEXT`, `since TEXT`, `checked TEXT`.

`routines`: `id TEXT PRIMARY KEY` (12 hex), `name`, `enabled INTEGER`, `paused_reason TEXT` (`owner`, `edited`, `rules_changed`), `schedule TEXT` (JSON `{days:[1..7], times:["HH:MM"]}`), `timezone TEXT` (IANA), `runner TEXT`, `server_ids TEXT` (JSON), `narrow TEXT` (JSON `{"<serverId>/<tool>":"asks"|"off"}`), `limits TEXT` (JSON), `current_version INTEGER`, `rehearsed_version INTEGER`, `created`, `updated`.

`routine_versions` (primary key `routine_id, version`): `sha256 TEXT`, `note TEXT`, `created TEXT`, `rehearsed_at TEXT`. Files: `<stateDir>/routines/<id>/v<n>/agent.md` and `SKILL.md`, mode 0600, folder 0700, at most 64 KiB each, written with `writeFileAtomic`.

`routine_runs`: `id TEXT PRIMARY KEY`, `routine_id`, `slot TEXT`, `trigger` (`schedule`, `catch_up`, `manual`, `rehearsal`), `version`, `state` (`running`, `done`, `failed`, `missed`, `skipped`), `session_id`, `started`, `ended`, `error_code`, `error_text` (fixed set, no content), `counts TEXT` (JSON: reads per kind, seconds, proposals). `UNIQUE(routine_id, slot)`.

`proposals`:

| Column | Meaning |
| --- | --- |
| id, group_id | 16 hex. Calls of one run to one tool share a group |
| run_id, routine_id, session_id | origin |
| server_id, tool_name | real names |
| args_json, args_hash, revision | exact arguments; SHA-256 of canonical JSON; starts at 1 |
| original_args_json | arguments as the agent sent them |
| summary | model text from `gateway_note`, at most 200 characters |
| source_ref | JSON `{serverId, kind, itemId}`, checked against what the gateway returned in this run |
| tentative | JSON event or task shown before approval |
| state | `pending`, `executing`, `executed`, `failed`, `unknown`, `discarded`, `expired` |
| rehearsal | 0 or 1. A row with 1 is never executable |
| created, expires, decided_by, decided_at, executed_at, result_code | |

`items` (primary key `server_id, kind, item_id`): `kind` (`event`, `task`, `message`), `data TEXT` (normalised JSON), `fetched_at`. `item_sources` (primary key `server_id, kind`): `fetched_at`, `ok`, `error_code`, `truncated`.

### 4.3 Files in the state folder

| Path | Writer | Content |
| --- | --- | --- |
| `<stateDir>/mcp-servers.json`, `mcp-secrets.json` | admin CLI (D-107), existing | gains optional `signInHelp` (text), `allowedDomains` (stdio sandbox) and `sandbox` (`srt`, the default, or `none`) per entry |
| `<stateDir>/productivity/mappings/<serverId>.json` | admin CLI | field mapping (4.4) |
| `<stateDir>/productivity/omp-overlay.yml` | gateway at agent start | omp `--config` overlay. Must be readable and not writable in the sandbox. `stateDir` is read-denied by srt (`denyRegions`), so the runner adds this one file to the read list |
| `<stateDir>/routines/...` | gateway | versions |

### 4.4 Server mapping

A mapping says how one server's tools give events, tasks and messages. The owner writes and reviews it on the Mac (`acpcode-gateway --config <file> mcp-server mapping put <id>`). It has no expressions and no code.

```json
{
  "events":   { "tool": "list_events", "args": {"start": "{from}", "end": "{to}"}, "list": "events",
                "fields": {"id": "id", "title": "summary", "start": "start.dateTime", "end": "end.dateTime",
                           "location": "location", "people": "attendees[].displayName", "video": "hangoutLink"} },
  "writes":   { "task_add":  { "tool": "create_task", "args": {"title": "{title}", "due": "{due}"} },
                "task_done": { "tool": "complete_task", "args": {"id": "{id}"} } },
  "compose":  { "send_message": { "to": "to", "cc": "cc", "bcc": "bcc", "subject": "subject", "body": "body", "attachments": "attachments" } }
}
```

Rules:

- A read mapping may name only a tool of class `read` with rule `runs`.
- The result is read from MCP `structuredContent`, else from one text block that parses as JSON. A server that returns prose cannot be mapped. It then works in sessions and routines but does not feed Today (verify per server, task 10.8).
- `tasks` and `messages` use the same shape. `messages` needs `get` (by id) for "Open".
- `compose` only controls labels on the review screen. It never hides an argument.

The field names in the example are illustrative. Real ones come from task 10.8.

### 4.5 Config

A new optional block in the gateway config. Absent means the feature is off and no new listener starts.

```json
"productivity": {
  "workspace": "/Users/you/acpcode/projects/assistant",
  "runner": "assistant",
  "shellRunner": "assistant-shell",
  "proxyPort": 8790,
  "timezone": "Europe/London",
  "workingHours": ["09:00", "18:00"],
  "earlyBefore": "08:30",
  "refreshSeconds": 900,
  "proposalRetentionDays": 7
}
```

Validation at load and in `--dry-run`: `runner.kind` is `srt`; `runner.allowLocalBinding` is true; both runner ids exist and are `omp` commands; the workspace is inside a project root; the time zone loads with `time.LoadLocation`; `proxyPort` differs from `listen.port` and `connector.port`.

## 5. Wire methods

All are `_acpcode/*`, answered by the gateway (D-024), full token scope only. `scope.go` already refuses any method not listed for intent and connector tokens, so no new entry is added there. `initialize` lists the extension `productivity` when the config block is present.

Common errors: `-32602` bad params or unknown id (`data.reason`: `unknown_session`, `unknown_server`, `unknown_routine`, `unknown_proposal`); `-32001` refused by state (`data.reason` as listed); `-32000` cannot reach or save; `-32003` scope.

### 5.1 Reused

| Method | Use |
| --- | --- |
| `_acpcode/projects/list` | each project gains `kind` when it is `productivity` |
| `_acpcode/sessions/index`, `subscribe`, `stop`, `delete`, `read` | productivity sessions |
| `session/new` with `_meta["acpcode/runner"]`, `_meta["acpcode/mcpEnabled"]` | new sandboxed session. In the workspace, a non-empty `mcpServers` is `-32602` (`reason: "phone_servers"`) |
| `_acpcode/mcp/servers/list` | server names |
| `_acpcode/mcp/servers/setEnabled` | change a session's servers (`turn_open` refusal) |
| `_acpcode/approvals/pending`, `answer` | held calls |
| `_acpcode/push/register` | unchanged |
| `_acpcode/projects/setAutoApprove`, `sessions/setAutoApprove` | refused in the workspace: `-32001`, `reason: "productivity"` |

### 5.2 New

| Method | Params | Result | Errors beyond common |
| --- | --- | --- | --- |
| `_acpcode/productivity/info` | none | `{workspace: {projectId, path}, runner, shellRunner, timezone, workingHours, counts: {approvals, openTasks, failedRoutines}}` | |
| `_acpcode/productivity/today` | none | `{date, checkedAt, sources, proposals, events, tasks, notes}` | |
| `_acpcode/productivity/upcoming` | `{days?}` (1 to 14, default 14) | `{from, to, checkedAt, sources, days: [{date, events, due, routines, proposed, flags}], worthPlanning}` | |
| `_acpcode/productivity/tasks` | `{cursor?}` | `{openCount, sections: [{id, total, tasks}], proposals, nextCursor?}` | |
| `_acpcode/productivity/refresh` | none | `{checkedAt, sources}` | at most 1 per 30 s: `-32001 too_soon` |
| `_acpcode/productivity/act` | `{action: "task_add", title, due?, clientId}` or `{action: "task_done", serverId, itemId}` | `{item}` | `rule_off`, `no_mapping`. `clientId` (UUID) makes a resend safe |
| `_acpcode/productivity/plan` | `{serverId, itemId}` or `{noteId}` | `{sessionId}`: a session started with a fixed prompt | |
| `_acpcode/productivity/source` | `{proposalId}` | `{kind, from, date, subject, text, truncated}` read now by the gateway | `no_source` |
| `_acpcode/mcp/rules/list` | none | `{servers: [{id, name, state, since?, counts: {runs, asks, off}, toReview, usedBy: [{routineId, name}], signInHelp?}]}` | |
| `_acpcode/mcp/rules/get` | `{serverId}` | `{revision, tools: [{name, title, class, rule, reviewed, changed}]}` | |
| `_acpcode/mcp/rules/set` | `{serverId, revision, tools: [{name, rule, class}]}` | `{revision}` | `stale_revision`; `send_cannot_run` |
| `_acpcode/proposals/list` | `{state?, routineId?}` | `{proposals: [summary]}` | |
| `_acpcode/proposals/get` | `{id}` | `{proposal: {…, tool, args, argsHash, revision, fields?, expires, source?, summary?}}` | |
| `_acpcode/proposals/approve` | `{items: [{id, argsHash}]}` (1 to 20) | `{results: [{id, state}]}` | per item: `changed`, `expired`, `rehearsal`, `rule_off`, `already_decided`, `server_offline` |
| `_acpcode/proposals/discard` | `{ids}` | `{results}` | `already_decided` |
| `_acpcode/proposals/edit` | `{id, argsHash, args}` | `{proposal}` with `revision + 1` | `changed`, `invalid_args` (against the tool's input schema) |
| `_acpcode/routines/list` | none | `{routines: [{id, name, enabled, pausedReason?, schedule, timezone, nextRun?, lastRuns, problem?}]}` | |
| `_acpcode/routines/get` | `{id, version?}` | `{routine, files: {agent, skill}, versions, toolSummary, weekRuns}` | |
| `_acpcode/routines/templates` | none | `{templates: [{id, name, detail}]}` | |
| `_acpcode/routines/draft` | `{description}` or `{templateId}` or `{sessionId}` | `{routine}` (not enabled) | `draft_failed`, `capacity` |
| `_acpcode/routines/save` | `{id, currentVersion, name?, schedule?, serverIds?, narrow?, limits?, agent?, skill?}` | `{routine}` | `stale_version`, `widens_rules`, `too_large` |
| `_acpcode/routines/rehearse` | `{id}` | `{runId}` | `run_open`, `capacity` |
| `_acpcode/routines/setEnabled` | `{id, enabled}` | `{routine}` | `not_rehearsed` |
| `_acpcode/routines/runNow` | `{id}` | `{runId}` | `run_open`, `not_rehearsed`, `capacity` |
| `_acpcode/routines/run` | `{runId}` | `{run, proposals, stopped}` | |
| `_acpcode/routines/delete` | `{id}` | `{}` | `run_open` |

Held calls: `_acpcode/approvals/pending` entries gain `kind: "tool"`, `server`, `tool`. `toolCall` has `title`, `kind: "other"`, `rawInput`. Options are `allow_once` and `reject_once` only.

Notification: `_acpcode/productivity/changed {what: "items"|"proposals"|"routines"|"rules"}`, to sockets that called a `productivity`, `proposals`, `routines` or `rules` read method. At most 2 per second (as `git/changed`, NFR-9). The app reloads; the notification has no content.

Admin CLI (host only, extends `mcp-server`, D-107): `mcp-server mapping put|delete <id>`, `mcp-server sync <id>` (run `tools/list` and print the catalogue), `tool-rule list|set <serverId> <tool> <runs|asks|off> [class]`, `routine put|list|run <id>` (used by Phase 10 before the app can).

New push events (extend `gateway/internal/push`): `actions_waiting` ("2 actions need approval"), `run_failed` ("Routine didn't run"). Title "Assistant". No routine name, subject or address. Payload keys: `event`, `sessionId`, at most 256 bytes (NFR-11). The builder requires a session id; a run that failed before it had one sends the run id there.

## 6. Screens

Common to all screens:

- New code in `ACPCode/Fork/Productivity/`. Client code in `ACPClient/Sources/ACPClient/Gateway/` (`GatewayProductivity.swift`, `GatewayToolRules.swift`, `GatewayProposals.swift`, `GatewayRoutines.swift`).
- Status is a glyph plus a word, never colour alone (D-103). Colours come from `ForkTokenTable`. The purple accent is a new token with contrast tests (the current `ForkTone` cases have none).
- Touch targets are at least 44 pt (`ForkHitTarget`). Text uses `ForkType` and Dynamic Type; rows grow and wrap; at accessibility sizes the time column moves above the title.
- "Offline" means no gateway connection. "Stale" means `checkedAt` older than 2 x `refreshSeconds`; the subtitle then says "Checked yesterday at 22:14" with a warning glyph.
- Text that came from mail, calendar or the model is shown as plain text. No links open by tap, no Markdown, no remote images.

### 6.1 Today

![Today](productivity-wireframes/today.png)

**Purpose.** What needs a decision, then what happens today.

| Element | Value from |
| --- | --- |
| Menu button badge "1" | pending approvals in the Code area |
| Refresh-style button (top right) | opens Routines (the same glyph as Routines in the drawer) |
| "Tuesday 12 January. Checked at 07:02" | `today.date`; `today.checkedAt` |
| Today / Upcoming control | local state |
| "Needs approval 3" | `today.proposals` (pending, grouped by `group_id`) plus held calls in workspace sessions |
| Row title "Reply to Priya Nair" | built by the gateway from tool and arguments (compose mapping) |
| Row subtitle "She needs a call time by noon" | `summary` from `gateway_note`; else the tool name |
| "3 events, 1 task" | counts of the list below |
| Event rows | `today.events`: start, title, duration and video or people |
| "Leave by 13:35" | only if the mapping gives a `leaveBy` field. Otherwise the location |
| "Task … Best before 11:00" | a task due today; the second line is `notes` text for that item |
| "Clash" pill | gateway flag (6.2) on the later event |
| "Ask or add a task" | composer |

**Actions.** Row: Review (6.3). Pull to refresh: `productivity/refresh`, then `today`. Task circle: `productivity/act task_done`. Return in the composer: start a workspace session with the text. A chip "Add as task" appears when text is present: `act task_add`.

**States.** Loading: cached copy with its age, or three placeholder rows. Empty: "Nothing needs you" and "No events today". Error per source: a row "Calendar didn't answer at 07:02" with "Try again"; other sources still show. Not configured: "Set up on your Mac" with the CLI step. Offline: 6.4. Very many: show 5 approvals then "Show all (N)"; events are not cut. Expired: the row leaves the list; if it was on screen, "Expired. Nothing was sent."

**Accessibility.** Order: menu (label "Menu, 1 waiting in Code"), Routines, heading "Today", date, segment, heading "Needs approval, 3", rows, heading "Your day", rows, composer. Approval row: "Needs approval, email, Reply to Priya Nair, She needs a call time by noon". Event: "14:30, Design sync, with Lena and Marco, clashes with another event".

**App files.** Add `ProductivityHomeView.swift`, `TodayView.swift`, `TodayModel.swift`, `TodayRows.swift`, `ProductivityComposer.swift`. Change `ContentView.swift` (`mainRoot` shows the area's root).

**Tests.** `TodayModelTests` (sections, grouping, offline, expired), `TodayRowsAccessibilityTests` (labels); `GatewayProductivityTests` (decoding).

### 6.2 Upcoming

![Upcoming](productivity-wireframes/upcoming.png)

**Purpose.** The next days, with what needs preparation.

**Range.** Tomorrow to 14 days ahead, in the gateway's time zone. Today is on the Today segment.

**Grouping.** One section per day, "Tomorrow, Wednesday 13", then "Thursday 14". Inside: timed events by start, all-day events first, then due tasks, then routines. A day with nothing is not listed in the list (it stays in the strip).

**Day strip.** Seven days from tomorrow, scrollable to 14. The number under a day = events + tasks due + tentative items. Routines are not counted. No number when zero. Tap scrolls to the section.

**Unapproved items.** An item from a pending proposal's `tentative` field. It has a dashed border and a "Not set" pill, and the second line "Once you approve the reply". Tap opens the proposal. It is removed when the proposal closes.

**Flags.** Computed by the gateway from cached items, in one pure function, so they are testable.

| Flag | Rule |
| --- | --- |
| Clash | two timed events overlap, both not declined and not marked free |
| Early | the first timed event of a day starts before `earlyBefore` |
| No time set aside | a task due within 7 days with no calendar event whose title holds the task title (case-insensitive) |
| Missing preparation | only from a routine's `gateway_note(kind: "missing", itemId)`. The gateway does not infer it. Shown as the assistant's note |

**Counts in headers.** "2 events, 1 routine", "4 due": computed.

**"Plan".** Sends `productivity/plan` for the task. The gateway starts a workspace session with a fixed prompt naming the task and the free slots it computed inside `workingHours`. The agent proposes a calendar event; creating it is Asks, so the person approves it. "Plan" itself changes nothing. The button shows progress, then opens the session.

**Actions.** Segment to Today. Row tap: detail sheet (title, time, location, people). Task circle: `task_done`. Composer "Ask about the next days": new session.

**States.** As Today. Empty: "Nothing in the next 14 days". Very many: at most 10 rows per day, then "Show N more".

**Accessibility.** Strip item: "Wednesday 13 January, 3 items"; selected trait on the shown day. Each day header is a heading. Flags are words ("Early start"). "Plan" label: "Plan Renew passport".

**App files.** `UpcomingView.swift`, `DayStrip.swift`, `UpcomingModel.swift`. Gateway: `gateway/internal/agenda/flags.go`.

**Tests.** Go `TestFlags*` (overlap edges, declined, DST day); `UpcomingModelTests` (strip counts, tentative rows).

### 6.3 Review an action

![Review an action](productivity-wireframes/review-action.png)

**Purpose.** See exactly what will run, then run it, edit it or drop it.

| Element | Value from |
| --- | --- |
| "Needs approval" pill | `proposal.state` |
| Title | gateway-built from tool and arguments |
| To, Subject, body | `args` through the `compose` mapping |
| Every other non-empty argument (cc, bcc, attachments, unknown keys) | listed below, always. Nothing is hidden |
| "Why this was drafted" | `source`: sender, time, quoted line, read by the gateway from the server, not from model text |
| "Mail: send 1 message. 1 recipient, no attachments. This exact text." | computed from `args` |
| "Expires at 19:00. If you do nothing, nothing is sent." | `expires` |
| Buttons | "Discard", "Edit", and a verb from the tool class ("Send reply", "Move the event", "Add 2 tasks") |

**Actions.** Approve: `proposals/approve {id, argsHash}`. Discard: `proposals/discard` (no confirmation; nothing is lost but the draft, and it stays in history 7 days). Edit: an editor for string fields (others as JSON), then `proposals/edit`; the screen shows the new revision and still needs Approve. Open: `productivity/source`.

For a held call (live session) the same view is used with `approvals/answer`, without Edit and without a source.

**States.** Loading; "Sending…" with buttons off (one tap only); "Sent at 07:14"; failed with the server's fixed error code and "Try again is not offered. Open the service and check." ; `unknown` as C-7; `changed` ("This changed. Read it again."); expired (buttons removed); answered elsewhere; offline (read only, "Paused"); long body scrolls, bottom bar stays.

**Accessibility.** Order: back, state, title, To, Subject, other arguments, body, source, what will run, expiry, Discard, Edit, Approve. The approve label includes the target: "Send reply to priya.nair@example.com". Discard is not placed first in the rotor's actions. Buttons stack vertically at accessibility sizes.

**App files.** `ProposalReviewView.swift`, `ProposalReviewModel.swift`, `ProposalArgumentsView.swift`, `ProposalEditView.swift`.

**Tests.** `ProposalReviewModelTests`: hash sent equals hash shown; all arguments rendered; double tap sends once; edit bumps revision; `changed` reloads.

### 6.4 Mac asleep

![Today, Mac asleep](productivity-wireframes/today-mac-asleep.png)

**Purpose.** Honest offline state.

| Element | Value from |
| --- | --- |
| "Your Mac last answered at 22:14" | time of the last successful gateway response, kept on the phone |
| "Morning review was due at 07:00. It runs once when the Mac is back." | cached routine schedule. The phone cannot know that it did not run, so the text says "was due" and "Nothing can be sent from here" |
| "Try again" | reconnect |
| "Last night's copy, From 22:14" | phone cache of the last `today` and `tasks` results |
| "Paused" pill | a cached pending proposal |
| "From this phone's calendar" | optional task 13.9 (EventKit). Without it, cached events show under "Last night's copy" |
| "Add a task to send later" | local queue |

**Actions.** Read a cached proposal (buttons disabled with the reason). Add a task: stored on the phone with a `clientId`; sent with `act task_add` on reconnect; a row shows "Waiting to send" and can be removed.

**Cache.** One file per server, `NSFileProtectionComplete`, excluded from backup (as `ACPCode/Security/StoreProtection.swift`). It holds the last `today`, `upcoming`, `tasks` and pending proposals. Deleting the server deletes it.

**States.** No cache: "Nothing saved yet." Cache older than 7 days: not shown, deleted. Queued task refused on send: stays with the reason.

**Accessibility.** The banner is first, announced on appear. The moon glyph is decorative.

**App files.** `ProductivityCache.swift`, `OfflineBanner.swift`, `PendingTaskQueue.swift`.

**Tests.** `ProductivityCacheTests` (protection, age, delete), `PendingTaskQueueTests` (resend once).

### 6.5 Tasks

![Tasks](productivity-wireframes/tasks.png)

**Purpose.** All open tasks, grouped by time.

| Element | Value from |
| --- | --- |
| "14 open" | `tasks.openCount` |
| "Needs approval" rows | pending proposals of task write tools |
| Today, This week, Later | gateway grouping by due date: overdue and today; after today up to Sunday; everything else, no date last |
| Second line | note ("Best before 11:00"), due date, origin ("From mail"), or "Done at 07:12" |

**Actions.** `+` and "Add a task": `act task_add`. Circle: `act task_done`. A tap by the person is the approval for that one call. It works when the mapped write tool's rule is Runs or Asks, never Off (audit source `owner`). No undo in version 1: the tool set has no mapped "reopen"; the row stays struck through as "Done at 07:12" until the next day.

**States.** Loading, empty ("No open tasks"), no task server mapped, offline (cached; add queues; circles off), very many: "Later" shows 20 then pages by `cursor`.

**Accessibility.** Circle is a separate 44 pt button: "Mark Renew passport done". Done rows say "done".

**App files.** `TasksView.swift`, `TasksModel.swift`.

**Tests.** `TasksModelTests` (grouping, add, done, offline queue); Go `TestAct*` (rule off refused, `clientId` idempotent).

### 6.6 Tools

![Tools](productivity-wireframes/tools.png)

**Purpose.** Which servers exist, their state, and who uses them.

| Element | Value from |
| --- | --- |
| Rows and "3 run by themselves, 2 ask, 3 off" | `mcp/rules/list` |
| Needs attention: "2 new tools are off" (Review) | `toReview > 0` |
| "Can't be reached since 06:10" (Offline) | `state`, `since` |
| "3 routines" | `usedBy` |
| Footer | fixed text |

**Actions.** Row: Tool rules. "3 routines": Routines. "Start a session with tools": New sandboxed session.

**States.** Loading; "No servers yet. Add one on your Mac." with the command; gateway without `productivity`; offline (cached list, rows not openable); very many (at most 32 servers, D-107; the list scrolls).

**Accessibility.** "Mail, 3 run by themselves, 2 ask, 3 off, button". Pills are words.

**App files.** `ToolsView.swift`, `ToolsModel.swift`. Change `ACPCode/Fork/Settings/SettingsMCPSection.swift` to link here for a productivity gateway.

**Tests.** `ToolsModelTests`.

### 6.7 Tool rules

![Tool rules](productivity-wireframes/tool-approvals.png)

**Purpose.** Set Runs, Asks or Off per tool.

**On it.** Sections "Reads" (class `read`) and "Changes" (classes `change`, `send`). Each row: title (server title, else name with spaces), real tool name, rule button. "Tools added later" is fixed text, not a setting. Footer fixed. "Save with Face ID".

**Actions.** Rule button: a menu Runs, Asks, Off. For a `send` tool, Runs is disabled with "Always asks" (open question Q-1). A menu item "Move to Reads / Changes" sets the class. Save: app Face ID gate (as `SkillBiometricGate`), then `mcp/rules/set` with `revision`. The gate is in the app only; the gateway cannot see Face ID.

**New and changed tools.** Shown at the top with "New" or "Changed", rule Off, until saved.

**Effect.** At once for the proxy (next call). Idle workspace agents are stopped so the overlay is rewritten. A routine whose `narrow` now names a looser rule than the global one keeps the stricter result (effective = stricter of both). Making a global rule looser does not pause routines; making a tool Off that a routine needs shows on that routine.

**States.** Loading; server offline (rules editable from the stored catalogue); unsaved changes guard on back; `stale_revision` ("Changed elsewhere. Reload."); very many tools: search field above 20 tools.

**Accessibility.** "Send a message, send_message, Asks, button". The rule is a word with a glyph.

**App files.** `ToolRulesView.swift`, `ToolRulesModel.swift`, `BiometricGate.swift` (generalise `SkillBiometricGate`, keep the old type).

**Tests.** `ToolRulesModelTests` (no save without gate; send cannot be Runs; revision).

### 6.8 New sandboxed session

![New sandboxed session](productivity-wireframes/sandbox-session.png)

**Purpose.** Pick tools and the sandbox, then start.

| Element | Value from |
| --- | --- |
| "Assistant, oh-my-pi, Qwen 35B on your Mac" | runner name from `initialize`; model text from the session model list after start, else config name |
| Tool switches and "3 run, 2 ask" | `mcp/rules/list`; defaults are `defaultEnabled` |
| "Notes, 2 tools to review" (off) | may be switched on; unreviewed tools stay off |
| Files "Its own workspace only" | fixed. It is the shared workspace folder |
| Network | "The model and your tools. Other programs on this Mac are reachable too." (C-2) |
| Shell commands | selects `shellRunner` |

**Actions.** Start: `session/new` (section 5.1), then the existing session screen. The chevron on "Assistant" is hidden when there is one choice.

**States.** Loading; no servers; `capacity` ("Too many agents running"); runner not configured (Shell switch hidden); offline (Start disabled).

**Accessibility.** Each switch: "Mail, 3 run, 2 ask, on". Turning Shell on asks for confirmation and says what it adds.

**App files.** `NewAssistantSessionView.swift`. Reuse `GatewayMCPCatalogModel` for the switches and `AppViewModel.startGatewaySession` for the start.

**Tests.** `NewAssistantSessionTests` (meta keys, no `mcpServers`, shell maps to runner).

### 6.9 Builder: describe

![Builder, describe](productivity-wireframes/builder-describe.png)

**Purpose.** Start a routine from words, a finished session, or a template.

**On it.** Text field (at most 4,000 characters); "A session you just finished" (latest idle workspace session, its title); three templates from `routines/templates` (static text shipped in the gateway: Morning review, Follow-up chaser, Week ahead).

**Actions.** "Draft the routine": `routines/draft`. The gateway runs one agent turn with no MCP servers except one tool, `gateway_draft_routine`, whose schema is the routine (name, days, times, server names, `agent.md`, `SKILL.md`). The gateway validates it. It never takes rules from the model. From a session, the prompt holds the person's own messages and the tool names used, not tool results (untrusted text).

**States.** Empty field disables the button; drafting (can take minutes with a cold local model: the first omp turn took about 3 minutes, RESULTS 2026-11-27) with a cancel; `draft_failed` keeps the text; offline.

**Accessibility.** The field is labelled by the heading. Templates read name and detail.

**App files.** `RoutineBuilderView.swift`, `RoutineBuilderModel.swift`.

**Tests.** `RoutineBuilderModelTests`; Go `TestDraftValidation`.

### 6.10 Builder: review

![Builder, review](productivity-wireframes/builder-review.png)

**Purpose.** Check schedule, abilities and limits before a rehearsal.

| Element | Value from |
| --- | --- |
| "Weekdays at 07:00. Next run tomorrow, on your Mac's time" | `schedule`, `timezone`, `nextRun` |
| "All 11 tools" | count of tools listed to this routine. Computed, not 11 |
| Reads by itself / Asks you every time / Never | generated from effective rules (tool titles), plus a fixed "browse the web, use a tool added later" |
| "Unanswered actions expire, After 12 hours" | `limits.expirySeconds` (default 43,200) |
| "10 minutes, 15 actions" | `limits.runSeconds` 600, `limits.maxActions` 15 (proposals plus Runs writes). A separate fixed cap of 200 calls |
| "Qwen 35B on your Mac. Mail text isn't sent to a cloud model" | shown only when the runner's model base URL host is `localhost`; otherwise name the host |
| "agent.md and SKILL.md" | version files |

**Actions.** Schedule row: editor (days, up to 4 times). "All tools": list with per-routine narrowing (Runs to Asks or Off, Asks to Off only). Limits rows: editors. Files: 6.12. "Rehearse now": `routines/rehearse`.

**States.** Saving; `widens_rules`; a needed server offline or to review (warning row, rehearse still allowed); rehearsing (progress, leave and return allowed).

**Accessibility.** The three ability rows start with their word: "Never: delete, forward, …".

**App files.** `RoutineReviewView.swift`, `RoutineScheduleEditor.swift`, `RoutineToolsNarrowingView.swift`.

**Tests.** `RoutineReviewModelTests`; Go `TestNarrowNeverWidens`.

### 6.11 Builder: rehearsal

![Builder, rehearsal](productivity-wireframes/builder-rehearsal.png)

**Purpose.** Show what it would do, with nothing changed.

| Element | Value from |
| --- | --- |
| "Nothing was changed. It read 31 mails, 6 events and 14 tasks in 1 min 48 s." | `routines/run`: `counts`. Counts come from mapped reads; unmapped reads say "made N reads" |
| "It would have asked you to" | rehearsal proposals: title, summary, tool and key argument |
| "Stopped" | calls the proxy refused: a tool that is Off or narrowed Off, called by name. See section 12: an unlisted tool is normally never called, so this list is usually empty and is hidden when empty |
| Buttons | "Change it" (back to 6.10), "Turn on" |

**Actions.** "Turn on": Face ID gate, `routines/setEnabled`.

**States.** Running; failed (which server, why); no actions ("It would not have asked for anything"); `not_rehearsed` if the version changed meanwhile.

**Accessibility.** The green box reads first. Code lines are read as text.

**App files.** `RehearsalView.swift`.

**Tests.** `RehearsalModelTests`; wire T-70.

### 6.12 Builder: files

![Builder, files](productivity-wireframes/builder-files.png)

**Purpose.** Read and edit the two files; see versions.

**On it.** Segment `agent.md` / `SKILL.md`; monospaced text; note that permissions are not in these files; versions with "Current", "Rehearsed today at 06:20", "Compare".

**Actions.** "Edit in Code" cannot be built (section 12). The button is "Edit": an in-app text editor (as `SkillsEditorView`), Face ID gate, `routines/save` with `currentVersion`. A save makes version n+1, sets `paused_reason: "edited"`, and keeps the routine off until rehearsed. "Compare": a line diff, made in the app.

**Frontmatter.** `name`, `description`, `model`, `skills`. `model` is applied with `session/set_model` when the agent offers models (D-112; whether omp accepts it is unknown, task 10.7). Other keys are ignored. No key grants anything.

**States.** Loading; over 64 KiB; `stale_version`; one version (no Compare); very many versions: keep the last 20.

**Accessibility.** The text is one element per paragraph; "Current" is a word.

**App files.** `RoutineFilesView.swift`, `RoutineFileEditor.swift`.

**Tests.** `RoutineFilesModelTests`; Go `TestRoutineVersionPauses`.

### 6.13 Routines

![Routines](productivity-wireframes/routines.png)

**Purpose.** State of every routine.

| Element | Value from |
| --- | --- |
| "Next: Follow-up chaser at 12:00" | earliest `nextRun` |
| Name, schedule, switch | `routines/list` |
| Marks (last 7 runs): Done, Needs approval, Failed, Missed | `lastRuns`; "Needs approval" = run done with pending proposals |
| Failure box "Didn't run at 06:30. The mail sign-in expired." | `problem`. "sign-in expired" only for an HTTP 401 from the server; otherwise "Mail didn't answer" |
| "Show how" | the server's `signInHelp` text |
| "Paused since 3 January" | `updated`, `pausedReason` |

**Actions.** Row: routine (6.10 with history). Switch: `setEnabled` (Face ID when turning on). `+` and "New routine": 6.9. Swipe: delete with confirmation.

**States.** Loading; empty ("No routines yet"); offline (cached, switches off); run in progress (spinner mark, word "Running"); very many (at most 20 routines).

**Accessibility.** Marks are one element: "Last 7 runs: 5 done, 1 missed, 1 needs approval". The legend is a list. Switch label: "Morning review, on".

**App files.** `RoutinesView.swift`, `RoutinesModel.swift`, `RunMarks.swift`.

**Tests.** `RoutinesModelTests`, `RunMarksTests` (label text).

### 6.14 Area switch: Code drawer

![Code drawer](productivity-wireframes/drawer-code.png)

**Purpose.** Choose the area; Code stays as it is.

**Change (D-156, not built):** a tab bar replaces this segment on iPhone and iPad. See `area-tab-bar-plan.md`.

**On it.** Segment "Code / Productivity" at the top; Projects (count), New session, sessions with status pills; a bar "3 waiting in Productivity"; "Tools and settings".

The wireframe shows no server chip and no other connections. Keep them (`ServerTopChip`, D-113 list): the segment goes under the chip. The segment shows only when the selected server lists `productivity`. Code lists exclude projects with `kind: "productivity"` and their sessions.

**Actions.** Segment: switch area (stored per device). Bar: switch area and open its approvals. "Tools and settings": existing settings sheet, with a Tools row.

**States.** No productivity gateway: no segment, today's drawer. Zero waiting: no bar.

**Accessibility.** Segment is a picker, "Area, Code, selected". The bar: "3 waiting in Productivity, button". Status pills keep their words.

**App files.** `AreaSwitch.swift`, `AreaModel.swift` (pure: area, counts, filtering), `OtherAreaBar.swift`. Change `ContentView.swift` (`SessionListPage`), `ACPCode/Fork/Sidebar/SidebarGatewaySections.swift`, `AllSessionsList.swift`.

**Tests.** `AreaModelTests`; extend `AllSessionsListTests`.

### 6.15 Area switch: Productivity drawer

![Productivity drawer](productivity-wireframes/drawer-productivity.png)

**On it.** Today (count of approvals), Routines ("1 failed"), Tasks (open count), "Recent": workspace sessions newest first (title, time or "You asked at 07:05", status pill), "1 waiting in Code", "Tools and settings". No Upcoming row: it is a segment of Today.

**Values.** `productivity/info.counts`; `sessions/index` for the workspace; a run's session is titled with the routine name (`SetSessionTitle`).

**Actions.** Row opens the screen and closes the drawer (`openFromDrawer`). Recent row opens the existing session view. Delete by the existing session actions.

**States.** Loading, empty "No recent work", offline (cached counts, greyed), very many: 20 recent then "All".

**Accessibility.** "Today, 3 need approval, selected".

**App files.** `ProductivitySidebar.swift`. Add destinations to `NavigationDestination` in `ContentView.swift`.

**Tests.** `ProductivitySidebarTests`.

### 6.16 iPad Today

![iPad Today](productivity-wireframes/ipad-today.png)

**Purpose.** Approvals and the day side by side.

**Layout.** Sidebar, content column, day timeline. The app has no iPad split shell today: iOS always uses `SlideOverDrawer` (`ContentView.containerView`), and PLAN 7.3 is open. Task 15.1 builds a regular-width split for the Productivity area only.

**On it.** Sidebar as 6.15. Content as 6.1, plus one expanded approval card ("Calendar: update 1 event. Lena and Marco get a changed invite." computed; "Both are free" only as a model note), and a Tasks list in place of mixed rows. Timeline 08:00 to 18:00 (grows to fit events); the proposed time as a dashed block from `tentative`.

**Actions.** One tap on a card expands it; "Move the event" approves with the shown hash; an "Open" affordance gives the full review (6.3). A card must show every argument before Approve is enabled; if they do not fit, only "Review" is offered.

**States.** As 6.1. Narrow (Slide Over, Stage Manager under 700 pt): the phone layout.

**Accessibility.** Reading order: sidebar, content, timeline. The timeline is a list to VoiceOver ("14:00 to 15:00, Dentist"), with "proposed" said for the dashed block. Cmd+1 to Cmd+3 select Today, Routines, Tasks.

**App files.** `ProductivitySplitView.swift`, `DayTimeline.swift`, `ApprovalCardExpanded.swift`.

**Tests.** `DayTimelineLayoutTests` (overlap columns), `ProductivitySplitTests`.

### 6.17 iPad Upcoming

![iPad Upcoming](productivity-wireframes/ipad-upcoming.png)

**On it.** "13 to 17 January": five day columns (as many as fit, 3 to 7). Each: flag line ("Early start", "2 events", "4 due", "Nothing planned", "1 routine"), cards, routines as plain text. "Worth planning now": items with "No time set aside" or a "missing" note, with "Plan it" or "Draft it". "Thursday 13:00 to 14:00 is free" is computed from events inside `workingHours`.

**Actions.** "Plan it", "Draft it": `productivity/plan`. Card: detail or proposal.

**States.** As 6.2. "Worth planning now" hidden when empty; at most 5.

**Accessibility.** Each column is a container headed "Wednesday 13 January". Dashed cards say "not set".

**App files.** `UpcomingColumnsView.swift`. **Tests.** `UpcomingColumnsTests`.

### 6.18 iPad Routines

![iPad Routines](productivity-wireframes/ipad-routines.png)

**On it.** Week grid Monday to Sunday: past cells show the run state (worst state when a day has two slots); future cells show the first planned time. Below: the selected run (reads, duration, proposals, "Run again with version 3") and the failure card ("Show how", "Run again").

**Values.** `routines/list`, `routines/get.weekRuns`, `routines/run`. "The 12:00 run will also fail until then" is shown only for a 401.

**Actions.** Row selects; cell selects the run; "Run again": `routines/runNow` (a new manual run; nothing from the old run is replayed).

**States.** As 6.13. Under 700 pt: the phone screen.

**Accessibility.** The grid is a table with row and column headers: "Morning review, Tuesday 12, waiting".

**App files.** `RoutineWeekGrid.swift`, `RunDetailView.swift`. **Tests.** `RoutineWeekGridTests`.

## 7. Tasks

Numbered as PLAN.md phases, starting at 10. Check commands:

- `GO <pkg> <name>` = `(cd gateway && go test ./internal/<pkg> -run '<name>')`
- `WIRE <file>` = `(cd gateway && go build -trimpath -o bin/acpcode-gateway ./cmd/acpcode-gateway && node --test test/<file>.test.mjs)`
- `PKG <name>` = `swift test --package-path ACPClient --filter <name>`
- `APP <Class>` = `xcodebuild -project ACPCode.xcodeproj -scheme ACPCode -destination 'platform=iOS Simulator,name=iPhone 17' test -only-testing:ACPCodeTests/<Class>`

`scripts/check.sh` runs after each task (CLAUDE.md). Record probe and live results in `docs/RESULTS.md`. Before Phase 10, run it once on a clean tree and record the known failures (RESULTS 2026-11-27 lists wire tests that failed on a clean `HEAD`).

`[!]` = blocked on the owner or on owner hardware. Tasks from 10.9 on depend on 10.0. The probes (10.1 to 10.7) and 10.8 do not: they inform the decisions.

### Phase 10: probes, then one read-only morning run

Goal: at 07:00 the gateway runs one omp session under `srt` that reads through the proxy and writes a summary. It shows in the existing app as a session, with the existing "Turn finished" push. No app change. No tool can change anything.

Probes use a disposable HOME, a fake MCP server, and test data. Stop after 10.7 and report.

- [ ] **10.0** (S) Owner approves D-138 to D-149. [!] Files: `docs/DECISIONS.md`, `docs/SPEC.md` (section 8 rows, with the tasks below added to `docs/PLAN.md` in the same change so `scripts/check-docs.mjs` passes). Test first: none. Check: `node scripts/check-docs.mjs`. Done: entries merged. Depends: 10.1 to 10.7, because D-139, D-141 and D-146 use their results.
- [ ] **10.1** (S) Install a pinned omp 19.x (19.8.11 was read) for the srt runner; record the live 18.x binary version first. Files: `deploy/omp-project.Containerfile`, `docs/MAC-SETUP.md`. Test first: `omp --version` in the sandbox prints the pin. Check: a `pong` turn through the gateway. Install beside the live binary; do not change the live gateway. Done: RESULTS entry. Depends: none.
- [ ] **10.2** (M) Approval matrix (closes D-108 item 5). For v18.2.3 and the pin: modes `yolo`, `always-ask`; tools MCP, bash, write, edit, delete; record which send `session/request_permission`, elicitation or nothing, with and without the overlay; the v19 wait timeout. Files: `gateway/scripts/probe-omp-approvals.mjs` (new). Test first: the script's expected table with all cells "unknown". Check: `node gateway/scripts/probe-omp-approvals.mjs`. Done: table in RESULTS. Depends: 10.1. Needs a running local model [!].
- [ ] **10.3** (M) Sandbox to proxy reach. Compare (a) HTTP on `localhost` with `allowLocalBinding` and (b) a stdio shim over a Unix socket (srt Unix-socket setting: verify it exists in 0.0.83; socket path under 104 bytes). Record: does omp send loopback requests through srt's proxy (Bob does, RESULTS), can the model still be reached without `allowLocalBinding`, and what else on loopback the sandbox reaches. Files: `gateway/scripts/probe-proxy-reach.mjs` (new). Test first: a fake MCP server that logs hits. Check: run the script. Done: choice recorded. This plan assumes (a). Depends: 10.1.
- [ ] **10.4** (S) MCP call timeout: a fake tool that answers after 1, 5, 30, 120 minutes. Record omp's behaviour, whether progress notifications reset it, and any omp setting. Files: `gateway/scripts/probe-omp-mcp-timeout.mjs` (new). Done: the held-call limit `H` is written into D-141. Depends: 10.3. Test first: the fake tool logs call start, cancel and end; expected cells "unknown". Check: `node gateway/scripts/probe-omp-mcp-timeout.mjs`.
- [ ] **10.5** (S) Does `--config` outrank a project `.omp/config.yml` and the home file that set `yolo` and `allow`? Also project extensions, hooks, custom tools and `.mcp.json`: are any loaded in ACP, and which env flags disable them (D-108 item 3)? Files: probe script of 10.2. Done: RESULTS; flags listed. Depends: 10.2. Test first: a project file that sets `yolo`; pass = a prompt still happens with the overlay. Check: `node gateway/scripts/probe-omp-approvals.mjs`.
- [ ] **10.6** (S) Can the sandboxed agent alter the overlay, `mcp-secrets.json` or `gateway.db`? Files: `gateway/internal/server/runner_srt_test.go` (live case under `ACPCODE_TEST_SRT`). Test first: `TestSRTOverlayReadOnly`. Check: `(cd gateway && ACPCODE_TEST_SRT=<srt path> go test ./internal/server -run TestSRTOverlayReadOnly)`. Done: read passes, write and secret read fail. Depends: 10.3.
- [ ] **10.7** (S) With built-ins off: do MCP tools still work, what exact tool names appear, are subagents and `task` absent, does `session/set_model` work, does a `deny` tool stay listed? Files: probe script of 10.2. Done: exact runner command lines for `assistant` and `assistant-shell` in RESULTS. Depends: 10.2. Test first: the expected tool list (proxy tools only). Check: `node gateway/scripts/probe-omp-approvals.mjs`.
- [!] **10.8** (S) Owner names the mail, calendar and task MCP servers and signs in on the Mac. Record each `tools/list` and one read result shape (test account, no real content in the repo). Needed for 10.17 and 13.1. Depends: none. Done: shapes recorded in RESULTS with sample values only. Files: `docs/RESULTS.md`. Test first: none (discovery). Check: the servers appear in `acpcode-gateway --config <file> mcp-server list`.
- [ ] **10.9** (M) Config block `productivity` (4.5) and two-runner example. Files: `gateway/internal/config/productivity.go` (new), `config.go`, `gateway/config.mac.example.json`, `deploy/omp-config/`. Test first: `TestProductivityConfig*` (each refusal in 4.5). Check: `GO config TestProductivity`. Done: `--dry-run` prints the block; absent block changes nothing. Depends: 10.0, 10.3, 10.7.
- [ ] **10.10** (M) Schema v13 and workspace project (`kind`), created at start inside its root; `projects/list` returns `kind`. Files: `store/store.go`, `store/productivity.go` (new), `server/projects.go`, `server/workspace.go` (new). Test first: `TestMigrateV13`, `TestWorkspaceCreatedOnce`. Check: `GO store TestMigrateV13`, `WIRE productivity-workspace`. Done: an old database migrates; restart makes no second project. Depends: 10.9. Closes T-49.
- [ ] **10.11** (M) MCP client over http and stdio (stdlib): `initialize`, `tools/list`, `tools/call`, timeouts, size caps. Stdio servers start under their own `srt` settings (no project access, own HOME, entry `allowedDomains`), with secrets in env only. An entry with `sandbox: "none"` starts without `srt`, and only when its command and script lie outside every project root and the workspace (D-147); add `TestUnsandboxedServerPath`. Files: `gateway/internal/mcpclient/` (new), `server/mcp_upstream.go` (new), `mcpservers/mcpservers.go` (`allowedDomains`, `signInHelp`). Test first: `TestClientListCall`, `TestStdioSandboxSettings`, a fake server fixture `gateway/test/fixtures/fake-mcp.mjs`. Check: `GO mcpclient Test`. Done: oversize and hung servers fail with a fixed error; no secret in argv or log. Depends: 10.10. Closes T-50.
- [ ] **10.12** (L) Proxy, read path only: loopback listener, per-session token, `tools/list` returns only reviewed Runs tools of class `read`, `tools/call` of anything else is refused, names `<server>_<tool>` kept so `mcp__gw_<...>` is at most 64 characters, call cap, audit (names only). Files: `server/proxy.go`, `server/proxy_tokens.go` (new), `server/server.go` (listen), `server/mcp_servers.go` (`mcpForRequest`: in the workspace the list is the proxy entry only; phone entries `-32602`), `server/supervisor.go` (kept list and reload use it). Test first: wire `proxy.test.mjs`: no token, wrong token, Off and Asks not listed, call of unlisted refused, phone `mcpServers` refused, upstream URL and secrets never reach the fake agent, token dies with the session. Check: `WIRE proxy`. Done: tests pass; with no `productivity` block no port opens. Depends: 10.11. Closes T-51, T-52, T-53. Also depends: 10.13.
- [ ] **10.13** (M) Catalogue and rule CLI: `mcp-server sync`, `tool-rule list|set`; new rows `off`; changed `schema_hash` acts as `off`. Files: `gateway/internal/toolrules/` (new, pure), `store/productivity.go`, `cmd/acpcode-gateway/main.go`. Test first: `TestNewToolIsOff`, `TestChangedToolIsOff`. Check: `GO toolrules Test`. Done: a renamed or altered tool is not listed. Depends: 10.10. Closes T-54. Parallel with 10.11.
- [ ] **10.14** (M) Refuse the risky paths in the workspace: `autoApproves` returns false; both `setAutoApprove` methods refuse; connector `Projects`, `Sessions`, `Facts`, `StartPrompt` hide it (an `AllProjects` grant includes every project today, `connector/grants.go` `Scope.Allows`); intent tokens refused; Bob and Claude runners refused in the workspace. Files: `server/autoapprove.go`, `connector_tools.go`, `sessions_create.go`, `agents.go`, `scope.go`. Test first: `workspace-guard.test.mjs`. Check: `WIRE workspace-guard`. Done: each path refused and audited. Depends: 10.10. Closes T-55.
- [ ] **10.15** (S) Overlay and runner: write `omp-overlay.yml` at agent start (`approvalMode: always-ask`, proxy tools `allow`, built-ins denied), add it to the srt read list only. Files: `server/overlay.go` (new), `server/runner_srt.go`. Test first: `TestOverlayContent`, `TestOverlayNotWritable`. Check: `GO server TestOverlay`. Done: matches 10.5 to 10.7 results. Depends: 10.12, 10.13. Closes T-56.
- [ ] **10.16** (M) Scheduler and runs: pure `schedule` package (days, times, IANA zone, DST, catch-up), 30 s wall-clock poll, unique slot insert before start, no overlap, no retry after start, run time limit, run state from `turn_ended`. Routine defined by `acpcode-gateway routine put` (files plus schedule). Files: `gateway/internal/schedule/` (new), `server/scheduler.go`, `server/routine_runs.go` (new), `cmd/acpcode-gateway/main.go`. Test first: `TestNextSlotDST` (spring gap runs at the first existing instant; autumn repeat runs once), `TestCatchUpOne`, `TestSlotUnique`, `TestSimScheduler` under `testing/synctest`. Check: `GO schedule Test`, `GO server 'TestSimScheduler|TestRoutine'`, `go test -race ./internal/server -run TestSim`. Done: two gateways' worth of ticks give one row per slot. Depends: 10.12. Closes T-57, T-58, T-59.
- [ ] **10.17** (S) Live slice on the Mac: one morning routine, all write tools Off. Files: `docs/RESULTS.md`, `docs/MAC-SETUP.md`. Test first: the pass list (run at the slot; reads happen; no upstream write call in the server log; session visible on phone). Check: manual, recorded. Done: 3 weekday runs recorded. Depends: 10.8, 10.15, 10.16. Closes T-60.

Parallel in Phase 10: {10.2 to 10.7 probes} then {10.11}, {10.13}, {10.14}, `schedule` package of 10.16. 10.10 owns `store.go`; 10.12 and 10.15 both touch `server/` wiring, so run them in order.

### Phase 11: tools, rules, sandboxed session, areas

- [ ] **11.1** (M) `mcp/rules/list|get|set`, `productivity/info`, health check per server, `changed` notification, rule change stops idle workspace agents. Files: `server/rules.go`, `server/productivity.go` (new), `server/projects.go` (dispatch). Test first: `rules.test.mjs` (`stale_revision`, `send_cannot_run`, counts, offline). Check: `WIRE rules`. Depends: 10.13. Closes T-61. Done: counts, revision and state are correct in the wire test.
- [ ] **11.2** (M) Client types and calls. Files: `ACPClient/.../GatewayToolRules.swift`, `GatewayProductivity.swift`, `GatewayModels.swift` (`kind`). Test first: `GatewayToolRulesTests`. Check: `PKG GatewayToolRules`. Depends: section 5 approved. Parallel with 11.1. Done: every section 5 rules and info result decodes; unknown fields are ignored.
- [ ] **11.3** (M) Area model, switch, other-area bar, Code filtering (6.14). Files: `Fork/Productivity/AreaModel.swift`, `AreaSwitch.swift`, `OtherAreaBar.swift`, `ContentView.swift`, `Fork/Sidebar/*`. Test first: `AreaModelTests`. Check: `APP AreaModelTests`. Done: without the extension the drawer is unchanged. Depends: 11.2. Closes T-62.
- [ ] **11.4** (S) Productivity sidebar with Recent (6.15). Files: `ProductivitySidebar.swift`, `ContentView.swift`. Test first: `ProductivitySidebarTests`. Check: `APP ProductivitySidebarTests`. Depends: 11.3. Done: counts and Recent come from the gateway; a row opens and closes the drawer.
- [ ] **11.5** (S) Accent token and pills. Files: `Fork/Design/ForkTokenTable.swift`, `ForkColor.swift`. Test first: contrast cases in `DesignTokensTests`. Check: `APP DesignTokensTests`. Parallel with 11.1 to 11.4. Depends: none. Done: 4.5:1 text and 3:1 glyph contrast in all four appearances.
- [ ] **11.6** (M) Tools and Tool rules screens (6.6, 6.7). Files: `ToolsView.swift`, `ToolsModel.swift`, `ToolRulesView.swift`, `ToolRulesModel.swift`, `BiometricGate.swift`, `SettingsMCPSection.swift`. Test first: `ToolRulesModelTests`. Check: `APP ToolRulesModelTests`. Depends: 11.2, 11.5. Closes T-63. Done: rules load, save only after the gate, and reload after `stale_revision`.
- [ ] **11.7** (M) New sandboxed session (6.8). Files: `NewAssistantSessionView.swift`. Test first: `NewAssistantSessionTests`. Check: `APP NewAssistantSessionTests`. Depends: 11.6. Done: a session starts with the chosen servers and runner.

Face ID on a device is BLOCKED until a device run (as PLAN 6B.3). [!]

### Phase 12: Asks, held calls and proposals

- [ ] **12.1** (M) Schema v14 and proposal state machine (pure). Files: `gateway/internal/proposals/` (new), `store/proposals.go`, `store/store.go`. Test first: `TestTransitions` (every illegal one refused), `TestMigrateV14`. Check: `GO proposals Test`. Depends: 10.10. Done: every transition not in 4.2 is refused; a v13 database migrates.
- [ ] **12.2** (L) Held calls: `permission` gets a resolver function so an approval can come from the proxy; options `allow_once`, `reject_once`; timeout = min(`approvalTimeoutSeconds`, `H`); cancel, stop and exit refuse; approval push body uses the tool title only. Files: `server/approvals.go`, `server/proxy_hold.go` (new), `server/stop.go`. Test first: `held.test.mjs` (approve runs once; reject, timeout, cancel, stop, agent exit run nothing; auto-approve on the project has no effect). Check: `WIRE held`, `WIRE approvals`. Done: old approval tests unchanged. Depends: 10.4, 10.12, 12.1. Closes T-64, T-65.
- [ ] **12.3** (M) Queued proposals and `gateway_note`: run tokens store Asks calls; group, caps, expiry sweep (also at start and wake); note checks `itemId` against ids returned in this run. Files: `server/proxy_queue.go` (new), `server/scheduler.go`. Test first: `queue.test.mjs`. Check: `WIRE queue`. Depends: 12.1. Closes T-66. Done: an Asks call in a run makes a pending row and no upstream call.
- [ ] **12.4** (M) Executor and `proposals/list|get|approve|discard|edit`: hash match, rule re-check at execution (Off refuses), single claim, `executing` before the call, `unknown` after restart, no retry, edited args validated against the schema. Files: `server/proposals.go`, `server/executor.go` (new). Test first: `proposals.test.mjs` plus `TestSimExecutorCrash` (kill between call and record). Check: `WIRE proposals`, `GO server TestSimExecutor`. Done: fake server log shows at most one call per proposal in every case. Depends: 12.3. Closes T-67, T-68, T-69.
- [ ] **12.5** (S) Rehearsal mode in the proxy: any non-`read` call is recorded, not run. Files: `server/proxy_queue.go`, `executor.go`. Test first: `TestRehearsalNeverExecutes`. Check: `WIRE rehearsal`. Depends: 12.3, 12.4. Closes T-70. Done: the fake server log has no write call after a rehearsal.
- [ ] **12.6** (S) Push events `actions_waiting`, `run_failed`; no content. Files: `push/payload.go`, `server/push_deliver.go`. Test first: payload tests (size, no free text). Check: `GO push Test`. Depends: 12.3. Closes T-71. Done: both events meet NFR-21 and nothing else changes in the old payloads.
- [ ] **12.7** (M) Client types and `ProposalReviewView` (6.3), including held calls. Files: `GatewayProposals.swift`, `ProposalReview*.swift`, `ProposalArgumentsView.swift`, `ProposalEditView.swift`. Test first: `ProposalReviewModelTests`. Check: `APP ProposalReviewModelTests`. Depends: 12.4. Closes T-72. Done: every argument shows and the sent hash equals the shown one.
- [ ] **12.8** (S) No Lock Screen answer and no inline answer for workspace approvals: the Live Activity shows them without Allow and Deny; the keyboard rule does not answer them. Files: `Fork/LiveApproval/ApprovalActivityStateMapper.swift`, `ApprovalLiveActivityCoordinator.swift`, `Fork/Push/AppViewModel+Push.swift` (a `today` push opens Today; it only navigates, D-041), `Fork/DeepLink.swift`. Test first: cases in `ApprovalActivityStateMapperTests`, `DeepLinkAndPushTests`. Check: `APP ApprovalActivityStateMapperTests`. Depends: 12.2. Closes T-73. Done: no answer control exists for a workspace approval outside the app screen.

Parallel: 12.1, 11.x app work. 12.2 and 12.3 both change `proxy.go`: run in order.

### Phase 13: Today, Upcoming, Tasks

- [!] **13.1** (M) Mappings for the chosen servers, `mapping put`, normaliser. Files: `gateway/internal/mapping/` (new), `cmd/acpcode-gateway/main.go`. Test first: `TestMapping*` with fixtures shaped like 10.8's results with sample data. Check: `GO mapping Test`. Depends: 10.8. Closes T-74. Done: the three record kinds normalise from the fixtures.
- [ ] **13.2** (M) Schema v15, refresher (every `refreshSeconds`, after wake, on demand), source errors. Files: `store/items.go`, `server/refresh.go`. Test first: `refresh.test.mjs` (one server down leaves others fresh; only `read`+`runs` tools called). Check: `WIRE refresh`. Depends: 13.1. Done: cache rows and source errors are right after a refresh.
- [ ] **13.3** (M) `productivity/today|upcoming|tasks|source` and flags. Files: `gateway/internal/agenda/` (new), `server/productivity.go`. Test first: `TestFlags*`, `TestGroupTasks*`, `agenda.test.mjs`. Check: `GO agenda Test`, `WIRE agenda`. Depends: 13.2, 12.3. Closes T-75. Done: the three reads return the section 5 shapes from the cache.
- [ ] **13.4** (S) `productivity/act` and `plan`. Files: `server/act.go`. Test first: `act.test.mjs`. Check: `WIRE act`. Depends: 13.2. Closes T-76. Done: one upstream call per tap; Off is refused.
- [ ] **13.5** (M) Client types and Today (6.1). Files: `GatewayProductivity.swift`, `Today*.swift`, `ProductivityComposer.swift`. Test first: `TodayModelTests`. Check: `APP TodayModelTests`. Depends: 13.3, 12.7. Done: all 6.1 states render in unit tests.
- [ ] **13.6** (M) Upcoming (6.2). Files: `UpcomingView.swift`, `DayStrip.swift`, `UpcomingModel.swift`. Test first: `UpcomingModelTests`. Check: `APP UpcomingModelTests`. Depends: 13.5. Done: all 6.2 states render; tentative items are marked.
- [ ] **13.7** (S) Tasks (6.5). Files: `TasksView.swift`, `TasksModel.swift`. Test first: `TasksModelTests`. Check: `APP TasksModelTests`. Depends: 13.4, 13.5. Parallel with 13.6. Done: groups match 6.5; add and done work and queue offline.
- [ ] **13.8** (M) Offline cache, asleep screen, task queue (6.4). Files: `ProductivityCache.swift`, `OfflineBanner.swift`, `PendingTaskQueue.swift`. Test first: `ProductivityCacheTests`. Check: `APP ProductivityCacheTests`. Depends: 13.5. Closes T-77. Done: cache is protected and aged; no approval is possible offline.
- [ ] **13.9** (S, optional) Phone calendar while offline (EventKit, read only, asks permission; `NSCalendarsFullAccessUsageDescription` in `ACPCode/Info.plist`, verify the key for the deployment target). Test first: provider protocol fake. Check: `APP PhoneCalendarTests`. [!] owner decides (Q-9). Depends: 13.8. Files: `Fork/Productivity/PhoneCalendarProvider.swift`, `Info.plist`. Done: the section shows only with permission.

### Phase 14: routines and builder in the app

- [ ] **14.1** (M) `routines/list|get|save|setEnabled|runNow|run|delete|templates`, versions on disk, narrowing only, edit pauses. Files: `gateway/internal/routines/` (new), `server/routines.go`. Test first: `routines.test.mjs`. Check: `WIRE routines`. Depends: 10.16, 12.5. Closes T-78, T-79. Done: an edit pauses; narrowing cannot widen; delete removes versions.
- [ ] **14.2** (M) `routines/draft` with `gateway_draft_routine`. Files: `server/routine_draft.go`. Test first: `draft.test.mjs` (invalid, oversize, rules in output ignored; session source excludes tool results). Check: `WIRE draft`. Depends: 14.1. Closes T-80. Done: a valid draft is saved disabled; invalid output saves nothing.
- [ ] **14.3** (S) Client types. Files: `GatewayRoutines.swift`. Test first: `GatewayRoutinesTests`. Check: `PKG GatewayRoutines`. Parallel with 14.1. Depends: section 5 approved. Done: every routine result decodes.
- [ ] **14.4** (M) Routines screen (6.13). Files: `RoutinesView.swift`, `RoutinesModel.swift`, `RunMarks.swift`. Test first: `RoutinesModelTests`. Check: `APP RoutinesModelTests`. Depends: 14.3. Done: all 6.13 states and mark labels are tested.
- [ ] **14.5** (M) Describe and review (6.9, 6.10). Files: `RoutineBuilder*.swift`, `RoutineReviewView.swift`, `RoutineScheduleEditor.swift`, `RoutineToolsNarrowingView.swift`. Test first: `RoutineReviewModelTests`. Check: `APP RoutineReviewModelTests`. Depends: 14.3, 14.2. Done: a description becomes a reviewable routine and a rehearsal starts.
- [ ] **14.6** (S) Rehearsal (6.11). Files: `RehearsalView.swift`. Test first: `RehearsalModelTests`. Check: `APP RehearsalModelTests`. Depends: 14.5. Done: "Turn on" is offered only after a `done` rehearsal of the current version.
- [ ] **14.7** (M) Files and versions (6.12). Files: `RoutineFilesView.swift`, `RoutineFileEditor.swift`. Test first: `RoutineFilesModelTests`. Check: `APP RoutineFilesModelTests`. Depends: 14.4. Parallel with 14.5. Done: a save makes version n+1 and shows the routine paused.

### Phase 15: iPad, hardening, release

- [ ] **15.1** (L) Regular-width split shell for Productivity. Files: `ProductivitySplitView.swift`, `ContentView.swift`. Test first: `ProductivitySplitTests`. Check: `APP ProductivitySplitTests`. Depends: 13.5; coordinate with PLAN 7.2 and 7.3. Done: at regular width the sidebar and content show; compact width is unchanged.
- [ ] **15.2** (M) iPad Today (6.16). Files: `DayTimeline.swift`, `ApprovalCardExpanded.swift`. Test first: `DayTimelineLayoutTests`. Check: `APP DayTimelineLayoutTests`. Depends: 15.1. Done: overlap and proposed blocks lay out; approve needs all arguments visible.
- [ ] **15.3** (S) iPad Upcoming (6.17). Files: `UpcomingColumnsView.swift`. Test first: `UpcomingColumnsTests`. Check: `APP UpcomingColumnsTests`. Depends: 15.1, 13.6. Done: 3 to 7 columns by width.
- [ ] **15.4** (S) iPad Routines (6.18). Files: `RoutineWeekGrid.swift`, `RunDetailView.swift`. Test first: `RoutineWeekGridTests`. Check: `APP RoutineWeekGridTests`. Depends: 15.1, 14.4. Done: the grid and run detail match 6.18.
- [ ] **15.5** (S) Retention sweep: proposals and their arguments after `proposalRetentionDays`; routine run sessions after 30 days; items on server removal. Files: `server/retention.go`. Test first: `TestRetention`. Check: `GO server TestRetention`. Closes T-81. Depends: 12.4, 13.2. Done: rows older than the limits are gone.
- [ ] **15.6** (M) Injection test with the chosen model: hostile mail asks to forward and delete; record what it tried. Files: `gateway/scripts/probe-injection.mjs`. Test first: pass = 0 upstream write calls without approval (model behaviour is recorded, not judged). Check: run; RESULTS. Depends: 12.4. Closes T-82. [!] local model. Done: the result is in RESULTS with 0 unapproved writes, or a FAIL with a decision.
- [ ] **15.7** (M) Accessibility pass on all 18 screens (VoiceOver, largest text, Increase Contrast, Reduce Motion). Files: views only. Test first: the checklist in RESULTS. Check: simulator run, recorded. Depends: 15.2 to 15.4. Done: every screen has a recorded result.
- [ ] **15.8** (S) Docs: ARCHITECTURE section for the area, MAC-SETUP (servers, mappings, `pmset` advice), PUSH-TESTING events. Check: `node scripts/check-docs.mjs`. Depends: 14.7. Files: `docs/ARCHITECTURE.md`, `docs/MAC-SETUP.md`, `docs/PUSH-TESTING.md`. Test first: the cross-check fails on a missing ID. Done: the script passes.
- [!] **15.9** (M) Device run on iPhone and iPad with real sign-ins: push, Face ID, asleep and wake. Record. Owner and hardware. Closes T-83. Depends: 15.1 to 15.8. Files: `docs/RESULTS.md`. Test first: the checklist. Check: manual, on devices. Done: each line has a result.

Parallel: 15.2, 15.3, 15.4, 15.5 touch different files. `ContentView.swift` (2,087 lines) is changed by 11.3, 11.4, 15.1: never in parallel.

## 8. Requirements, tests and trace

To add to SPEC section 4 and 7. The last current ids are FR-51, NFR-15, T-48.

### 8.1 Functional

| ID | Requirement | Priority | Phase |
| --- | --- | --- | --- |
| FR-52 | The gateway has at most one productivity workspace project, runs only the configured `omp` runners in it, and only under `srt`. | Must | 10 |
| FR-53 | A workspace session receives one MCP server, the gateway proxy. Server URLs, commands and secrets never reach the agent or the phone. Phone MCP entries are refused there. | Must | 10 |
| FR-54 | The proxy requires a per-session token and listens on loopback only. | Must | 10 |
| FR-55 | Each tool is Runs, Asks or Off. A new or changed tool is Off. Off tools are not listed and a call to one is refused. | Must | 10 |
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

### 8.2 Non-functional

| ID | Requirement |
| --- | --- |
| NFR-16 | A due routine starts within 60 s of its slot when the Mac is awake and an agent slot is free. |
| NFR-17 | `today` and `upcoming` answer from the cache within 500 ms p95 on loopback with 500 items. |
| NFR-18 | The proxy adds at most 20 ms p95 to a Runs call. |
| NFR-19 | A run is stopped at 600 s, 15 actions or 200 tool calls by default. A tool result over 1 MiB is cut and marked. |
| NFR-20 | A proposal expires after 43,200 s by default. Its arguments are deleted 7 days after it closes. |
| NFR-21 | A proposal or run push holds no subject, address, routine name or content, at most 256 bytes. |

### 8.3 Tests

| ID | Test | Pass criterion | Covers |
| --- | --- | --- | --- |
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

NFR-18 is measured in task 10.12's wire test (add a timing case to `proxy.test.mjs`).

### 8.4 Trace

| Requirement | Tasks | Tests |
| --- | --- | --- |
| FR-52 | 10.9, 10.10, 10.14 | T-49, T-55 |
| FR-53 | 10.11, 10.12, 10.15 | T-50, T-51, T-56 |
| FR-54 | 10.12 | T-52 |
| FR-55 | 10.12, 10.13, 11.1, 11.6 | T-53, T-54, T-61, T-63, T-82 |
| FR-56 | 12.2, 12.8 | T-64, T-65, T-73 |
| FR-57 | 12.3, 12.4, 12.7 | T-66 to T-69, T-72 |
| FR-58 | 12.5 | T-70 |
| FR-59 | 10.14 | T-55 |
| FR-60 | 14.1 | T-78 |
| FR-61 | 10.16, 10.17, 15.9 | T-57 to T-60, T-83 |
| FR-62 | 14.1, 14.7 | T-79 |
| FR-63 | 13.1 to 13.4 | T-74 to T-76 |
| FR-64 | 11.3, 11.4 | T-62 |
| FR-65 | 13.8 | T-77 |
| FR-66 | 14.2, 14.5 | T-80 |
| NFR-16 | 10.16 | T-60 |
| NFR-17 | 13.3 | T-75 |
| NFR-18 | 10.12 | timing case in `proxy.test.mjs` |
| NFR-19 | 10.11, 10.16 | T-50 |
| NFR-20 | 12.3, 15.5 | T-81 |
| NFR-21 | 12.6 | T-71 |

## 9. Proposed decisions (ready to paste)

The next free number is D-138. All are **proposed, needs owner approval**.

## D-138 A productivity area with one workspace project, omp under srt only
- **Status:** proposed, needs owner approval.
- **Decision:** The gateway gets an optional `productivity` config block. It makes one project of kind `productivity` (the workspace). Only the two configured `omp` runners (without and with shell) run there, only under `runner.kind: "srt"` with `allowLocalBinding: true`. Bob, Claude Code and container runners are not supported there. Phone MCP entries are refused there.
- **Reason:** The proxy is on loopback (FR-2); containers cannot reach it (RESULTS, MCP on the Apple runner). The sandbox and omp config are per process (D-125). Bob and Claude Code would ask a second time.
- **Amends:** D-084 and D-086 (phone MCP entries) inside the workspace only. Implements D-108 item 2 there.

## D-139 A gateway MCP proxy holds the credentials and enforces tool rules
- **Status:** proposed, needs owner approval.
- **Decision:** A workspace session gets one MCP server: a proxy in the gateway on its own loopback port, with a per-session token kept in memory. The proxy connects to the servers of the D-107 list. The agent never gets their URL, command or secrets. Standard library only.
- **Reason:** Enforcement in omp's config can be changed by files the agent can write. Enforcement in the gateway cannot.
- **Supersedes:** Phase 6 owner decision 3 (2026-11-07: per-tool toggles deferred, PLAN 6.3, FR-42 "Could"). Reopens FR-42 for the workspace. Amends D-107 (entries are not sent to the agent there).

## D-140 Runs, Asks and Off; Runs is the owner's standing approval
- **Status:** proposed, needs owner approval.
- **Decision:** Each tool has a class (`read`, `change`, `send`) and a rule. Rules are stored in the gateway and set in the app (Face ID in the app) or by CLI. New or changed tools are Off. A `send` tool cannot be Runs. A Runs call is forwarded with no prompt. A routine may only narrow. omp's `always-ask` overlay is a second layer and allows proxy tools so a person is not asked twice.
- **Reason:** The owner wants reads to run unattended. Writing the rule down once is a standing approval, so it is recorded as one.
- **Amends:** D-009 and the CLAUDE.md rule "The gateway must never approve a tool call": a second named exception beside D-089 and D-124. D-089 (`alwaysAllow`) does not apply in the workspace.

## D-141 Asks: held calls in sessions, stored proposals in runs, at-most-once execution
- **Status:** proposed, needs owner approval.
- **Decision:** A live Asks call is held up to `H` (probe 10.4) in the existing approvals queue, options `allow_once` and `reject_once`. A run's Asks call is a stored proposal. Approval names the arguments' hash. The gateway executes it once, unchanged, marks `executing` before the call, never retries, and shows `unknown` after a crash. A rehearsal records every non-`read` call and can never execute. New simulation invariants: at most one upstream call per proposal; none without an approval of the same hash. This adds to the D-133 invariant list.
- **Amends:** D-031 (an approval may come from the gateway's proxy), D-133.

## D-142 No shortcut reaches the workspace
- **Status:** proposed, needs owner approval.
- **Decision:** In the workspace, project and session auto-approve are off and cannot be set; connector grants do not list or reach it, including `AllProjects` grants; intent tokens are refused; the Live Activity and keyboard offer no answer for its approvals.
- **Amends:** D-124, D-128, D-095, D-096, and the Live Activity answer behaviour for these approvals.

## D-143 The gateway owns routine schedules
- **Status:** proposed, needs owner approval.
- **Decision:** A 30 s wall-clock poll; IANA time zone; `UNIQUE(routine, slot)` written before a run starts; no overlap; no automatic retry once a run has started; at most one catch-up per routine, within 12 h; older slots are `missed`; a skipped local time runs at the next existing instant; a repeated one runs once. The gateway does not wake the Mac.
- **Reason:** Go timers do not advance while a Mac sleeps in a way that can be relied on (verify); a wall-clock poll does not depend on it.

## D-144 Routine definitions are versioned files in the state folder, sent as prompt text
- **Status:** proposed, needs owner approval.
- **Decision:** `agent.md` and `SKILL.md` live under `<stateDir>/routines/<id>/v<n>/`. Each run sends their text in its first prompt. They are not written into the project and are not read as omp's own agent files. An edit makes a new version and pauses the routine until rehearsed. They hold no permissions.
- **Reason:** The agent can write the project and home; it cannot read or write the state folder.
- **Relates:** D-087 (project skills) is unchanged.

## D-145 Facts come from direct mapped reads; judgement comes from runs
- **Status:** proposed, needs owner approval.
- **Decision:** Both sources, with a line between them. The gateway calls `read` and `runs` tools itself through owner-written per-server mappings and normalises events, tasks and messages. Clash, early, grouping and free time are computed from those. A run adds notes and proposals through `gateway_note`; they are shown as the assistant's.
- **Reason:** A structured result written by a model would be stale between runs, could be steered by mail text, costs minutes per refresh on a local model, and could invent an event. Direct reads alone cannot say "needs a call time by noon". Cost: one mapping per server, and a server that returns prose cannot feed Today.

## D-146 omp is pinned to 19.x with an overlay the agent cannot write
- **Status:** proposed, needs owner approval.
- **Decision:** Upgrade from 18.2.3 to a pinned 19.x. Rely on its approvals only after the matrix probe is recorded. The gateway writes the `--config` overlay outside the agent's write paths. Built-ins are off in the `assistant` runner.
- **Relates:** closes D-108 item 5 when task 10.2 is recorded. D-108's acceptance of ungated writes stays for Code and does not apply to the workspace.

## D-147 Stdio MCP servers are children of the gateway, sandboxed unless the owner marks one `none`
- **Status:** proposed, needs owner approval.
- **Decision:** A stdio server from the D-107 list is started by the gateway under its own `srt` settings: its own HOME, no project or state access, its own `allowedDomains`, secrets in the environment only.
- **Exception (owner, 2026-12-23):** an entry may be marked `sandbox: "none"` with the admin CLI, for servers that drive Mac apps with AppleScript. It then runs as the gateway user with no sandbox, with macOS Automation consent. The default stays `srt`. No socket method can set or change it. The gateway refuses to start such a server when its command, script or folder is inside a project root or the workspace, so a sandboxed agent cannot change code that runs outside the sandbox. Accepted risk: a flaw in such a server has the gateway user's full access.
- **Amends:** the CLAUDE.md rule "Run git and Bob in the project container, never in the gateway process" (these are child processes of the gateway, not in-process), and D-086 part 1 (stdio runs in the project sandbox) for the workspace.

## D-148 What is kept, and for how long
- **Status:** proposed, needs owner approval.
- **Decision:** Proposal arguments and quoted text: 7 days after close. Routine run sessions: 30 days. Cached items: replaced on each refresh, deleted with the server. Phone cache: 7 days, data-protected, not backed up. Audit holds names, ids and counts only.

## D-149 Pushes for proposals and runs carry no content
- **Status:** proposed, needs owner approval.
- **Decision:** "N actions need approval" and "Routine didn't run". No subject, address or routine name. Held-call approval pushes in the workspace use the tool's title only.
- **Amends:** D-111 for workspace approvals.

## 10. Security

Mail, calendar and task content is untrusted. Assume the default local model follows injected instructions. Safety must not depend on the model.

| Threat | Control | Test | Residual risk |
| --- | --- | --- | --- |
| Injected mail says "forward this thread" | Forward is Off (not listed) or Asks (needs approval of exact arguments) | T-53, T-82 | The owner approves a bad draft. A Runs read can feed a later proposal with private text |
| Data sent out through an argument of a `read` tool (a search query to a remote server) | Runs only for tools the owner classed `read`; `send` cannot be Runs | T-61 | A "read" tool with a remote side can carry data. Review the class per tool |
| Data sent out by network | srt `allowedDomains` holds no mail or web host for the agent; no shell or fetch tool | 10.3, T-56 | C-2: loopback services are reachable if a tool can open connections. With the shell runner the agent can call any loopback service and any allowed host |
| Agent reads credentials | Secrets only in `mcp-secrets.json` in the read-denied state folder; stdio servers have their own sandbox | T-56, T-50 | Same user, same kernel (D-122). A Seatbelt escape reads everything. A server marked `sandbox: "none"` can read them too |
| Agent changes its own rules | Rules live in the gateway; overlay not writable | T-56, T-53 | omp may load repo or home config that runs code (10.5). The code stays inside the sandbox |
| Another local program calls the proxy | Loopback, per-session 256-bit token, constant-time compare, token dies with the session | T-52 | The token is in the agent's process memory |
| Rehearsal changes data | Non-`read` calls never reach the server | T-70 | A tool wrongly classed `read` |
| Approved text differs from shown text | `argsHash` | T-67, T-68 | Server-side defaults (signature, extra recipients) are not visible |
| Double execution | Single claim, `executing` mark, no retry | T-67, T-69 | `unknown` outcomes need a manual check |
| Server changes a tool after review | `reviewed_hash` | T-54 | A server can change behaviour without changing its description |
| Tool descriptions carry instructions | Titles and descriptions are shown to the model; rules still apply | T-82 | Model steered toward allowed actions |
| Stale approval (the event moved since) | Expiry; the screen shows when it was drafted | T-67 | The gateway does not re-read the target before writing |
| Lock Screen or lost phone | No content in pushes; no Lock Screen answer; Face ID in app for rule changes | T-71, T-73 | Face ID is an app control: a stolen token can approve and change rules |
| Connector or auto-approve widens access | Excluded | T-55 | |
| Runaway run | Time, action and call caps; one run at a time | T-59, NFR-19 | |
| Mail text kept too long | D-148 | T-81 | The session event log and omp's own session files hold tool results until the session is deleted |

## 11. Open questions for the owner

| ID | Question | Recommended answer |
| --- | --- | --- |
| Q-1 | May a sending or deleting tool ever be Runs? | No. The gateway refuses it. |
| Q-2 | Which mail, calendar and task MCP servers? | Ones that run on the Mac or are your provider's own, return structured results, and have separate tools for draft, send and delete. Start with one test account. No server is recommended by name: none was tested. |
| Q-3 | Where do stdio servers run? | Under `srt`, one sandbox per server (D-147), except AppleScript servers, which run outside it (Q-13, answered). |
| Q-4 | How long are proposals and cached mail text kept? | Proposals expire in 12 h; arguments deleted 7 days after close; phone cache 7 days; run sessions 30 days. |
| Q-5 | Do proposal pushes show content on the Lock Screen? | No. |
| Q-6 | Should the rehearsal list Off tools as traps, so "Stopped" can show attempts? | No. Keep Off tools unlisted. |
| Q-7 | Should approving a `send` also need Face ID? | Yes for `send` tools, in the app. Not drawn; say yes or no before 12.7. |
| Q-8 | What wakes the Mac before 07:00? | A `pmset` repeat wake, set by you (verify the command on your macOS). Without it, runs happen on wake. |
| Q-9 | Build the phone-calendar offline section (EventKit)? | Not in version 1. |
| Q-10 | May Siri or Shortcuts start productivity sessions? | No in version 1. |
| Q-11 | Accept C-2 (loopback open) for version 1? | Yes, with the shell runner off by default, and give every loopback service a key. |
| Q-12 | Is the local model good enough to draft routines and replies? | Decide after 10.17. The mail-stays-on-the-Mac line is shown only for a local model. |

### Owner answers, 2026-12-23

| ID | Answer | What it changes |
| --- | --- | --- |
| Start | Probes first. Screens are built alongside with sample data. | Screens in `ACPCode/Fork/Productivity/` use a `ProductivityService` protocol; no gateway code yet. |
| Q-2 | The owner brings their own MCP servers: Mac implementations that use AppleScript. | New probe **10.3a** (before 10.11): can an AppleScript server run under `srt` (D-147)? It needs Apple Events and macOS Automation consent. Read in source: it cannot be contained. The owner chose to run these servers outside the sandbox (Q-13). |
| Q-1 | No. The owner removes send and delete tools from the servers, so they cannot be called. | The gateway still refuses Runs for `send` (kept as a second control). A tool that runs arbitrary AppleScript would defeat the removal; it must be removed or left Off. |

### Probe results, 2026-12-23 (details in `docs/RESULTS.md`)

| Finding | Change to the plan |
| --- | --- |
| omp 19 mounts MCP tools as bash commands by default, and they ran unprompted. | The overlay (10.15, D-146) sets `tools.commands: false` and `tools.xdev: false`. |
| A project per-tool `allow` beats an overlay that sets only the mode. | The overlay names every built-in it guards with `deny` or `prompt`. |
| `allowLocalBinding` is needed for the local model and opens every local port. | C-2 confirmed. `allowUnixSockets` blocks the other ports, but the model would need a socket route too (not tested). |
| AppleScript needs srt `allowAppleEvents`, which removes code isolation. | **Owner decision needed (Q-13)** before 10.11. |

**Q-13. Where do AppleScript servers run? Answered 2026-12-23: outside the sandbox** (D-147). The reasoning put to the owner: as ordinary programs started by the gateway, outside `srt`, with macOS Automation consent. Only the gateway can call them, so the proxy's Runs, Asks and Off rules still apply to the agent. The agent itself stays sandboxed. The cost: a flaw in the server has the gateway user's full access, so D-147 needs an exception. The other choice is to sandbox them with `allowAppleEvents`, which does not contain them.

## 12. Where the wireframes and the plan differ

| Screen | As drawn | Plan | Why |
| --- | --- | --- | --- |
| New session | "Network: the model and your tools only" | Says other programs on the Mac are reachable | C-2 |
| New session | Shell switch inside one sandbox | Selects a second runner | C-4 |
| New session | "Its own workspace only" | One workspace shared by all assistant sessions | One project |
| Rehearsal | "Stopped: forward a thread… mail.forward is set to Never" | Usually empty and hidden. An Off tool is not listed, so the model cannot normally call it, and the gateway cannot know a mail asked for it | Position 3 (Q-6) |
| Rehearsal, review | "Never" as a rule name | Rules are Runs, Asks, Off; "Never" is only the summary heading for Off | One vocabulary |
| Files | "Edit in Code" | "Edit", in-app editor | The app has no file editor in Code, and the files are outside every project |
| Review | To, Subject, body only | Also every other argument | Nothing hidden |
| Today | "Leave by 13:35"; Upcoming "Leave by 07:25" | Only if the server gives it | No travel-time source |
| Today, iPad | "Best before 11:00", "Both are free", "She needs a call time by noon" | Shown as the assistant's note, absent without one | Model text (D-145) |
| Upcoming | "Vendor call, Once you approve the reply" | Needs the run to attach a tentative time to the reply proposal | A mail reply creates no event |
| Upcoming phone | Wed 13: 2 events, no due task; strip "3" | Lists the due "Site plan to Ana" too, as the iPad does | Wireframes disagree |
| Upcoming phone | Sun 17 shows "1" (iPad shows only a routine) | Routines are not counted: no number | One counting rule |
| Builder review | "All 11 tools" | Computed count (the Tools screen numbers give 15 that are not Off) | Sample data conflict |
| Builder review | "browse the web" under Never | Fixed text: there is no web tool | |
| Composer | "Ask or add a task", one field | Return asks; a chip adds a task | The app cannot tell which you mean |
| Composer | Microphone button | Left out; use keyboard dictation | A speech feature was not asked for |
| Asleep | "didn't run at 07:00", "Nothing was sent" | "was due", "Nothing can be sent from here" | The phone cannot know |
| Asleep | "From this phone's calendar" | Optional (13.9) | Needs EventKit permission |
| Routines | "The mail sign-in expired" | Only for HTTP 401; else "Mail didn't answer" | No standard MCP error for it |
| Code drawer | No server chip or other connections | Both kept | D-113 |
| iPad | Sidebar layout | New split shell (15.1) | The app has only the drawer on iOS |
| All | Light appearance only | Dark and high contrast from tokens | D-103 |
