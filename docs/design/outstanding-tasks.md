# Outstanding work and subagent tasks

Date: 2026-12-24. Status: a proposal. No task here has been started.

## 1. Read-only MCP servers

Probed on 2026-12-24 with `initialize` and `tools/list` over streamable HTTP, no credential. No tool was called. "Hint" is the server's own `readOnlyHint`, which is a claim and not a control.

| Name | URL | Tools | Hint |
| --- | --- | --- | --- |
| watsonx Orchestrate ADK docs | `https://developer.watson-orchestrate.ibm.com/mcp` | 3 | 2 read-only. `submit_feedback` writes: keep it Off |
| Microsoft Learn | `https://learn.microsoft.com/api/mcp` | 3 | all read-only |
| AWS Knowledge | `https://knowledge-mcp.global.api.aws` | 5 | all read-only |
| Cloudflare docs | `https://docs.mcp.cloudflare.com/mcp` | 2 | all read-only |
| Context7 | `https://mcp.context7.com/mcp` | 2 | all read-only |
| OpenAI developer docs | `https://developers.openai.com/mcp` | 5 | all read-only |
| Claude platform docs | `https://platform.claude.com/docs/mcp` | 4 | all read-only |
| Hugging Face | `https://huggingface.co/mcp` | 3 | all read-only |
| DeepWiki | `https://mcp.deepwiki.com/mcp` | 3 | none given |
| Astro docs | `https://mcp.docs.astro.build/mcp` | 1 | none given |
| Statsig docs | `https://docs.statsig.com/api/mcp` | 4 | none given; has a feedback tool |
| GitMCP | `https://gitmcp.io/docs` | 5 | none given; one tool fetches any URL: not recommended |

The gateway's own client (`mcp-server put`, `mcp-server sync`, scratch state folder) also listed eight of them: watsonx, Microsoft Learn, AWS, Cloudflare, DeepWiki, Context7, OpenAI and Claude. A new tool is stored as class `change`, rule Off, whatever the hint says. To allow one, the owner reviews it and sets it with `tool-rule set <id> <tool> --rule runs --class read` (see `tool_rule.go` for the reviewed-hash flag).

Limits:

- These servers give documentation. They cannot fill Today, Upcoming or Tasks.
- "Read-only" describes the server's data. The query still leaves the Mac. A run that reads mail and may call one of these unattended can send mail text out in a search query. For routines that read mail, leave them Off or Asks.

## 2. Outstanding items

### 2.1 Needs the owner or hardware

| ID | Item | Plan |
| --- | --- | --- |
| O-1 | Name the real mail, calendar and task servers; give one sample result each, no real content | 10.8, blocks 13.1 |
| O-2 | Restart the running gateway with the new build, add mappings, set read tools to Runs | D-155 |
| O-3 | Device run: push, Face ID, asleep and wake | 15.9, T-83 |
| O-4 | APNs `.p8` key and push entitlement | 3.11, T-48 |
| O-5 | Linux host | 1.11, 1.12, 4.1, T-47 |
| O-6 | Bob account that can show the licence form | T-45, 6.6 |
| O-7 | Confirm D-138 to D-155, recorded without entry-by-entry approval | 10.0 |
| O-8 | Decide: a backgrounded app with a live socket gets no approval push | D-111 |
| O-9 | Decide: Face ID when approving a stored action | Q-7 |
| O-10 | Decide: where Skills is linked from, or remove the screen | D-114, 6.5 |

### 2.2 Code not built

| ID | Item | Plan |
| --- | --- | --- |
| C-1 | `gateway_note` (run notes on Today) | 12.3 |
| C-2 | The app does not react to the gateway's changed notification | 11.1 |
| C-3 | Server health on the Tools screen (verify what exists first) | 11.1 |
| C-4 | `productivity/source`, `productivity/plan`, paging, `doneAt`, messages | 13.3, 13.4 |
| C-5 | Retention sweep: the config key exists, no sweep does | 15.5, T-81 |
| C-6 | `task_add` repeat protection is in memory only | D-155 |
| C-7 | Offline cache and task queue are not wired to the live screens | 13.8, T-77 |
| C-8 | Routine screens format times in the phone's zone | D-155 |
| C-9 | A `today` push does not open Today | 12.8 |

### 2.3 Not tested

| ID | Item | Plan |
| --- | --- | --- |
| V-1 | Probes: overlay and secrets unwritable under srt; built-ins off | 10.6, 10.7 |
| V-2 | Approve path for an Asks call with a real model | L1, 12.2 |
| V-3 | Routine run and model draft with a real model | 14.2, 10.17 |
| V-4 | Hostile-mail injection test | 15.6, T-82 |
| V-5 | Screens not seen: connection detail, other Settings pages, routine screens with live data, iPhone with live data | DA.2 |
| V-6 | Accessibility pass | 15.7 |
| V-7 | `apple-runner.test.mjs` timeout test failed once in a full run | T-1 |

