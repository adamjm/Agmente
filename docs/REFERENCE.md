# Reference: the gateway on a Mac

For the first setup, read [SETUP.md](SETUP.md). This page explains each setting, in the order the config file has them. The exact keys and their checks are in [SPEC.md](SPEC.md) section 6.3, and the reasons for each rule are in [DECISIONS.md](DECISIONS.md). Paths here use `/Users/you/` as an example.

A step marked **verify** was not confirmed on a live setup.

## The config file

`~/.acpcode/config.json` unless `--config` names another file. The state folder is `state` beside it, unless `advanced.stateDir` is set. The state folder holds the database, the phones (`devices.json`, hashes only), the program paths (`programs.json`) and the assistant's model settings. Keep it private: nothing in it is a secret value, but a person who can write it can change what runs.

Unknown keys are refused, by name, at every level. `--dry-run` checks a file without starting anything. Setup writes the file. Edit it by hand only when you know the key you change.

## `version`, `projects`, `address`

- `version` is 2. A file without it, or with 1, is the old format. The gateway reads it for one more release (D-181). See "Old format" below.
- `projects` is the one folder that holds your projects, as an absolute path. Each project is a folder inside it. The gateway refuses a project outside it, and a folder reached through a link. The Productivity workspace, when on, is a folder called `workspace` in it.
- `address` is the host and port phones use, such as `gateway.example.com:8443`. No scheme and no path. When it is set, the gateway trusts the proxy in front of it (`trustProxy`), and `pair` puts it in the code. Leave it out if only this Mac will connect.

## `agents`

An object of up to 16 agents. The first one is the default: a new project starts with it, and the app offers the others per session. The id is stored with each project that uses the agent, so do not change an id that has projects. The name the app shows is `advanced.agents.<id>.name`.

| Id | Runs | Needs |
| --- | --- | --- |
| `bob` | IBM Bob Shell (`bob acp`) | `secrets`: a file with `BOB_API_KEY=...` |
| `claude` | Claude Code through `claude-agent-acp` | `secrets`: see below |
| `assistant` | oh-my-pi 19, for Code and for Productivity | `model`: the model server's address |
| any other | the `command` you give | `command`: a list, such as `["/opt/tools/agent", "acp"]` |

Each entry takes these keys:

- `secrets`: an absolute path to a private file (mode 600 or stricter) that holds `NAME=value` lines. Only the names the agent is allowed to receive reach it. Setup never shows a value. Claude's file holds `ANTHROPIC_AUTH_TOKEN`, and may hold `ANTHROPIC_BASE_URL` (its host is added to what the agent may reach), `ANTHROPIC_MODEL`, `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS` and `CLAUDE_CODE_EXECUTABLE`. The token goes in `ANTHROPIC_AUTH_TOKEN`, never in `ANTHROPIC_API_KEY` (D-126).
- `model`: the assistant's model server, an `http` or `https` address. The model list is read from it when setup runs. The model name and the key's variable name are kept in `state/productivity/omp`. Setup takes the name of the variable that holds the key, never the key (`--model-key-env`).
- `hosts`: names the agent may reach, in addition to the ones the gateway knows. Each is a host name, or `localhost:PORT`. A bare `localhost` is refused, because it would open every port on the Mac.
- `isolation`: `"container"` runs the agent in a container instead of the sandbox. Podman on Linux, Apple's `container` on a Mac. Leave it out for the sandbox, which is the default. See "Containers".
- `command`: needed only for an agent the gateway does not know. It is refused for `bob`, `claude` and `assistant`.

The known agents' hosts are: Bob, `api.us-east.bob.ibm.com`, `bob.ibm.com` and `iam.cloud.ibm.com`; Claude, the host of `ANTHROPIC_BASE_URL` (else `api.anthropic.com`); the assistant, the host of its model. An agent cannot reach any other host unless you add it under `hosts`. A host that works in a container and fails under the sandbox with `fetch failed` or `ENOTFOUND` needs adding.

Two agents in one project share its folder. To keep their edits apart, tick **Separate worktree** when you start the second session. The gateway makes a sibling folder on its own branch, under the sandbox only. It never merges the branch; merge it yourself.

