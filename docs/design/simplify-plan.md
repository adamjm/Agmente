# One simple configuration

Status: draft for the owner, 2026-12-27. Nothing here is built. Building needs approval of section 6 and a decision entry per stage.

## 1. What there is today

| Area | Today | Source |
| --- | --- | --- |
| Config file | About 80 different keys; the Mac example holds 62 values | `gateway/internal/config`, `config.mac-srt.example.json` |
| Example configs | 3 | `gateway/config*.json` |
| Isolation kinds | 5 names: `srt`, `apple`, `podman`, `host`, and a mix per agent (D-167) | `runner_kinds.go` |
| Host commands | 21 | `cmd/acpcode-gateway` |
| Setup guide | 729 lines, 24 sections | `MAC-SETUP.md` |
| Steps to trust a phone | Make a code, edit the config, restart, scan, copy a public key to the Mac, run a command, copy the gateway id back | MAC-SETUP 17, 18 |
| Places an MCP server can live | 4: the phone's list, the gateway's list, `mcp.json` in the project and in the agent's home | D-084, D-107 |
| Things that decide if a tool may run | 9: agent mode, project auto-approve, session auto-approve, `alwaysAllow`, tool rule, tool class, "can be undone", reviewed or not, routine limits | D-089, D-124, D-128, D-140, D-160 |
| To see a task in Productivity | An MCP server, tool rules, and a mapping file written by hand on the Mac | D-145, D-155 |

The owner's faults of the last two days all came from this: the gateway id that had to be copied, a server saved in two places, a model saved for one place only, and a Today screen that needs a hand-written file.

Not used by the app any more: signed file URLs (`files/url`, the `files` block) and `_acpcode/mcp/list` and `mcp/set`.

## 2. What must not get weaker

| # | Rule | Kept by |
| --- | --- | --- |
| K1 | No request without a valid device token starts anything | Token check before upgrade (FR-1) |
| K2 | The gateway listens on this machine only | FR-2 |
| K3 | A phone or a stolen token cannot change which programs run on the Mac, or what the sandbox opens | Config on the host only (D-172); signed MCP changes, always sandboxed (D-163) |
| K4 | An agent runs sandboxed, sees its own project, and reaches named hosts only | D-122, D-171 |
| K5 | Agents never see an MCP server's address or secrets | Proxy (D-139, D-168) |
| K6 | A tool nobody has looked at never runs by itself; one that cannot be undone, or that sends, always asks | D-140, D-160 |
| K7 | Secrets are never shown, logged or put in the config | NFR-14 |
| K8 | A new device key is accepted at the Mac only | D-161 |

## 3. Options and what is wrong with each

**A. Keep everything, add presets and an "Advanced" section.**
Good: least work, nothing breaks. Bad: every setting still exists, still interacts, and still needs testing. The duplicate MCP server would have happened with presets too. It hides the problem. *Rejected as the answer; its idea of good defaults is used.*

**B. Configure everything from the phone.**
Good: one place, no typing on the Mac. Bad: breaks K3. A stolen unlocked phone could add a program or open the sandbox. Signing helps, but the first setup has no trusted phone yet, so a host step stays anyway. *Rejected for programs, folders and sandbox. Right for tools, which are already signed and sandboxed.*

**C. One setup command that writes today's config.**
Good: quick; `productivity setup` shows that it works. Bad: the file it writes still has 60 values, and a person has to understand them at the first problem. Two ways to configure, the command and the file. *Rejected alone.*

**D. Cut hard: one isolation kind, no overrides, delete the rest.**
Good: the smallest result. Bad: deleting containers removes the *stronger* boundary (D-122 says so), and with no overrides a changed Bob host name stops work until a new gateway is built. *Rejected as stated; most of its deletions are used.*

**E. A Mac app with windows for the gateway.**
Good: friendliest. Bad: a second app to build, sign and update, and it does not remove a single setting. *Not now. It would be easy to add on top of the result.*

## 4. Combining them, and a second round of criticism

First combination: a small config file (D), written by one command (C), with good defaults (A), and tools managed on the phone (B). Problems found in it, and the change made:

| Problem | Change |
| --- | --- |
| "Find the program at each start" lets a changed `PATH` pick another program | `setup` finds each program once and stores its full path in the state folder, which agents cannot read or write. `doctor` shows it |
| Built-in host lists go out of date | An agent entry may have `hosts`. That is the one sandbox override in the file |
| The pairing code holds the real token, so a photo of it is enough | The code holds a one-time secret that can only ask for pairing. It becomes a device token after a "yes" typed at the Mac. Stronger than today |
| Enrolling a key over the connection could break K8 | The phone may only *offer* a key while `pair` is running on the Mac. Both screens show the same six digits, and the Mac asks before it accepts |
| The proxy needs `allowLocalBinding`, which opens every port on the Mac to the agent | Tests on omp showed that naming single ports works and blocks the rest (RESULTS, the sandbox limits table). Use exactly the proxy's and the model server's port. Bob opens a listener of its own for web MCP servers, which that setting refuses, so each agent is probed first; one that fails keeps today's setting, decided in code, never by the person |
| One switch for all approvals would be simple and unsafe | Two questions stay separate: "may this *session* act without asking" and "may this *tool* run without asking" |
| Dropping tool class and "can be undone" breaks K6 | They stay in the gateway. The person sees one choice: Off, Ask or Allow. Picking Allow asks one question, "Does it only read, or can it be undone?" Anything else stays at Ask |
| Agents in containers cannot reach the proxy, so they receive secrets today | They get no gateway tools until the proxy can be reached. Fewer features there, but K5 then holds everywhere |
| Setup code grows while settings shrink | Each stage deletes the old way in the same change, and a test counts the keys and commands |
| Two config formats for ever | The gateway reads the old file for one release. `setup` converts it, with a preview and a backup |

