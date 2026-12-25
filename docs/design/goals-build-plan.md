# Goals build: files, one MCP list, a simpler builder, isolation per runner

Status: approved by the owner on 2026-12-25 (three answers, D-163 to D-165, and "build all the suggestions").
Source: the review of 2026-12-25 against the owner's seven goals. Read with SPEC (FR-86 to FR-105) and PLAN phases 22 to 27.

## 1. What this closes

| Goal | Gap found | Closed by |
| --- | --- | --- |
| 1 Harnesses at several isolation levels | One isolation kind for the whole gateway, not shown | 26 |
| 2 Files, runner, model, approvals | No file browser; model only inside a session | 22, 23 |
| 3 MCP tools | The gateway list is edited on the Mac only; no test | 24 |
| 4 Productivity on several harnesses | omp only | 26 |
| 5 Builder | One draft, no conversation, no tools | 25 |
| 6 Schedules | Weekdays only; a missed run is silent | 23 |
| 7 Artifacts | Nothing can be opened from the app | 22 |

## 2. Rules for every part

- All new methods are full scope only, unless stated. Intent and connector tokens get `-32003`.
- Refusals: `-32602` for a bad value, `-32001` with `data.reason` for a state, `-32000` for a feature that is off.
- Audit lines hold names, ids, sizes and fixed reasons. Never content, arguments, tokens, secrets or absolute paths.
- The app shows an older gateway as "not supported": it checks `extensions` before it calls a new method.
- A new extension name is listed only by the part that adds it: `files2`, `mcpAdmin`, `builder`, `tail`.

## 3. Phase 22: files and artifacts (D-166)

All over the existing WebSocket. The signed URL (`files/url`) stays as it is; the app does not use it.

- `_acpcode/files/list {projectId, path?, cursor?}` → `{path, entries: [{name, kind: "dir"|"file", size, modified, hidden?}], nextCursor?, truncated?}`.
  `path` is "" for the root, else it passes `validRelPath`. One level. Folders first, then names, both sorted. At most 500 entries a page; at most 20,000 read from one folder (`truncated`).
  `.git` is left out. A file or folder on the deny-list is listed with `hidden: true` and no size. A link is followed only when its target is inside the project and not secret; otherwise it is left out. `modified` is RFC 3339 UTC.
- `_acpcode/files/read {projectId, path, offset?, length?, etag?}` → `{contentBase64, offset, size, etag, eof, mime, modified}`.
  `length` 1 to 262144 (default 262144). File size at most 100 MiB, else `too_large`. `etag` is an opaque hash of inode, size and modification time. When the caller's `etag` differs: `-32001` `reason: "changed"`. Any regular file type is allowed, because the bytes go to the app and are never served as a page. The path checks are those of `projectFile` (D-063) without its type list, repeated after the open (`os.SameFile`).
  Audit `file_read` once per file, at offset 0.
- `_acpcode/artifacts/list {sessionId}` or `{runId}` → `{projectId, artifacts: [{path, size, modified, turn}], truncated?}`, newest first, at most 500.
  An artifact is a file whose modification time lies inside one of the session's turns (start of `turn_started` to `turn_ended` plus 2 s; an open turn ends now). It uses times, not git, so it also finds ignored files and works in a folder that is not a repository. Known limit: two sessions that run at once in one project see each other's files. The watcher's skip list (`node_modules` and so on), the project's `watchSkip`, `.git` and secret files are left out. The walk stops at 200,000 files.
- The workspace: these three methods only read, so they are allowed there.
- App: a Files screen (project screen, session menu, workspace), a "Created in this session" list and "Files from this run", QuickLook preview, share, and tool-row file names that open the file. A download goes to a protected temporary folder that is emptied at launch and when the preview closes. HTML opens in the existing sandboxed preview, never in QuickLook. Files over 100 MiB are refused with a plain sentence.

## 4. Phase 23: small fixes and performance

- Routines, phone: "Open this run" on a run row. A missed slot sends one push `run_missed` ("A routine missed its time"), with no name (NFR-21), at most one per check.
- Schedules (D-169): a schedule is one of
  `{days:[1..7], times:["HH:MM"]}` (as now, `kind` absent or `"weekly"`),
  `{kind:"interval", everyMinutes: 15..1440, days:[..], from:"HH:MM", to:"HH:MM"}`,
  `{kind:"monthly", monthDays:[1..31 or -1 for the last day], times:[..]}`,
  `{kind:"once", date:"YYYY-MM-DD", time:"HH:MM"}`.
  A month without the day skips it. A `once` routine turns itself off after its slot runs or is missed. Slots of an interval start at `from`. All use the D-143 rules (zone, one run per slot, one catch-up).