### Programs

Setup finds each program once and stores its full path in `state/programs.json`, with the paths the sandbox must read for it. The gateway never searches `PATH` at start. An agent whose program is not in that file is an error that says to run `setup`. A program outside the projects folder and the state folder is required. The sandbox program is `srt` (`@anthropic-ai/sandbox-runtime`, tested with 0.0.83), and it needs Node 22.21 or later.

### The sandbox

Each agent runs under `srt`, Anthropic's sandbox runtime, which uses the macOS Seatbelt profile. This is the default, and it is a weaker boundary than a container: the agent has the same user and the same kernel as the gateway (D-122). What is fixed:

- The agent reads its project folder, its own home folder (`state/homes/<id>`), and the paths its program needs. It cannot read your home folder, other projects, the state folder, `/tmp` or `/var/folders`.
- **Everything else on the Mac stays readable**, such as `/etc`, `/Library`, `/usr`, `/opt` and other disks under `/Volumes`. No setting denies more. Do not keep secrets there.
- It writes only its project folder and its home. `.git/hooks` and `.git/config` are never writable by the agent (D-171). An agent cannot make a repository of its own.
- It reaches only the hosts above. Git has no network. A push reaches only the git hosts in `advanced.git.hosts`, while it runs.
- Ports: an agent reaches the local ports it uses and no other. The gateway's MCP proxy and the assistant's model server are opened by port, `localhost:PORT`. This is set in code for each agent, not in the file (D-175). Bob and Claude Code keep every local port, because each opens a listener of its own; that setting is removed when their probe passes. A config file from before this build may still say `allowLocalBinding`; the conversion says what changes.

A setting cannot loosen the fixed part. The sandbox is not a container, and a flaw in it, or in anything an allowed host or path gives access to, is inside the boundary. Use `isolation: "container"` for work that must not reach the Mac at all.

When a turn fails inside the sandbox, the symptom says what to change:

| Symptom in the turn | Cause | What to do |
| --- | --- | --- |
| `fetch failed` or `ENOTFOUND` for a host | host not allowed | add it under `hosts` |
| `Operation not permitted` reading a path | a folder the tool needs is not readable | add its narrowest folder under `advanced.agents.<id>.read` |
| `listen EPERM 127.0.0.1` | the program opens a port of its own, which only Bob and Claude Code may do. `hosts` does not change this: it opens a port to connect to, not to listen on | run that server outside the agent and add it to the gateway's MCP list, or add `localhost:PORT` under `hosts` for the agent to reach it |
| `x509` or a trust error, in Go | the macOS trust service is closed to the sandbox | avoid Go in the sandbox, or use a container (D-122 has the trade-off) |
| `git clone` or `git init` denied in the agent | by design (D-171) | the gateway creates and pushes the repository |

Changes apply at the next start of the agent. Stop the project's agent, or wait for its idle stop, then send a prompt.

Builds that download packages need their registry under `hosts`: for example `registry.npmjs.org`; `pypi.org` and `files.pythonhosted.org`; `proxy.golang.org` and `sum.golang.org`; `crates.io`, `index.crates.io` and `static.crates.io`. Rust in your home folder also needs `~/.cargo/bin` and `~/.rustup` under `read`, written as full paths. Every host you add is a place that the agent, and any install script it runs, can send data to.

### Containers

An agent with `"isolation": "container"` runs in one container per project. The assistant cannot: it runs under the sandbox only. An agent in a container gets no gateway MCP tools (D-178). The steps below were run on Apple silicon with Apple's `container` 1.7.0; Linux with Podman is **verify**.