## 5. The result

### 5.1 The whole config file

```json
{
  "version": 2,
  "projects": "/Users/you/Projects",
  "address": "gateway.example.com:8443",
  "agents": {
    "bob": {},
    "claude": { "secrets": "/Users/you/.acpcode/claude.env" },
    "assistant": { "model": "http://localhost:8000/v1" }
  }
}
```

- The first agent is the default. Listing `assistant` turns Productivity on.
- For the three known agents the gateway knows the command, the variables and the hosts. For Claude Code the model host comes from the secrets file.
- Optional per agent: `hosts` (more hosts), `isolation: "container"` (Podman on Linux, Apple on a Mac), and for an agent the gateway does not know, `command`.
- Everything else gets a fixed or worked-out value: ports, limits, time zone, sandbox paths, state folder, the assistant's shell version.
- The less used parts, push notifications, the Claude connector, git hosts and limits, move under one optional `advanced` key. `setup` never writes it. It is in no example.
- Devices leave the file. They live in the state folder, still as hashes only.

### 5.2 Three commands

| Command | Does |
| --- | --- |
| `setup` | Asks for the projects folder, which of the agents it found to use, the assistant's model and the address. Shows the change, asks, writes, starts the gateway at login if wanted. Run again to change something, or to convert an old file |
| `pair` | Shows a code. The phone scans it, both show six digits, you type yes. The phone is then connected *and* able to approve changes. No restart, nothing to copy |
| `doctor` | Checks everything and says in one line each what is wrong and how to fix it |

`devices` lists and removes phones. The other commands go, or stay as unlisted helpers for tests.

### 5.3 In the app

- **One Tools screen**, in Settings and in Productivity. A server is on or off, and each tool is Off, Ask or Allow. The phone's own list goes; its entries are offered for moving once.
- **Two approval choices.** Session: "Ask me" or "Act without asking", for that session only, never remembered. Tool: Off, Ask, Allow.
- **New session**: pick the agent and type. Model, mode, tools, approval and separate copy sit under one "Options" row.
- **One Assistant**, not two. Its shell is a switch when a Productivity session starts.
- **Tasks work at once**, from a list kept by the gateway. A server can be used instead: open it, tap "Use for tasks" or "Use for calendar", see what the gateway would read, and approve with Face ID. No mapping file.

### 5.4 Before and after

| | Today | After |
| --- | --- | --- |
| Values to write for Bob, Claude Code and the assistant | 62 | 5 |
| Keys a person meets | about 80 | 8, and `advanced` |
| Isolation choices | 5 | 2: sandbox (normal) or container |
| Commands | 21 | 4 |
| Copy and paste between phone and Mac | 3 | 0 |
| Places for an MCP server | 4 | 1. Bob still reads a project's own `mcp.json`; the app shows when there is one |
| Choices about tool approval | 9 | 2 |
| Setup guide | 729 lines | One page; the rest becomes reference |

### 5.5 Security, compared

Stronger: a photographed pairing code is useless; agents reach two ports on the Mac, not all, where the probe allows it; no agent ever gets an MCP secret; "act without asking" can no longer be left on for a project.

The same: K1 to K8.

Weaker, on purpose, one point: in Productivity a new tool starts at Ask, not Off. Nothing runs without your approval, but the model can see the tool's name and description, which come from the server.

## 6. Decisions, with the choice this plan makes

1. The phone's own MCP list is removed.
2. "Act without asking" is per session only. The project switch goes, and projects that have it on return to asking.
3. A new tool starts at Ask everywhere.
4. Containers stay as the one alternative, because they are the stronger boundary.
5. The gateway keeps a simple task list of its own.
6. The old config format is dropped one release after conversion.

Not decided here: how the phone reaches the Mac. Today that is Caddy with a client certificate, or whatever each machine has. `setup` writes the address only. A simpler safe route needs its own comparison.

## 7. Stages

Each stage works on its own, removes what it replaces, and ends with the full checks.

| Stage | Work | Done when |
| --- | --- | --- |
| 1. Probes | Single-port sandbox with the real Bob, Claude Code and omp, with and without a gateway tool | A table in RESULTS; the setting per agent is chosen |
| 2. Config and `setup` | The new file, conversion with preview and backup, `doctor`. Remove the `files` block, `mcp/list`, `mcp/set`, two example files and `seed-omp-srt-homes.sh` | An old config converts to one that gives the same commands, hosts and folders, checked by a test on the three examples. A refused or stopped conversion leaves the old file |
| 3. `pair` | One-time code, six digits, device and key in one step, no restart | A copied code without the "yes" gives nothing. A key offered with no `pair` running is refused. A second key in one window is refused |
| 4. Tools | One list, one three-way choice, phone list moved and removed | A tool that sends or cannot be undone cannot be set to Allow by any path. An unknown tool never runs by itself |
| 5. Approvals and sessions | Session choice only; Options row; one Assistant | After an upgrade no project acts without asking |
| 6. Tasks | The gateway's own list; "Use for tasks" and "Use for calendar" | Add, finish and see a task on a fresh install with no server |
| 7. Clean up | One-page guide, reference, old format removed | The counts in 5.4 are checked by a test |

Order: 2 and 3 remove the most trouble and come first after the probes. 4 to 6 can follow one at a time.

Main risks: conversion of a live config (preview, backup, a dry run against the real one before replacing), and agents that behave differently under the tighter sandbox (stage 1 decides).
