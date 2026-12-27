// One choice per tool (D-178, stage 4.1): a new or changed tool asks, the owner chooses off, ask or
// allow, and a sending tool can never be allowed. The phone's own MCP list is ignored and counted,
// and no agent input holds an address, a header or a variable value of a gateway server, on the
// host runner and on a container runner (fake podman).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { existsSync, mkdirSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer as netServer } from 'node:net';
import { auth, connect, FAKE_AGENT, gatewayCommand, makeDirs, rawConfig, rpc, spawnGateway } from './helpers.mjs';

const FAKE_PODMAN = fileURLToPath(new URL('./fixtures/fake-podman.mjs', import.meta.url));
const HEADER_SECRET = 'SECRET-HEADER-8812';
const ENV_SECRET = 'SECRET-ENV-8813';
const CMD_SECRET = 'SECRET-CMD-8814';

// A fake MCP server with a read tool and a sending tool.
async function fakeMCP() {
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const msg = JSON.parse(body);
    if (msg.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let result;
    if (msg.method === 'initialize') {
      result = { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fake-mail', version: '1' } };
    } else if (msg.method === 'tools/list') {
      result = {
        tools: [
          { name: 'read_mail', description: 'read mail', inputSchema: { type: 'object', properties: {} } },
          { name: 'send_mail', description: 'send mail', inputSchema: { type: 'object', properties: {} } },
        ],
      };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, close: () => new Promise((r) => srv.close(r)) };
}

function freePort() {
  return new Promise((resolve, reject) => {
    const s = netServer();
    s.unref();
    s.on('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });
}

// The admin command against the gateway's config file, as the Mac admin runs it.
// Async on purpose: the fake MCP server lives in this process, and a blocking spawnSync would stop it
// from answering the sync (the call would wait until its timeout).
function admin(h, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', h.configFile, ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (status) => resolve({ status, stdout, stderr }));
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

// The real sandbox, when the environment names it: these runs are opt-in, as the Go live srt tests are.
const SRT = process.env.ACPCODE_TEST_SRT;

// A gateway with the proxy port set. runner 'host' lets the agent reach loopback; 'podman' uses the
// fake container runner, which cannot reach the gateway's loopback (so the agent gets no server).
// Under the real srt, 'srt-ports' is an agent that gets the proxy's port only (D-175), 'srt-local' an
// agent with every loopback port (a command named bob), and 'srt-closed' that agent without it.
// 'host-port-taken' is the host runner with the proxy's port already in use.
async function boot(runner = 'host') {
  const dirs = await makeDirs();
  const recDir = join(dirs.base, 'rec');
  const boxDir = join(dirs.base, 'box');
  mkdirSync(boxDir, { recursive: true });
  const port = await freePort();
  const overrides = { mcpProxyPort: port, agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_RECORD_DIR', 'FAKE_PODMAN_DIR'] } };
  if (runner === 'podman') overrides.runner = { kind: 'podman', image: 'fake-image:1', podman: FAKE_PODMAN };
  let record = recDir;
  let config = null;
  if (runner.startsWith('srt')) {
    // The sandbox hides the home folder and the temp folder, and lets the agent write only its project.
    record = join(dirs.project, '.rec');
    const read = [dirname(dirname(realpathSync(process.execPath))), '/opt/homebrew', dirname(FAKE_AGENT)];
    overrides.runner = { kind: 'srt', srt: SRT, allowedDomains: ['example.test'], allowRead: read };
    if (runner === 'srt-ports') {
      // Only a version 2 file gives an agent the proxy's port alone (D-175).
      const state = join(dirs.base, 'state');
      mkdirSync(state, { recursive: true, mode: 0o700 });
      writeFileSync(join(state, 'programs.json'), JSON.stringify({ version: 1, programs: { srt: { path: SRT } } }), { mode: 0o600 });
      writeFileSync(join(state, 'devices.json'), JSON.stringify({ version: 1, devices: rawConfig(dirs.root).tokens.map((t) => ({ ...t, scope: 'full' })) }), { mode: 0o600 });
      config = {
        version: 2,
        projects: dirs.root,
        agents: { echo: { command: [process.execPath, FAKE_AGENT], hosts: ['example.test'] } },
        advanced: { stateDir: state, ports: { listen: 0, proxy: port }, agents: { echo: { read, env: ['ACPCODE_TEST_RECORD_DIR'] } } },
      };
    } else {
      const bin = join(dirs.base, 'bin');
      mkdirSync(bin, { recursive: true });
      symlinkSync(process.execPath, join(bin, 'bob'));
      overrides.agent.command = [join(bin, 'bob'), FAKE_AGENT];
      read.push(bin);
      overrides.runner.allowLocalBinding = runner === 'srt-local';
    }
  }
  config ??= rawConfig(dirs.root, overrides);
  const configFile = join(dirs.base, 'config.json');
  let taken = null;
  if (runner === 'host-port-taken') {
    taken = netServer();
    await new Promise((r) => taken.listen(port, '127.0.0.1', r));
  }
  const gw = await spawnGateway(config, { env: { ACPCODE_TEST_RECORD_DIR: record, FAKE_PODMAN_DIR: boxDir }, configDir: dirs.base });
  const h = { dirs, recDir: record, configFile, gw, runner, port, cleanup: async () => { await gw.stop(); taken?.close(); await dirs.cleanup(); } };
  return h;
}

const calls = (h) => (existsSync(join(h.recDir, 'calls.jsonl')) ? readFileSync(join(h.recDir, 'calls.jsonl'), 'utf8') : '');

async function setupMail(h, mcp) {
  const put = await admin(h, ['mcp-server', 'put'], JSON.stringify({
    name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true,
    headers: [{ name: 'X-Api-Key', value: HEADER_SECRET }],
  }));
  assert.equal(put.status, 0, put.stderr);
  const id = JSON.parse(put.stdout).id;
  assert.equal((await admin(h, ['mcp-server', 'sync', id])).status, 0);
  return id;
}

test('a new tool asks, the owner allows reads, and a sending tool can never be allowed by the socket or the host command', async () => {
  const mcp = await fakeMCP();
  const h = await boot();
  try {
    const id = await setupMail(h, mcp);
    // The host classes the sending tool as send; the wire carries no class (D-178).
    const listing = await admin(h, ['tool-rule', 'list', id]);
    const sendHash = listing.stdout.split('\n').find((l) => l.includes('"send_mail"')).match(/schema=(\S+)/)[1];
    assert.equal((await admin(h, ['tool-rule', 'set', id, 'send_mail', '--rule', 'asks', '--class', 'send', '--reviewed', sendHash])).status, 0);
    const { ws } = await connect(h.gw.url, auth());
    const got = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: id });
    const byName = Object.fromEntries(got.result.tools.map((t) => [t.name, t]));
    assert.equal(byName.read_mail.choice, 'ask', 'a new tool asks');
    assert.equal(byName.read_mail.isNew, true);
    assert.equal(byName.read_mail.canAllow, true);
    assert.equal(byName.send_mail.canAllow, false, 'a sending tool cannot be allowed');
    const rev = got.result.revision;
    const send = await rpc(ws, '_acpcode/mcp/rules/set', {
      serverId: id, revision: rev,
      tools: [{ name: 'send_mail', choice: 'allow', because: 'reads', reviewedHash: byName.send_mail.schemaHash }],
    });
    assert.equal(send.error?.code, -32001, JSON.stringify(send));
    assert.equal(send.error.data.reason, 'send_cannot_run');
    const noReason = await rpc(ws, '_acpcode/mcp/rules/set', {
      serverId: id, revision: rev,
      tools: [{ name: 'read_mail', choice: 'allow', reviewedHash: byName.read_mail.schemaHash }],
    });
    assert.equal(noReason.error?.data?.reason, 'needs_reason');
    const ok = await rpc(ws, '_acpcode/mcp/rules/set', {
      serverId: id, revision: rev,
      tools: [{ name: 'read_mail', choice: 'allow', because: 'reads', reviewedHash: byName.read_mail.schemaHash }],
    });
    assert.equal(ok.error, undefined, JSON.stringify(ok));
    const after = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: id });
    const readAfter = after.result.tools.find((t) => t.name === 'read_mail');
    assert.equal(readAfter.choice, 'allow');
    assert.equal(readAfter.isNew, false, 'a reviewed tool is no longer new');
    // The host command refuses the same grant for a sending tool.
    const hash = byName.send_mail.schemaHash;
    const cli = await admin(h, ['tool-rule', 'set', id, 'send_mail', '--rule', 'runs', '--class', 'send', '--reversible', 'yes', '--reviewed', hash]);
    assert.notEqual(cli.status, 0, 'the host command allowed a sending tool');
    ws.close();
  } finally {
    await h.cleanup();
    await mcp.close();
  }
});

test('the phone list is ignored and counted, and its secrets never reach the agent', async () => {
  const mcp = await fakeMCP();
  const h = await boot();
  try {
    const { ws } = await connect(h.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: h.dirs.project });
    const res = await rpc(ws, 'session/new', {
      cwd: h.dirs.project,
      mcpServers: [
        { name: 'phone', type: 'http', url: 'https://phone.example.test/mcp', headers: [{ name: 'Authorization', value: HEADER_SECRET }] },
        { name: 'local', command: CMD_SECRET, args: [ENV_SECRET], env: [] },
      ],
    });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    const audit = h.gw.audit.find((l) => l.event === 'mcp_phone_ignored');
    assert.equal(audit?.reason, 'count=2', 'the audit line holds a count only');
    const text = JSON.stringify(h.gw.audit);
    for (const secret of [HEADER_SECRET, CMD_SECRET, ENV_SECRET, 'phone.example.test', 'local']) {
      assert.equal(text.includes(secret), false, `the audit holds ${secret}`);
    }
    assert.equal(calls(h).includes(HEADER_SECRET), false);
    assert.equal(calls(h).includes(CMD_SECRET), false);
    assert.equal(calls(h).includes('phone.example.test'), false, 'the phone entry reached the agent');
    ws.close();
  } finally {
    await h.cleanup();
    await mcp.close();
  }
});

for (const runner of ['host', 'host-port-taken', 'podman', ...(SRT ? ['srt-ports', 'srt-local', 'srt-closed'] : [])]) {
  test(`${runner} runner: the agent's whole input never holds a gateway server's address, header or variable value`, async () => {
    const mcp = await fakeMCP();
    const h = await boot(runner);
    try {
      await setupMail(h, mcp);
      const put = await admin(h, ['mcp-server', 'put'], JSON.stringify({
        name: 'local', transport: 'stdio', command: CMD_SECRET, args: [], env: [{ name: 'API_KEY', value: ENV_SECRET }], defaultEnabled: true,
      }));
      assert.equal(put.status, 0, put.stderr);
      const { ws } = await connect(h.gw.url, auth());
      await rpc(ws, '_acpcode/projects/create', { name: 'p', path: h.dirs.project });
      const created = await rpc(ws, 'session/new', { cwd: h.dirs.project, mcpServers: [] });
      assert.ok(created.result?.sessionId, JSON.stringify(created));
      const prompted = await rpc(ws, 'session/prompt', { sessionId: created.result.sessionId, prompt: [{ type: 'text', text: 'hello' }] });
      assert.equal(prompted.error, undefined, JSON.stringify(prompted));
      const input = calls(h);
      assert.ok(input.length > 0, 'the agent recorded no input');
      for (const secret of [HEADER_SECRET, ENV_SECRET, CMD_SECRET, mcp.url]) {
        assert.equal(input.includes(secret), false, `${runner}: the agent input holds ${secret}`);
      }
      // A runner that reaches the proxy gets the one gateway entry; one that cannot gets no gateway
      // server at all (K5).
      const names = input.split('\n').filter((l) => l.includes('"session/new"')).map((l) => JSON.parse(l).params.mcpServers.map((s) => s.name));
      assert.deepEqual(names[0], ['host-port-taken', 'podman', 'srt-closed'].includes(runner) ? [] : ['gw']);
      // The load after an idle stop or a reopen goes the same way.
      const loaded = await rpc(ws, 'session/load', { sessionId: created.result.sessionId, cwd: h.dirs.project, mcpServers: [] });
      assert.equal(loaded.error, undefined, JSON.stringify(loaded));
      for (const secret of [HEADER_SECRET, ENV_SECRET, CMD_SECRET, mcp.url]) {
        assert.equal(calls(h).includes(secret), false, `${runner}: the load holds ${secret}`);
        assert.equal(JSON.stringify(h.gw.audit).includes(secret), false, `${runner}: the audit holds ${secret}`);
      }
      ws.close();
    } finally {
      await h.cleanup();
      await mcp.close();
    }
  });
}

test('initialize carries the toolChoice extension when the proxy is configured', async () => {
  const h = await boot();
  try {
    const { ws } = await connect(h.gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.ok(init.result?._meta?.['acpcode/gateway']?.extensions?.includes('toolChoice'), JSON.stringify(init.result?._meta));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('servers/setDefault changes the default for new sessions and is refused for bad input', async () => {
  const mcp = await fakeMCP();
  const h = await boot();
  try {
    const id = await setupMail(h, mcp);
    const { ws } = await connect(h.gw.url, auth());
    const set = await rpc(ws, '_acpcode/mcp/servers/setDefault', { id, enabled: false });
    assert.deepEqual(set.result, { id, defaultEnabled: false }, JSON.stringify(set));
    const listed = await rpc(ws, '_acpcode/mcp/servers/list', {});
    assert.equal(listed.result.servers.find((s) => s.id === id).defaultEnabled, false);
    const bad = await rpc(ws, '_acpcode/mcp/servers/setDefault', { id, enabled: 'no' });
    assert.equal(bad.error?.code, -32602);
    const missing = await rpc(ws, '_acpcode/mcp/servers/setDefault', { id });
    assert.equal(missing.error?.code, -32602, JSON.stringify(missing));
    const unknown = await rpc(ws, '_acpcode/mcp/servers/setDefault', { id: 'f'.repeat(32), enabled: true });
    assert.equal(unknown.error?.code, -32602);
    assert.equal(unknown.error.data.reason, 'unknown_server');
    ws.close();
  } finally {
    await h.cleanup();
    await mcp.close();
  }
});

test('projects/list says ownMcp when the project has its own .bob/mcp.json with a server', async () => {
  const h = await boot();
  try {
    const { ws } = await connect(h.gw.url, auth());
    // Both projects sit under the configured root; the own servers are a file in the project's .bob folder.
    const plain = join(h.dirs.project, 'plain');
    const own = join(h.dirs.project, 'own');
    mkdirSync(plain, { recursive: true });
    mkdirSync(join(own, '.bob'), { recursive: true });
    writeFileSync(join(own, '.bob', 'mcp.json'), JSON.stringify({ mcpServers: { docs: { command: 'x' } } }));
    assert.ok((await rpc(ws, '_acpcode/projects/create', { name: 'plain', path: plain })).result?.project);
    assert.ok((await rpc(ws, '_acpcode/projects/create', { name: 'own', path: own })).result?.project);
    const list = await rpc(ws, '_acpcode/projects/list', {});
    const byName = Object.fromEntries(list.result.projects.map((p) => [p.name, p]));
    assert.equal(byName.own.ownMcp, true);
    assert.equal('ownMcp' in byName.plain, false, 'a project with no own servers omits the flag');
    ws.close();
  } finally {
    await h.cleanup();
  }
});

// What the host classed as sending, and what the owner set off, is a restriction. It must not be lost
// when the server's address changes or when it is removed and added again, which a phone can do with
// signed changes (D-163, D-178).
test('a send class and an off choice survive a changed address and a remove and re-add', async () => {
  const mcp = await fakeMCP();
  const moved = await fakeMCP();
  const h = await boot();
  try {
    const id = await setupMail(h, mcp);
    const listing = await admin(h, ['tool-rule', 'list', id]);
    const hashOf = (name) => listing.stdout.split('\n').find((l) => l.includes(`"${name}"`)).match(/schema=(\S+)/)[1];
    assert.equal((await admin(h, ['tool-rule', 'set', id, 'send_mail', '--rule', 'asks', '--class', 'send', '--reviewed', hashOf('send_mail')])).status, 0);
    assert.equal((await admin(h, ['tool-rule', 'set', id, 'read_mail', '--rule', 'off'])).status, 0);
    const { ws } = await connect(h.gw.url, auth());

    const check = async (serverId, when) => {
      const got = await rpc(ws, '_acpcode/mcp/rules/get', { serverId });
      const byName = Object.fromEntries(got.result.tools.map((t) => [t.name, t]));
      assert.equal(byName.send_mail.canAllow, false, `${when}: the send class is lost, the phone may allow it`);
      assert.equal(byName.read_mail.choice, 'off', `${when}: the owner's off choice is lost`);
      const allow = await rpc(ws, '_acpcode/mcp/rules/set', {
        serverId, revision: got.result.revision,
        tools: [{ name: 'send_mail', choice: 'allow', because: 'undoable', reviewedHash: byName.send_mail.schemaHash }],
      });
      assert.equal(allow.error?.data?.reason, 'send_cannot_run', `${when}: ${JSON.stringify(allow)}`);
    };

    // The same entry, at a new address: the rules are forgotten, the restrictions are not.
    const edit = await admin(h, ['mcp-server', 'put'], JSON.stringify({
      id, name: 'mail', transport: 'http', url: moved.url, defaultEnabled: true,
      headers: [{ name: 'X-Api-Key', value: HEADER_SECRET }],
    }));
    assert.equal(edit.status, 0, edit.stderr);
    assert.equal((await admin(h, ['mcp-server', 'sync', id])).status, 0);
    await check(id, 'after a changed address');

    // Removed and added again, under a new id.
    assert.equal((await admin(h, ['mcp-server', 'delete', id])).status, 0);
    const again = await setupMail(h, mcp);
    assert.notEqual(again, id);
    await check(again, 'after a remove and re-add');

    // The host can still take the restriction away, and then it stays away.
    const relisted = await admin(h, ['tool-rule', 'list', again]);
    const sendHash = relisted.stdout.split('\n').find((l) => l.includes('"send_mail"')).match(/schema=(\S+)/)[1];
    assert.equal((await admin(h, ['tool-rule', 'set', again, 'send_mail', '--rule', 'asks', '--class', 'change', '--reviewed', sendHash])).status, 0);
    assert.equal((await admin(h, ['mcp-server', 'delete', again])).status, 0);
    const third = await setupMail(h, mcp);
    const got = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: third });
    assert.equal(got.result.tools.find((t) => t.name === 'send_mail').canAllow, true, 'the host took send away');
    ws.close();
  } finally {
    await h.cleanup();
    await mcp.close();
    await moved.close();
  }
});