- The skills screen is linked from the project screen for a Bob project.
- New session sheet: model and mode menus, filled from what the same runner last offered on this device. The choice is applied after `session/new` and before the first prompt. When the runner has never run here, the menu says so. A choice the agent refuses is shown and does not block the session.
- `sessions/index`: partial index `events(session_id, seq) WHERE kind='turn_ended'`.
- Tail replay (extension `tail`): `_acpcode/sessions/subscribe {sessionId, afterSeq: 0, tailTurns: 1..50}` → `{headSeq, fromSeq, turnsBefore, state: [message...]}`; events start at `fromSeq`, the start of the n-th last turn. `state` holds the last `available_commands_update`, `current_mode_update`, `config_option_update`, `usage_update`, `session_info_update` and `plan` before `fromSeq`, as logged. `turnsBefore` is the number of `turn_started` events before `fromSeq`, so turn numbers stay right. When the session has no more turns than asked, `fromSeq` is 1. The app opens with 5 turns and offers "Load earlier", which subscribes again with 4 times as many, then all (`tailTurns` left out).
- Start snapshot: hashes are kept per project by path, size, mtime, ctime and inode. A file changed less than 2 s before it was hashed is hashed again. When `write-tree` fails, the cache is dropped and the full snapshot is made.
- `limits.eventRetentionDays` (0 = off, the default; 7 to 3650): removes sessions with no activity for that long, unless a turn, approval, proposal or subscriber is open. Audit `session_expired`.
- Reconnect: after the first tries the app keeps trying, at most 30 s apart, while it is in the foreground, and at once when the network comes back. An authentication refusal (401, 403) stops it.
- The home poll stops when the app is not active. Images decode off the main actor.

## 5. Phase 24: one MCP list (D-163, D-168)

- **Device key in the app.** A P-256 key in the Secure Enclave, used only with Face ID or the passcode. The screen shows its public key (PEM) to copy, and takes the gateway id printed by `enrol-device`. In the simulator a software key is used (Debug builds only). `_acpcode/device/key {}` → `{enrolled: bool, fingerprint?}` for the calling device.
- **Signature object:** `signature: {nonce, expires, sig}`; `sig` is base64 DER. The device is the token's own id. Format: `internal/devicekeys`.
- `_acpcode/mcp/servers/put {entry: "<JSON text>", signature}`: action `mcp_server_put`, content hash = SHA-256 of the exact `entry` text. The JSON is `mcpservers.Input`. Returns `{id}`.
  For a known id, a header, argument list or environment left out keeps the stored value (`null` or absent), and a pair with a name and no value keeps that value. A changed `url` or `command` must send every secret again, so a stored secret cannot be sent to a new host.
  `sandbox: "none"` is refused from a socket, on create and on an entry that has it (`host_only`, D-147).
- `_acpcode/mcp/servers/delete {id, signature}`: action `mcp_server_delete`, content = the id text.
- `_acpcode/mcp/servers/list` adds `sandbox`, `headerNames`, `envNames`, `argCount`, `allowedDomains`, `source` (`"owner"` or `"agent:<name>"`). Never a value or a command.
- `_acpcode/mcp/servers/test {id}` → `{ok, tools: [{name, description}], error?}`: `initialize` and `tools/list` only, 20 s, one at a time (`busy`), at most 100 tools. Refused for `sandbox: "none"` (`host_only`). `error` is from a fixed set.
- After a change the catalogue is synced and the rules screen shows the new tools. A new tool is Off in the workspace.
- **Coding sessions use the proxy (D-168)** when the session's runner can reach the gateway's loopback: kind `host`, or `srt` with `allowLocalBinding`. The agent then gets one server `gw`, and the URLs and secrets stay in the gateway. Rules there: Off is hidden, Runs passes, and Asks **or a tool nobody reviewed** is held for the owner. Other kinds keep the old way (the entry is sent), and the list marks it `direct: true` in the session's runner info. The proxy listens on `productivity.proxyPort`, or on `mcpProxyPort` (new top-level key) when there is no productivity block. With neither, the old way is kept.
- The phone's own list (D-084) stays readable and removable. The app offers "Move to gateway" and no longer offers to add to it when `mcpAdmin` is present.

## 6. Phase 25: the builder is a coding session (D-165)