1. On a Mac, start Apple's service once: `container system start`, then `container system kernel set --recommended` (it downloads a kernel).
2. Build the image. `deploy/bob-project.Containerfile` (**verify**) builds Bob's: `podman build -t acpcode-bob:2.0.9 -f deploy/bob-project.Containerfile deploy`. For Apple's `container`, move it over: `podman save --format oci-archive -o <file> localhost/acpcode-bob:2.0.9`, then `container image load --input <file>`.
3. In the config set `agents.bob.isolation` to `"container"` and `advanced.container.image` to the full name, `localhost/acpcode-bob:2.0.9`. A short name is taken as a Docker Hub name.
4. On a Mac also set `advanced.container.dns` to your Mac's own resolver: the first IPv4 nameserver that `scutil --dns` prints. The default resolver of Apple's containers did not answer (D-081).
5. Run `setup`, which finds the container tool, then `doctor`.

A container cannot reach the Mac's `127.0.0.1`, so an MCP server that Bob itself starts from its own files cannot be on the Mac's loopback.

Each running Bob container adds about 800 MB of memory. A cold start takes about 2.4 s, and longer when several start at once. `limits.idleSeconds` stops unused ones sooner.

When a container does not start: check `container system status`, and that `container image list` shows the full name. `fetch failed` inside it means `dns` is wrong. A container left after a crash blocks the next start: find it with `container list --quiet` and remove it with `container delete --force acpcode-<projectId>`. Do not run `container inspect` or `container list --format json`: they print environment values, keys included.

## `advanced`

Everything here is optional. Setup never writes it. Each key is checked the same way whether it came from setup or from you.

| Key | What it does |
| --- | --- |
| `push` | Push notifications to phones: `keyFile` (the APNs `.p8`, owner-only), `keyId`, `teamId`, `topic`. The gateway refuses to start on a key readable by others. See `docs/PUSH-TESTING.md`. |
| `connector` | The public connector for Claude: `enabled`, `publicOrigin`, `port` (default 8789), `allowedOrigins`, `pairingTimeoutSeconds`, `limits`. Off by default. See below. |
| `git` | `hosts`: the hosts a git remote and a stored git credential may name, and the only network a push gets (default `["github.com"]`). Credentials are set from the app; their tokens are stored in the state folder and never read back. |
| `limits` | `idleSeconds` (30 minutes), `stallSeconds` (600), `approvalTimeoutSeconds` (12 hours), `maxAgentsTotal`, `maxConnectionsPerIdentity`, `eventRetentionDays` (off by default). |
| `builder` | `path` of the Agents project, and the `node` and `python` programs it uses. "Build with an agent" in Routines writes there; tool code must be a Node or Python program with no packages to install. |
| `stateDir` | The state folder, when it should not sit beside the config. Absolute. |
| `moreProjects` | More folders that may hold projects. None may be your home folder or a folder above it. |
| `productivity` | The Productivity workspace: `workspace`, `timezone`, `workingHours`, `earlyBefore`, `refreshSeconds`, `proposalRetentionDays`, `runners`. Turned on by listing `assistant` as an agent. `runners` adds more harnesses after their proof (see below). |
| `ports` | `listen` (default 8788, the phone listener on this Mac) and `proxy` (default 8790, the MCP proxy). Both are loopback. |
| `container` | For agents with `isolation: "container"`: `image`, `dns`, `uid`, `gid`. |
| `agents.<id>` | Per agent: `name` (shown in the app), `env` (more variable names to pass), `read` (more paths it may read), `image` (container image). |
| `testHost` | Runs agents with no sandbox. Only for tests on a machine you trust. |

### Productivity

Listing `assistant` turns Productivity on. It cannot be turned off again once its workspace project exists: `setup` refuses to remove the assistant. The workspace is one project, and it runs only the two assistant agents: `assistant` (no shell) and `assistant-shell` (the shell, which setup adds). In a Productivity session, "Allow shell commands" is a switch that picks the shell agent for that session. Each session starts off.

- Tools come from the gateway's MCP servers (see "Tools and approvals"). The agent gets the gateway's proxy and nothing else.
- Tasks: the gateway keeps its own task list, so Tasks works with no server. A server can be used for tasks or for the calendar instead. Open the server in the app, choose "Use for tasks" or "Use for calendar", check the preview of what the gateway would read, and approve it with Face ID. The mapping is kept by the gateway.
- Claude Code may run in the workspace only after `gateway/bin/acpcode-gateway --config <file> harness probe <runner>` has recorded a pass for each check on the installed version (D-164). Add it under `productivity.runners` first.

