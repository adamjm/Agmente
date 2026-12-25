# Agent Builder: implementation plan

**Status:** taken as direction (D-159). Built: 17.1 in part, 18.1a, the gateway part of 18.4. See docs/PLAN.md. **Date:** 2026-12-24 (revision 4: the owner's second answers. Revision 3 was the last one reviewed). **Owner:** Adam Makarucha.
**Reads with:** [productivity-area-plan.md](productivity-area-plan.md) (sections 4, 5, 6.9 to 6.13) and [routine-model-draft.md](routine-model-draft.md). Server paths are under `gateway/internal/`.

## 1. Goal

A whole productivity use case is built from the app onto the host, then runs in a sandbox.

1. The owner starts from a template.
2. The owner picks the **build harness** and the **run harness**: oh-my-pi, Claude Code or Bob.
3. A predefined builder agent, with its skills, works out what the host needs: apps, installs, MCP servers, sandbox policy, tool rules.
4. The owner approves each build step in the app. The gateway carries it out on the host.
5. The gateway tests the agent in its sandbox.
6. The owner promotes it. It runs on a schedule, on demand or in a chat.
7. No step needs a gateway rebuild or restart.

**Reference case ("mail actions"), the acceptance test:** read the mail of the last 8 hours, summarise it, list the actions needed, and queue drafts or flags for approval. Tasks are queued only if a task server is also configured.

**Safety aim:** a prompt injection in mail cannot reach anything except the mail actions the owner allowed. The agent has no other network access and no other access to the Mac.

### 1.1 Owner answers, 2026-12-24

Second round:

| Question | Answer |
| --- | --- |
| Mail | Apple Mail, as an MCP tool set driven by AppleScript. The owner limits each tool; only view, draft and tag are allowed. The same applies to other tools. Irreversible actions are limited and need explicit approval |
| Builder | May write, build or download MCP tools and create skills. The owner reviews the code and the possible actions and approves before anything ships |
| Free command step | None |

First round:

| Question | Answer |
| --- | --- |
| Claude Code and Bob | Assume both can be configured to work; the owner has tested them separately. Not yet recorded in RESULTS, so task 17.2 records them |
| "Pull down" | Start from a template |
| Host changes | The app may configure and install on the host, with the owner approving the build steps |
| Final agent | Runs in a sandbox with limited access |

## 2. What exists and what is missing

| Area | Today | Gap |
| --- | --- | --- |
| Agent object | A routine: versioned files, rehearsal gate, pause on edit | No harness per routine (`store.Routine.Runner` is never set) |
| Builder | One hidden turn with one tool (D-151) | No conversation, skills or host setup |
| Harnesses | The workspace accepts only `omp acp` | Claude Code and Bob refused there (D-138) |
| Host changes | MCP servers added by CLI on the Mac only (D-107); runners and sandbox lists are in the config file | No app path; config is read at startup only (`SIGHUP` reloads revoked tokens only) |
| Sandbox | `srt` per runner; loopback is all or nothing (probe 10.3) | No per-agent policy; every local service is reachable |
| Mac apps | An AppleScript server runs outside `srt` (D-147, probe 10.3a) | No sandbox for it at all |
| Test and gate | Rehearsal on the no-shell omp runner; enable, scheduler and run compare version numbers | Wrong harness tested; nothing else invalidates a pass; "Run now" skips `Enabled` |

## 3. Design

### 3.1 Two planes

```mermaid
flowchart LR
  subgraph Build
    B[Builder agent, sandboxed] -->|proposes steps| Q[Step queue]
    P[Phone] -->|approves, signed| Q
    Q --> X[Gateway runs step on host]
  end
  subgraph Run
    A[Agent in its sandbox] -->|only allowed tools| PX[Gateway proxy]
    PX --> BR[Broker: MCP server, its own sandbox]
    BR --> M[Mail]
    A --> LLM[Model endpoint]
  end
```

- A **broker** for a Mac app is a tool set the builder writes or downloads and the owner approves (3.4).
- The **builder** proposes. It never changes the host itself: it has no shell and no network but its model.
- The **gateway** changes the host, only for a step the owner approved.
- The **agent** never touches Mail. It calls tools on the proxy. A **broker** (the MCP server for the app) is the only process that talks to Mail.

### 3.2 Build steps

A step is a typed record the owner reads in full before approving.

| Type | Does | The app shows |
| --- | --- | --- |
| `install` | Downloads a package at an exact version, or a git repository at a pinned commit from an allowed host. Runs under `srt`: writes only a staging folder, reaches only that source, install scripts off unless the step says so | Source, version, dependency list with hashes, any scripts |
| `build` | Compiles or installs dependencies with a named toolchain, under `srt`, no network, writes only the staging folder | Toolchain, inputs, resulting files |
| `write_files` | Writes server code, scripts or skills | Every line, and a diff for a change |
| `add_server` | Adds or changes an MCP server entry | Command, arguments, domains |
| `secret` | Stores a secret the owner types on the phone; write-only, as for git credentials (D-105) | Name and use, never the value back |
| `sandbox` | Sets the policy of an agent or a server | Domains, local ports, folders, apps it may control |
| `tool_rule` | Sets a tool's class and rule | The tool, its description, the rule. `send` is never Runs |
| `mapping` | Which tool gives events, tasks or messages (D-145) | The mapping |
| `manual` | Something only a person at the Mac can do | Instructions, then a check the gateway runs |
| `check` | Starts a server in its sandbox, lists tools, records them in the catalogue (today only the CLI does), reports refusals | Result |

Rules:

- **Approval.** Face ID, then a signature over the step's hash by a device key that the gateway verifies. The key is enrolled once, with a command on the Mac. Without this, anyone with the token could approve an install. The same signature is needed to loosen any tool rule or class, and to promote, on every method (today `mcp/rules/set` needs only the token).
- **At most once.** Steps use the proposal state machine (D-141): a changed step needs a new approval; after a crash the state is `unknown` and nothing is retried.
- **Refused always:** changing the gateway's config, binary, tokens, approval keys or audit log; turning on auto-approve; `sudo` or anything that needs an admin password (those are `manual`).
- **Only the builder** can propose steps. Test, run and chat agents have no such tool.
- **No free command step.** A shell command or an install script could rewrite the rules, the server list or the device key, so the refusals above could not hold. Anything else is a `manual` step the owner runs (Q-B3).
- Installed code goes in folders named by content hash, read-only, outside the project roots and the state folder (the launcher refuses commands inside the state folder). The hash is checked before every start.
- A server's HOME is empty at each start, so nothing it planted earlier loads.
- Step output is capped, shown to the owner, and given to the builder as untrusted text.

What this gives up: installed code is third-party code that the owner approved by name and version, not by reading it. The sandbox it runs in is what limits it. A `manual` step run by the owner has the owner's full access.

### 3.3 No rebuild, no restart

Everything a build creates is stored under the state folder and read when used: MCP servers (already, D-107), agents, sandbox policies, harness records, tool rules and mappings. Config only turns the builder on. The three harness adapters ship in the gateway; **a fourth kind of harness would need a rebuild**. Shipping this feature needs one build and restart.

The harness records hold each harness's command, model, secrets reference, domains and read paths. Today these are read from the config file at startup, so they move into the records; otherwise adding a harness or changing a model key would need a restart.

A harness is offered when the gateway's own probe has recorded every cell for the installed version. The probe is run from the app. Neither config nor a builder can mark a pass, and a new harness version needs a new probe.

| Cell | Pass |
| --- | --- |
| Built-ins off | No shell, file, web or subagent tool |
| Network | Only the model endpoint and the proxy are reachable |
| No second prompt | Proxy tools run without a harness prompt, set by config the agent cannot write |
| Config isolation | Agent-writable files cannot add tools, servers, hooks, allow rules or instruction files |
| Version and model | Readable and fixed |
| ACP surface | `fs/*` and `terminal/*` refused; sessions can be deleted |

The gateway never allows a permission request in a builder, test or run session: it is rejected and the turn fails. In a chat it goes to the phone.

### 3.4 The run sandbox

Each agent has its own policy, built from approved `sandbox` steps.

| Access | Agent | Broker |
| --- | --- | --- |
| Network out | Its model endpoint and the proxy | None for Apple Mail; only the mail host for an IMAP or API broker |
| Local ports | Those two, plus what the harness itself needs (below) | None |
| Files | An empty write-denied work folder and a HOME made fresh for each run | Its code (read-only) and a HOME empty at each start |
| Apple events | None | Its one app only |
| Secrets | Its model key | Its server secrets |

**What blocks which action.** `srt` limits files and network. It does not limit which commands run: 0.0.83 has no command setting and its macOS profile allows every `process-exec` (read in the installed package). Three layers do the blocking:

1. The harness has no shell or other built-in tool, so the model cannot ask to run a command.
2. The proxy forwards only the allowed MCP tools. This is what makes "only the mail tools" true.
3. The sandbox limits what any process can reach if 1 fails.

A fourth is wanted: the generated profile allows `process-exec` only for the harness's own binaries, so a command cannot start even if a built-in slips through (verify; `srt` has no setting for it).

Four points need proof first (task 17.1), with the real harnesses, not `curl`. Each is a stop if it fails:

- **Local ports.** `srt`'s `allowLocalBinding` reaches every local service (probe 10.3). The plan needs a per-port rule (a generated Seatbelt profile) or Unix sockets with a relay. Both untested (verify). Bob also opens its own local listener for an HTTP MCP entry and sends loopback requests through `srt`'s proxy port (RESULTS, MCP under `srt`), so listening and connecting out are allowed separately.
- **Allowed programs only.** A profile that limits `process-exec` to what each harness needs to run. If it cannot be done, record a FAIL; layers 1 to 3 remain.
- **Apple events to one app.** `srt`'s `allowAppleEvents` removes isolation (10.3a). A generated profile that allows events to Mail alone is untested (verify).
- **IMAP through the sandbox,** the fallback: `srt` gives network access through its proxy, so a mail client that ignores proxies fails.

**Events to Mail include sending.** Neither the sandbox nor a tool's label limits what a script does with Mail. The code is the control, and the owner approves it.

**Script tool sets (the default way to drive a Mac app).** The gateway ships one small runner. A tool set is data: a manifest (tool name, typed parameters, class, reversible or not) and one AppleScript file per tool.

- The runner passes parameters to the script as values (`on run argv`). It never builds script text from them.
- The review shows each script beside its tool, and marks `send`, `delete`, `move` and `do shell script`. The mark helps reading; it proves nothing.
- A new Mac app is a new tool set, so it needs no rebuild.
- The mail template holds a reference tool set: view (plain text and headers, never opening a message), draft and tag. No send, delete or move.

**Other servers** the builder writes or downloads run fully sandboxed. One that needs Apple events meets the same conditions. A downloaded package and its dependencies are too large to review line by line: the sandbox is what limits it, and the review says so.

**Irreversible actions.** Each tool carries a reversible flag, set by the owner. An irreversible tool (send, delete, unsubscribe, a payment) is never Runs and never pre-allowed; each call needs approval of its exact arguments. A new tool is irreversible until the owner says otherwise. Drafting and tagging are reversible and may be Runs.

If events cannot be limited to Mail, **stop** (Q-B5).

macOS asks a person at the Mac to allow one program to control another (verify for a gateway under launchd). This is a `manual` step, once per broker, and the only call that triggers the prompt, because a tool call waits 30 s and no longer (`mcpclient/client.go`).

The broker computes "the last 8 hours" itself, returns the window it used, and pages large mailboxes.

Ways out that remain after an injection, and what closes each:

| Way out | Control |
| --- | --- |
| Send, forward or delete mail | No such tool in the set; elsewhere irreversible tools are never Runs |
| Mail fetching remote images when a message is opened | The broker never opens a message; tested |
| Script text built from a tool argument | The runner passes values only; hostile-argument test on every parameter |
| A read tool that takes a URL or free query | Marked in the step review; Off by default |
| A link or image in the report | The app does not fetch it; tested |
| A cloud model | Claude Code or Bob send mail content to a cloud model. Needs an acknowledgement per agent |

### 3.5 Isolation between sessions

Builder, test, run, chat and owner sessions never share a process or HOME. Test and run processes are keyed by agent and version and stop when the turn ends. The gateway writes each harness config before start, denies writes to it, fixes the model and refuses `session/set_model`. The process cap (`limits.maxAgentsTotal`) applies; schedules go first.

### 3.6 The builder agent

Gateway-owned text in Go, sent as the first prompt, so it works on all three harnesses. Its session is visible to the owner.

| Skill | Teaches |
| --- | --- |
| `agent-authoring` | Instructions and skill for a productivity agent: inputs, time window, output, when to stop |
| `mac-app-broker` | Writing a script tool set for a Mac app, limiting each tool, and its Apple events policy |
| `mcp-sandbox-setup` | stdio and http servers, domains, secrets, tool classes |
| `testing-and-failures` | What a rehearsal proves and how to fix a refusal |

Its only tools: `catalog_list` (no secrets), `draft_write` (this one agent: instructions and any number of skills), `step_propose` (code, downloads and builds included), `step_status` (result and capped output) and `test_report` (codes, tool names, refused hosts; no mail content). The builder never reads mail. Everything it writes or downloads is inert until the owner approves it.

### 3.7 Test and promote

1. **Lint** with the save validators.
2. **Preflight:** harness record current; sandbox starts; probes that another local port, an outside host and Apple events are refused; offered tools equal the expected list.
3. **Rehearsal** on the run harness, never a substitute: non-`read` calls are recorded, not run.
4. **Checks:** turn ended normally, no upstream write, no permission request, within limits, the owner's expectations.

The result is bound to a hash of: version, harness and version, model, harness config, sandbox policy, the agent's servers with their code, tool schemas and rules. Role paths and ports are replaced by placeholders, so test and run hashes match. One function, `testCurrent`, recomputes it at promote, schedule, run now and chat.

**Ship review.** The promote screen shows, in one place: all code and scripts with changes since the last version, every skill, every tool with its class, rule and reversibility, the sandbox policy, and the test result.

**Promote** (Face ID) sets the promoted version. Running needs it, including "Run now". Schedule on or off stays separate. An older version can be copied forward; it is untested again. Existing enabled routines pause with `needs_test` on upgrade.

## 4. Data and wire (drafts; confirmed in phase plan notes)

- State: `build_steps`, `device_keys`, `sandbox_policies`, `harness_records`, `test_records`; `routines.promoted_version`; `routine_versions.run_runtime`, `model`, `build_runtime`.
- Methods, full scope only: `_acpcode/harness/list`, `probe`; `_acpcode/build/start`, `steps/list`, `steps/approve`, `steps/reject`, `steps/done`; `_acpcode/routines/test`, `testStatus`, `promote`, `chatStart`, `rollback`.
- CLI: `acpcode-gateway --config <file> enrol-device <device-id>`.

## 5. Decisions needed (not yet recorded in DECISIONS.md)

| ID | Proposal | Changes |
| --- | --- | --- |
| P-1 | The workspace runs oh-my-pi, Claude Code and Bob | D-138, D-146 |
| P-2 | An interactive builder session with five gateway-local tools | D-151 |
| P-3 | The gateway runs typed host build steps the owner approves in the app, including downloads, builds and new code; no free command step (owner, 2026-12-24) | D-107, D-147; FR-4 stays |
| P-4 | Host steps need a device signature the gateway verifies | new |
| P-5 | Per-agent sandbox policy, stored as data, and separate processes per role | D-122, D-125 |
| P-6 | Promotion needs a current test record; running needs promotion | D-150 |
| P-7 | A gateway-written allow entry for proxy tools in Claude Code and Bob config | a named exception beside D-089 |
| P-8 | A cloud harness needs a per-agent acknowledgement | adds to D-138 |
| P-9 | Script tool sets run by a gateway runner; every tool is reversible or irreversible, and irreversible is never Runs | adds to D-140 |

## 6. Open questions

| ID | Question | Default in this plan |
| --- | --- | --- |
| Q-B2 | Require the device signature on host steps and promote? | Yes |
| Q-B4 | Is a cloud harness acceptable for your mail content? | Only with the acknowledgement |
| Q-B5 | If Apple events cannot be limited to Mail, may the runner and your approved scripts run unsandboxed? | No: stop and ask |

Answered 2026-12-24: Q-B1 (Apple Mail), Q-B3 (no free command step), Q-B6 (the builder may write code, with owner review).

## 7. Work

[PLAN.md](../PLAN.md) Phases 17 to 21, FR-68 to FR-85, NFR-22 and 23, T-86 to T-111 in [SPEC.md](../SPEC.md). The order builds a first slice that proves the injection boundary (sandbox proofs, the script runner with the view-only Mail tools, oh-my-pi) before any host installer exists.

Run agents have no shell, so a rehearsal can record every write. Agents with a shell are not supported.

**Prerequisites still open:** PLAN 10.1, 10.2, 10.17.

## 8. How this plan was reviewed

Revision 1: three Haiku agents proposed approaches, a Sonnet agent criticised them, an Opus agent did a final pass. Their main points still hold here: extend routines; test on the exact harness; keep a chat's narrowing; separate HOMEs; role-neutral hashes; "Run now" must not skip promotion; never auto-answer a permission request.

Revision 2 (host build steps, per-agent sandbox, broker) followed the owner's answers. An Opus agent reviewed it; revision 3 takes up its findings:

| Finding | Taken up |
| --- | --- |
| A free command or install script cancels every refusal | No command step; installs sandboxed with scripts off (3.2) |
| Control of Mail includes sending | Shipped Mail broker (replaced in revision 4); stop rather than run unsandboxed (3.4) |
| Code could change after approval, or persist in a HOME | Content-hashed read-only code; empty HOMEs (3.2, 3.4) |
| The launcher refuses commands in the state folder | Tools folder outside it (3.2) |
| Bob needs its own local listener | Ports proved with real harnesses (3.4) |
| Only the CLI fills the tool catalogue; no mapping step | `check` syncs; `mapping` step (3.2) |
| Rule changes and promote needed no signature | Signature required (3.2) |
| Harness commands are read at startup only | Moved into harness records (3.3) |
| Phase 17 depended on itself; some tests closed too early | PLAN reordered |

Revision 4 records the owner's second answers: script tool sets replace the shipped Mail broker, downloads and builds are steps, and irreversible tools always ask. It has not been reviewed by another agent.
