# Set up the gateway on your Mac

This page takes you from nothing to a phone that can use the coding agents on your Mac. To update a gateway you already run, read section 6 first. Every setting is in [REFERENCE.md](REFERENCE.md).

The outputs shown come from real runs of the gateway on macOS. Your paths and names will differ.

## What you need

- A Mac (the runs were on Apple silicon with macOS 27), and Go 1.26 or later to build the gateway.
- At least one agent. Install it with the command `setup` prints when it does not find it:
  - Bob: `npm install -g @ibm/bob@2.0.9`, and a `BOB_API_KEY` in a private file.
  - Claude Code: `npm install -g @agentclientprotocol/claude-agent-acp`, which needs the `claude` CLI (`npm install -g @anthropic-ai/claude-code`), and its settings in a private file.
  - The assistant for Productivity: `npm install -g @oh-my-pi/pi-coding-agent@19`, and a model server that speaks the OpenAI API.
- The sandbox program: `npm install -g @anthropic-ai/sandbox-runtime`. Each agent runs inside it.
- Node.js 22.21 or later, for the sandbox.
- This repository on the Mac (clone it). The gateway and the app are built from it.
- The ACP Code app on the phone: open `ACPCode.xcodeproj` in Xcode and run the `ACPCode` scheme on your phone, or see [TESTFLIGHT.md](TESTFLIGHT.md).
- An HTTPS address at which the phone reaches the Mac: a proxy with a certificate. Set it up before you pair, as in [REFERENCE.md](REFERENCE.md), "Phone access". Without an address in the config, `pair` refuses.

A key file is a private file (mode 600) of `NAME=value` lines, outside the projects folder. Setup asks for its path. Use one: a gateway started at login has no shell variables.

## 1. Build and install the gateway

From the folder of the repository:

```bash
cd gateway
go build -trimpath -o bin/acpcode-gateway ./cmd/acpcode-gateway
```

Copy `bin/acpcode-gateway` to a folder on your `PATH` that is not inside your projects folder, for example `/usr/local/bin` (this may need `sudo`). An agent can write inside the projects folder, so a program kept there could be replaced. Setup refuses to start the gateway at login from such a copy.

## 2. Run setup

```bash
acpcode-gateway setup
```

Setup finds the agents on this Mac. If none is installed it says which to install and stops:

```
Coding agents the gateway can run:
  bob        Bob (IBM Bob Shell): not installed here. To add it, install IBM Bob Shell with: npm install -g @ibm/bob@2.0.9
  claude     Claude Code: not installed here. To add it, install the Claude Code adapter with: npm install -g @agentclientprotocol/claude-agent-acp
  assistant  Assistant (oh-my-pi 19, for the productivity area): not installed here. To add it, install oh-my-pi version 19 with: npm install -g @oh-my-pi/pi-coding-agent@19
No agent is installed on this Mac, so there is nothing for the gateway to run. Install one of them as shown above, then run setup again.
```

Once an agent is installed, setup asks for the projects folder, which agents to use, the address phones use and the rest. It shows the new file and asks before it writes. Every answer can be given as a flag for a script. Run `acpcode-gateway setup -h` to see them.

With the assistant, setup shows the file it will write. This is from a real run:

```json
{
  "version": 2,
  "projects": "/Users/you/acpcode/projects",
  "agents": {
    "assistant": {
      "model": "http://localhost:8000/v1"
    }
  }
}
```

Setup writes the config to `~/.acpcode/config.json`, the phones list and the program paths to `~/.acpcode/state/`, and the assistant's model settings beside them. Run setup again at any time to change an answer.

## 3. Start the gateway

```bash
acpcode-gateway
```

With no command it runs. Leave it running and use a second terminal for the next steps. Setup can also start it at login. It writes a LaunchAgent file only when you answer yes, and then prints the `launchctl` line for you to run. It does not run that line itself.

## 4. Pair a phone

Run this in a terminal on the Mac, with the gateway running:

```bash
acpcode-gateway pair --name "My iPhone"
```

It shows a QR code and one line of text. In ACP Code on the phone, scan the code or paste the line. The phone then shows six digits, and the Mac asks you to check them:

```
Phone name: "My iPhone"
Does the phone show 137 770? Type yes to connect it:
Paired My iPhone. It can connect now and approve changes.
```

Type `yes` at the question. The Mac then prints the last line. If the digits differ, type anything else: nothing is saved. The code works once and for five minutes. Pair needs a terminal: when its output or input is not one, it refuses unless you add `--force`, because the code is the way in.