## Phone access

The phone never talks to the gateway directly. It goes through a proxy on the Mac, which holds the public name and the certificate. Set `address` in the config to that name and port. The examples use Caddy:

1. Point a DNS name at your public address, and forward public TCP 8443 on your router to the Mac. Never forward the gateway's own ports (8788, 8789, 8790).
2. Make the phone's client certificate: `scripts/make-client-cert.sh <phone-name>`. It writes `<phone-name>.p12` and `ca.pem` to `secrets/client-ca`, which git ignores, and prints the passphrase once. Move the `.p12` to the phone, for example with AirDrop. The app asks for it with "Add certificate (.p12)".
3. Copy `deploy/Caddyfile`. Change `agent.example.com` to your name, and point `trust_pool` at your copy of `ca.pem`, which your user must be able to read. It forwards to `127.0.0.1:8788` and requires the client certificate (mutual TLS).
4. If you do not use the connector, delete the `import Caddyfile.connector` line. If you do, copy `deploy/Caddyfile.connector` beside it.
5. The phone's site needs a public certificate for its name. With only 8443 forwarded, Caddy cannot use its usual port 80 or 443 checks, so give it a DNS challenge, as the connector's site has (**verify**).
6. `caddy validate` the file, then start Caddy. `deploy/launchd/dev.acpcode.caddy.plist` runs it as your user, not as root.

Test the phone's site with a request without a certificate. The TLS handshake must fail. An HTTP status means the site accepted the connection, and that is a fault.

### Connector

`advanced.connector` lets Claude reach the gateway from the internet. It is a second listener, separate from the phone's, on `127.0.0.1:8789`. It asks for no client certificate, because Claude cannot present one. It serves six paths: `/.well-known/oauth-protected-resource`, the same with `/mcp` after it, `/.well-known/oauth-authorization-server`, `/authorize`, `/token` and `/mcp`. Everything else is 404. Caddy also forwards `/register`, which the gateway does not serve. A grant is made when you approve a pairing on the phone, and you can revoke each one there. A grant reaches only the projects and sessions it names, and never the Productivity workspace (D-142). A prompt it sends to a session set to **Act without asking** runs tools with no prompt on the phone.

1. Give it its own DNS name. It shares public port 8443 with the phone's site, and Caddy tells them apart by name.
2. Its certificate comes from a DNS provider, so no port 80 or 443 is needed (D-100). Build Caddy with your provider's module: `xcaddy build --with github.com/caddy-dns/<provider>`. In `deploy/Caddyfile.connector`, replace `PROVIDER` with its name.
3. Put `CADDY_DNS_API_TOKEN=...` in a private file (mode 600) outside the repository, which the Caddy LaunchAgent loads. Never put it in the repository or a chat. Set `CONNECTOR_HOST` to the connector's name in the plist.
4. Set `advanced.connector` to `{"enabled": true, "publicOrigin": "https://<connector name>:8443"}`. Check it with `acpcode-gateway --dry-run`, restart the gateway, and reload Caddy. Whether Claude accepts a port other than 443 is **verify** (probe 7.0).
5. From outside your network, check: the metadata path gives 200, `/admin` gives 404, a `POST` to `/mcp` with no token gives 401.

To turn it off: revoke the grants on the phone, set `enabled` to `false` and restart, then remove the `import` line and reload Caddy. Delete the DNS token if nothing else uses it.

## Pairing and phones

`acpcode-gateway pair` makes a one-time code. When the phone offers its key, both show six digits. The phone and the Mac both show the digits, and you type `yes` only when they match. The phone then gets its token and its own key, and both are stored in one step. The digits protect the Mac from a wrong phone. They do not protect the phone from a false gateway: TLS and the client certificate do that (D-177). The code works once for five minutes, and it is refused on a terminal-less run unless you add `--force`.

`devices` lists the phones and whether each can approve changes. `devices remove <id>` removes one: it stops connecting, its key stops approving, and the running gateway closes its connections.

Phones paired with the old format keep working after conversion.

## Tools and approvals