- **Agents project.** `_acpcode/builder/prepare {name?, routineId?, goal}` → `{projectId, path, slug, prompt}`. Makes, once, an ordinary project named "Agents" at `<first root>/acpcode-agents` with `git init` (or `builder.path` in the config, inside a root, outside the workspace). Then it makes `<slug>/` with a scaffold, or for `routineId` a copy of that routine's current files. It writes `AGENTS.md` and `CLAUDE.md` in the project root, which say how an agent folder looks; these are rewritten at each prepare. `prompt` is the goal with a fixed header that names the folder and the rules. The app then opens the normal New Session sheet for that project: any runner, model and approval level.
- **An agent folder:**
  ```
  <slug>/agent.json        {"name","description","schedule","timezone"?,"servers":[names],"tools":[{"name","command":"node"|"python3","entry":"server.mjs","allowedDomains":[]}]}
  <slug>/agent.md          the instructions
  <slug>/skills/<s>/SKILL.md   zero to 8 skills
  <slug>/tools/<name>/...  source of an MCP server (stdio), standard library or vendored files only
  ```
- **Check.** `_acpcode/builder/list {}` → `{agents: [{slug, name, problems, hash?, importedVersion?, routineId?}]}`. `_acpcode/builder/check {slug}` → `{slug, hash, name, description, schedule, servers: [{name, id?, found}], files: [{path, bytes, content}], tools: [...], problems: [text], changes?: {added, removed, changed}}`. The reader opens the folder through `os.Root`, follows no link, takes regular files only, at most 200 files and 1 MiB in all, 64 KiB for a text file. `hash` covers every path and byte.
- **Import.** `_acpcode/builder/import {slug, hash, signature?}`: the folder is read once into memory, hashed, and refused when the hash differs (`changed`). What was read is what is stored; the folder is not read again.
  - Without tools: makes or updates the routine as `routines/save` does: a new version, off, rehearsal needed. The app asks for Face ID, as for a routine today.
  - With tools: the device signature is required, action `agent_import`, content = `hash`. Each tool folder is copied to `<stateDir>/agent-tools/<sha256>/`, files 0400 and folders 0500, and gets an entry in the MCP list: stdio, `srt`, its own empty HOME, its `allowedDomains`, `source: "agent:<slug>"`. Its tools start Off and irreversible. The hash is checked again before each start; a mismatch does not start it. The command is `node` or `python3` from the config or a fixed folder list, never from the agent's folder or PATH inside a project.
  - The import never sets a rule, never turns a routine on, and never changes another agent's files.
- **Skills in a version.** `Digest` keeps its value for a version with no extra skills. A version with skills holds `skills/<name>/SKILL.md`, and the digest covers them. The run's first prompt adds each one under its name, at most 256 KiB in all.
- **What is given up for now** (from phases 17 to 21): signed typed host steps (download, build), automatic tests on the exact harness, promotion records. The rehearsal stays the test. A tool with dependencies must vendor them.

## 7. Phase 26: isolation per runner, more harnesses (D-164, D-167)

- `runners.<id>.runner` (optional object, the keys of the shared `runner` block except `allowHost`): that runner's own kind and settings. Absent keys come from the shared block when the kind is the same. `host` still needs the shared `allowHost: true`. `dry-run` prints the kind of each runner.
- `initialize` gives each runner `isolation`: `"none"` (host), `"sandbox"` (srt), `"container"` (podman), `"vm"` (apple), and `productivity: bool`.
- A project's files are shared by its runners, so the weakest one sets the project's real protection. The app says this next to the choice.
- Productivity: `productivity.runners` lists more runner ids. Kinds allowed: `srt` only. A harness is offered in the workspace only when its adapter is known and its probe record is current: `omp` (as today) and `claude` (`claude-agent-acp`). Bob is not offered: no way is known to switch its built-in tools off ("verify").
- Probe: `acpcode-gateway --config <file> harness probe <runner>` on the host, with a scripted model on loopback, writes a record (harness, version, each cell pass or fail) to the database. Cells: built-in tools absent, proxy tool works, a project config file cannot loosen it, another MCP server in the project is not loaded, no second approval prompt. Any failed or missing cell, or another version, and the runner is refused in the workspace with `harness_not_proved`.

## 8. Phase 27: look and first run

- `acpcode-gateway pair <device-id> <identity> --url wss://host[:port]` prints the config entry (hash only) and a QR code of `acpcode-pair:1?u=<url>&t=<token>&n=<name>` once, as `new-token` prints the token once. The app reads it only from its own scanner or a paste field, never from an opened link (D-041), shows the host, and saves after a tap.
- Add server: name, address, token or "Scan code" first. Certificates, pins and Cloudflare fields under "Advanced".
- Status dots mean status only. A server's own colour goes to its icon.
- One New Session sheet, one approvals inbox, one badge component.
- Session screens use the colour and type tokens, and controls are at least 44 pt.
- Short landscape heights: bottom buttons scroll with the content.
- One "New routine" button. The builder's text box uses the card's own background and has a hint text.

## 9. How it is built

Haiku agents build, each in its own copy of the repository with its own files. A Sonnet agent reviews the merged result critically, with the security rules first. An Opus agent does the last review. The coordinating session merges, runs the full checks and records them in RESULTS.