## 5. Check the setup

```bash
acpcode-gateway doctor
```

It prints one line for each check, and exits with 0 when all of them pass. This is what it printed on a Mac where the model server was not running, the gateway was stopped and no phone was paired yet:

```
ok     The config is in the short format
ok     The config loads
ok     Agent assistant: its program is there and outside the projects
ok     The sandbox (srt) runs a command
FAULT  The model server at http://localhost:9/v1 does not answer. Start the server, then run doctor again.
ok     The workspace folder is there
FAULT  The gateway is not running. Start it with: acpcode-gateway (or log in again, if you chose to start at login).
note   no address is set: only this Mac can reach the gateway
FAULT  No phone is paired, so nothing can connect. Pair one with acpcode-gateway pair, then run doctor again.
3 problems found. Fix them, then run doctor again.
```

Each `FAULT` line says what to do. After a pairing the phone line reads `ok     Phones paired: 1. Able to approve changes: 1.`

To see the phones: `acpcode-gateway devices`:

```
ID                           NAME                   PAIRED                 CAN APPROVE CHANGES
test-phone-3985              Test phone             2026-12-27T22:50:54.705Z yes
```

## 6. Update from an older version

Read all of this first. **The new program changes the database the first time it runs, and an older version cannot open it after that.** So copy your files before you start it.

1. Stop the old gateway. If a login item starts it, unload that first, or it starts again: `launchctl bootout gui/$(id -u)/<label>`. The label of the item in the old guide was `dev.acpcode.gateway`.
2. Copy to a folder outside the repository: your config file; `gateway.db`, `gateway.db-wal` and `gateway.db-shm` from its `stateDir` (the last two may be absent); and the old program. If your login item starts the program from `gateway/bin`, the build in step 3 replaces it, so copy it first.
3. Build and install the new program (step 1). Update the app on the phones.
4. Convert the config: `acpcode-gateway setup --config <your config file>` (without `--config`, only `~/.acpcode/config.json` is read). Setup shows the changes and the new file, and writes nothing until you answer. With the assistant it also asks for the model server's address. It keeps your old config beside it as `<file>.backup-<UTC time>`. It does not copy the database. Read every change. For example:

   ```
   These things change:
     - omp reaches only its own ports on this Mac now (the MCP proxy and its model server), not every port as before
     - omp: "localhost" opened every local port and is not carried; only the ports named as localhost:PORT stay open
   ```

   - If the old file has `"trustProxy": true`, give the address. If it does not, leave the address empty, and add it with a second run once the proxy is in place.
   - If your own login item loads your keys, answer **no** to replacing it. Or move the keys into key files first.
5. Start it with `acpcode-gateway --config <your config file>`, or load your login item again. Then run `acpcode-gateway --config <your config file> doctor`. `pair` and `devices` take the same `--config`. If setup or doctor says others can read the state folder, run `chmod 700` on it and restart.

The old format, with `runners` and `tokens`, is still read for one release, but the changes below happen either way.

**What changes**

- Projects and sessions set to act without asking ask again. You turn it on per session. The project switch is gone.
- A tool of a gateway MCP server that you never set now asks you (before, it could be off). Tools you set to Off or Allow stay so.
- The app's own MCP server list is no longer used. The app's Tools screen lists those servers, each with **Move to the gateway**. You type their secrets again, and the phone must be able to approve changes. Agents in containers get no MCP tools.
- Signed file links (the `files` block) are removed. Remove the files site from your proxy.
- Phones keep connecting. A phone whose key you enrolled before (`enrol-device`) still approves changes. Any other shows `no` under `CAN APPROVE CHANGES` in `devices`: pair it again.

**To go back:** stop the new gateway and unload its login item. Put your old config file back. Delete `gateway.db`, `gateway.db-wal` and `gateway.db-shm`, then copy your saved ones back. Restore your login item from the copy setup kept beside it, if it replaced it. Start the old program. What you did since the update is lost.

## 7. Take a phone away

```bash
acpcode-gateway devices remove test-phone-3985
```

`devices remove` asks first. With `--yes` it does not ask, and prints:

```
Removed test-phone-3985. The running gateway (pid 40178) was told to reload, and has closed its connections.
```

The phone stops connecting at once, and its key stops approving changes. The app keeps its saved server until you delete it on the phone.

## If something is wrong

- `doctor` names the problem and the fix.
- The gateway writes one line of JSON per event to its log: start it in a terminal, or look where your LaunchAgent writes its output.
- Anything not covered here is in [REFERENCE.md](REFERENCE.md).