- Each tool of a server is **Off**, **Ask** or **Allow**, in the app's Tools screen, or with `tool-rule` on the Mac (called `off`, `asks` and `runs` there). A tool nobody has looked at asks. Allow asks one question first: does it only read, or can what it does be undone? A tool that sends or cannot be undone cannot be set to Allow (D-178).
- A server is on or off for new sessions. Switching it on does not let its tools run: their choices decide that.
- The gateway checks each server at start and every 5 minutes. It lists the tools and calls none. A server marked `sandbox: "none"` is not checked and reads as unknown.
- A search or read call sends its text, such as a question or a file name, to the server's host. A model that has read private content can put it in that text. Allow lets this happen without asking.
- You add a server from the app (signed with Face ID), or on the Mac: `printf '%s' '{"name":"Docs","transport":"http","url":"https://learn.microsoft.com/api/mcp","defaultEnabled":false}' | acpcode-gateway mcp-server put`, then `acpcode-gateway mcp-server sync <id>` to read its tools. Secrets go in the entry's `headers`, never in the URL.
- The gateway gives an agent only its own list of MCP servers, through the proxy. Addresses, commands and secrets never reach the agent or the phone. A coding session whose agent cannot reach the proxy gets no gateway tools at all.
- Each session has its own **Act without asking** setting, off by default. It applies to that session only, and nothing remembers it. The project-wide switch is gone (D-179).
- A project with its own `.bob/mcp.json` servers says so on its screen. Bob reads that file itself.

## Other commands on the Mac

These are not in `help`. They are for the Mac admin and for tests. For a config other than the default, put `--config <file>` before the command.

| Command | What for |
| --- | --- |
| `mcp-server list`, `put`, `delete`, `sync` | MCP servers the gateway gives agents. `put` reads one JSON entry on stdin; secrets go to the state folder, never to stdout. |
| `mcp-server mapping put`, `delete` | How the gateway reads a server's tasks or events, when you prefer a file to the app. |
| `tool-rule list`, `set` | The tool rules, from the Mac. |
| `routine put` | A routine's files and schedule. |
| `harness probe`, `list` | The proof of a harness for Productivity. |
| `new-token <device> <identity>` | Makes a token and an entry for the old format's `tokens` list. Use `pair` for a phone. |
| `revoke-token <id>` | Refuses one token at once, without editing the config. |
| `enrol-device`, `device-key list`, `revoke` | Give a phone's key the right to sign changes, or take it away (D-161). `pair` does this for a new phone. |

## Old format

A file with `runners`, `runner`, `listen`, `tokens` or `files` is the old format. The gateway reads it for one release and then stops. To convert it, run `setup`. It shows every change, writes the new file, and keeps the old one as `config.json.backup-<UTC time>` beside it (mode 600). Notes say what did not carry over. Read them before you answer yes. A file that setup cannot convert without losing a setting stops with the key's name, and the old file keeps working.

## Updating the gateway

A new version may change the database the first time it starts, and an older version cannot open it after that.

1. Stop the gateway. Its projects' agents stop with it. A login item starts it again, so unload that first: `launchctl bootout gui/$(id -u)/dev.acpcode.gateway`.
2. Copy to a folder outside the repository: the config, the old program, and `state/gateway.db`, `gateway.db-wal` and `gateway.db-shm` (the last two may be absent).
3. Build and install the new program. A login item must start a program outside the source folder, or a build replaces the running one.
4. Run `acpcode-gateway --dry-run`, start it, and run `acpcode-gateway doctor`.

To go back, stop the gateway, delete the three database files, copy your saved ones back with the config, and start the old program.

From a version with `runners` and `tokens`, read [SETUP.md](SETUP.md), section 6: some settings change behaviour.

## Troubleshooting

- `doctor` names most faults with the fix.
- The gateway's audit log is one JSON line per event on its standard error. Names and counts are logged; prompts, tool output, tokens and secret values are not.
- A phone that cannot connect: check `address`, the proxy's certificate and `devices`.
- An agent that will not start: check `doctor`, then the program's path in `state/programs.json`. Run `setup` again to find it once more.