### 2.4 Plan and docs

| ID | Item |
| --- | --- |
| P-1 | Many built tasks are unticked, and some notes are stale (for example B3 and C7 say app tests were not run) |
| P-2 | ARCHITECTURE, MAC-SETUP and PUSH-TESTING sections for the productivity area (15.8) |
| P-3 | Phase 7 iPad phases 7.2 to 7.9: check what D-154 already covers |

## 3. Subagent tasks

Rules for every task:

- A Haiku agent builds, then a Sonnet agent reviews with mutation checks. The task is accepted only after the review.
- Write the test first. Do not loosen a test. No new dependency.
- No agent commits, pushes, opens `.env` or key files, or stops a process it did not start.
- Record results in `docs/RESULTS.md`. Tick `docs/PLAN.md` only when the task's check passes.
- Agents in one wave touch different files. `ContentView.swift`, `server.go` and `store.go` have one owner at a time.

Check names: `GO` = `cd gateway && go test ./...`; `WIRE` = `npm test --prefix gateway`; `PKG` = `cd ACPClient && swift test`; `APP` = the `ACPCodeTests` run on iPhone 17.

### Wave 1: no owner input needed

| Task | Covers | Work | Files | Done when |
| --- | --- | --- | --- | --- |
| S-1 | P-1, P-3 | Audit each unticked task against code and RESULTS: done, partly (what is missing) or not built. Edit notes; tick only with a passing check | `docs/PLAN.md` | `node scripts/check-docs.mjs` passes; every tick cites a check |
| S-2 | C-5 | Retention sweep for proposals and run sessions | new `server/retention.go` | `TestRetention`, GO, WIRE |
| S-3 | C-6 | Store `clientId` results so a restart cannot add a task twice (schema 16) | `store/`, `server/agenda_api.go` | restart test: one upstream call |
| S-4 | V-7 | Find the cause of the timeout test failure. Change the runner or the test's wait, never its assertion | `runner_apple.go`, test | 20 runs under load pass, or the cause is recorded |
| S-5 | C-8 | One time-zone rule for routine screens | `Fork/Productivity/Routine*.swift` | APP with a non-local zone case |
| S-6 | section 1 | Setup guide for read-only servers, with the query-leak warning. Call one search tool per server through the proxy and record the result shape | `docs/MAC-SETUP.md`, probe script | one recorded call per server, or "not run" with reason |
| S-7 | V-1 | Probes 10.6 and 10.7 | probe scripts, `runner_srt_test.go` | results in RESULTS |

### Wave 2: after wave 1

| Task | Covers | Work | Files | Done when |
| --- | --- | --- | --- | --- |
| S-8 | C-1 | `gateway_note`: run notes, item ids checked against this run | proxy files, `agenda_api.go` | WIRE: unknown `itemId` refused |
| S-9 | C-2, C-3 | App reloads on the changed notification; show server state on Tools | `ACPClient` gateway files, `Tools*.swift` | PKG, APP |
| S-10 | C-7 | Wire the offline cache and task queue; no approval offline | `Fork/Productivity/`, `ContentView.swift` | T-77 cases in APP |
| S-11 | C-4 | `source`, `plan`, paging, `doneAt` (messages: separate task after O-1) | `agenda/`, `agenda_api.go`, then app | GO, WIRE, PKG, APP |
| S-12 | C-9 | `today` push opens Today (navigation only, D-041) | `DeepLink.swift`, push files | `DeepLinkAndPushTests` |
| S-13 | P-2 | Docs for the area | the three docs | check-docs passes |

### Wave 3: needs a running model or the owner

| Task | Covers | Needs | Work | Done when |
| --- | --- | --- | --- | --- |
| S-14 | V-2, V-3 | local model running | Live draft, rehearsal, run and approve with test servers only | RESULTS entry with audit lines |
| S-15 | V-4 | local model, after S-14 | `probe-injection.mjs` | 0 unapproved writes, or a recorded FAIL |
| S-16 | 13.1 | O-1 | Mappings and fixtures for the real server shapes | T-74 passes |
| S-17 | V-5, V-6 | simulator access | Walk every screen at large text and dark mode, record, fix | a recorded result per screen |

Not given to agents: O-2 to O-10.

## 4. Suggested order

S-1 first and alone, because it corrects the list above. Then S-2 to S-7 together. O-1 unblocks the most value: without a real server, the mappings stay proven on made-up data only.
