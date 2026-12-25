# Productivity setup: one command on the gateway, one screen in the app

Status: approved by the owner on 2026-12-25 ("build out the setup command and message"). Phase 28, D-172.
Read with `productivity-area-plan.md` 4.5.

## 1. The problem

The Productivity tab shows only when the gateway's config has a `productivity` block. Today that block is written by hand, with two runners, a folder and several paths, and the app hides the tab without a word. After that, `omp` still fails with "No model selected", because its model files must be put into a home folder that exists only after a restart.

## 2. Rules

- Setup happens on the gateway machine only. No socket method reads or changes the config (D-172). The app shows what to do and never sends anything.
- The command never prints, stores or takes as an argument a key or token. A key is named by its environment variable.
- The command changes nothing until the person agrees, keeps a backup, and never writes a config that the gateway would refuse.
- It never touches another runner, the shared `runner` block, tokens or limits.
- Standard library only.

## 3. The command

`acpcode-gateway --config <file> productivity setup [flags]` and `acpcode-gateway --config <file> productivity status`.

| Flag | Default |
| --- | --- |
| `--model-url <url>` | Required, unless model settings are already saved or `--no-model` is given. `http` or `https`, a host, an optional port, a path (normally `/v1`). No user name, query or fragment |
| `--model <id>` | The only model the server lists. With several, the command prints them and stops |
| `--model-key-env <NAME>` | None: the server needs no key |
| `--secrets-file <path>` | None: the key comes from the gateway's own environment |
| `--no-model` | Skips the model part |
| `--workspace <folder>` | The stored workspace, else `<first root>/productivity` |
| `--omp`, `--srt <path>` | From a runner already in the config, else `PATH` |
| `--allow-read <path>` | Repeatable, added to the paths the command works out |
| `--timezone <name>` | The system's, from the `/etc/localtime` link |
| `--working-hours HH:MM-HH:MM` | `09:00-17:00` |
| `--early-before HH:MM` | `08:00` |
| `--proxy-port <n>` | The first of 8790 to 8799 that the config does not use and that is free |
| `--dry-run` | Shows the change and writes nothing |
| `--yes` | Does not ask. Needed when the input is not a terminal |

### 3.1 Steps

1. Read the config file (links followed; the real file is the one written). It must load as it is; if not, print the errors and stop.
2. When `productivity` is present and no model flag was given: say it is already on, change nothing, exit 0. With `--model-url`: save the new model settings, and when a workspace omp runner does not allow the new host or does not pass the key variable, add them to that runner, with the same preview, question, check and backup. The list is widened where it stands, also in the runner's own `runner` block. The question comes too when only the model settings change. Nothing else changes, and flags that only a first setup uses are named as not applied.
3. Read the projects from `<stateDir>/gateway.db`, if it exists, without migrating it (`store.PeekProjects`). A stored workspace fixes the folder and the runner id. A project that overlaps the chosen folder is refused, because the gateway would refuse to start.
4. Find `omp`, `srt` and `omp`'s interpreter (its `#!/usr/bin/env <name>` line). `omp --version` must answer 19.x within 10 s, because the gateway starts no other version (D-146).
5. Work out `allowRead`. Under `srt` the user's home is unreadable, so each program inside the home needs its folder: the folder it was found in, and the folder that holds the outermost `node_modules` of its real path (bun lists it to find its modules; without it omp exits at start, RESULTS 2026-12-25), or the folder of the real file when there is none. A path outside the home needs none. The home itself, a parent of it, a project root, the state folder, key folders (`.ssh`, `.aws` and the like) and a whole personal folder (`Documents`, `Library`, `.config` and the like) are never added. A folder the command worked out that holds `.git` or `.env`, also one level down, is refused unless the person names it with `--allow-read`. A version manager's shim or a shell wrapper is refused, because the sandbox cannot follow it to the real program.
6. Model server. `127.0.0.1` and `::1` become `localhost`; a name that is one of this machine's own addresses becomes `localhost` too, because `srt` blocks this Mac under any other name (RESULTS 2026-11-27). An `https` address under another name of this Mac is refused, because its certificate does not name `localhost`. Another IP address is refused with the reason: the sandbox allows host names only. `GET <url>/models` with an 8 s limit, no redirects, 1 MiB at most, and the key from the named variable when it is set in this shell. If the list cannot be read, `--model` is needed. A key sent over `http` to another machine gets a warning.
7. Build the new config: section 3.2. Check it with `config.Validate`, also in a dry run. Show what is added, ask, then make the folder, check again, back up, and replace the file. If any step fails, the folder this call made is removed (only while empty) and the config is as it was.
8. Save the model settings (section 4). They come after the config, so a config that could not be written leaves the old model; if they cannot be saved, the old config is put back. Then print the next steps: restart the gateway, set the key variable where it starts (when there is one), reopen the app, add MCP servers in the app.

### 3.2 The config change

- A config with one `agent` block is moved to the `runners` form first: `agent` becomes `runners.default` with every key it had, `runner.image` becomes `runners.default.image`, and `defaultRunner` is `default`. The id `default` is what the stored projects already use.
- `runners.assistant` and `runners.assistant-shell` are added: `name`, `command` `[<omp>, "acp"]`, `envPassthrough` (`PATH`, `LANG`, and the key variable), `secretsFile` when given, `allowedDomains` (the model host), `allowRead` when needed, and their own `runner` block `{kind: "srt", srt, allowLocalBinding: true}`. An id that exists and already is a valid workspace runner is kept, with the model host and the key variable added when they are missing. An id that is something else is refused by name.
- `defaultRunner` is written when it was left out, with the one runner the config had.
- `productivity` is added with the values above, `refreshSeconds` 900 and `proposalRetentionDays` 7.
- Every other key, its order and its number text stay. The file is written with two-space indentation, in the same folder by a temporary file, fsync and rename, with its old permissions. The backup is `<file>.backup-<UTC time>`, mode 0600, never over an existing file. If the file changed since it was read, nothing is written.

### 3.3 `status`

Prints one line for each, with `ok` or what to do: the block, the workspace folder, both programs and omp's version, the model settings, whether both runners may reach the server and get the key variable, whether the agent put something in its home that stops the settings, the key variable's name (never whether it has a value in another process), and whether the running gateway started before the config last changed (`gateway.pid` is older than the config), which means a restart is needed. Exit 0 when nothing is left to do, else 1. It never opens a socket and never migrates the database.

## 4. Model settings (package `internal/ompmodel`)

The command saves `models.yml` and `config.yml` in `<stateDir>/productivity/omp/` (folder 0700, files 0600). They are JSON, which is valid YAML and what the live test gateway already uses. They name the key's variable and never hold a key. A server with no key uses omp's `auth: "none"`.

At each start of an `omp` agent in the workspace, before the process starts, the gateway copies both files into `<home>/.omp/agent/`, through `os.Root` of the home and full paths (opening a folder that an agent replaced by a FIFO would wait for ever), by temporary file and rename. With no saved settings it does nothing, so a home that was filled by hand stays as it is. A copy that fails stops the start (`agent_error`, reason `omp_model`). So the agent cannot keep a change to its own model settings.

## 5. `initialize`

`_meta["acpcode/gateway"].productivity` is `"on"` or `"off"`, always present from this version on. `extensions` is unchanged. An app that finds no field knows the gateway is older.

## 6. The app

- `GatewayInfo.productivityState`: `.on`, `.off`, `.unknown` (no field and no `productivity` extension). The extension alone also means on. It is kept in the saved gateway copy.
- **Tab.** On: as today. Off: the tab shows and opens "Productivity is off". Unknown: no tab, as today. "Hide this tab" hides it for that server on this device while it is off; it comes back by itself when Productivity is on.
- **Screen.** One sentence on what Productivity does. "It is turned on from the gateway machine", and why in one line. The command with a Copy button, with the placeholders `CONFIG_FILE` and `MODEL_SERVER_ADDRESS` (angle brackets would be redirections when pasted). What happens next: restart, then reconnect. "Check again" reconnects and asks again; no answer says "Can't reach the gateway", never "Still off". "Hide this tab". No approval, no request is sent.
- **Settings**, Agent section: a Productivity row with On, Off, or "Update the gateway". Off opens the same screen, with "Show the tab" when it is hidden.
- When it turns on while the screen is open, the tab shows Today.
- Nothing on screen needs the workspace while it is off: badges, the side column's area and deep links behave as they do today.

## 7. Not built

Changing time zone, hours or mappings in the app; restarting the gateway; installing `omp` or `srt`; Linux.
