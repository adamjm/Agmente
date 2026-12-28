// The productivity workspace's MCP proxy on the wire (FR-53 to FR-55, D-139, D-140, T-51 to T-53).
// A fake MCP server runs on loopback and is registered with the admin command, as the Mac admin
// does. The workspace agent is the fake agent behind the stand-in omp. It records its session
// requests, so the test reads the one token the agent received and calls the proxy with it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

// A fake MCP server with two tools. It records each tools/call name it receives.
async function fakeMCP() {
  const calls = [];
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
      const tool = (name) => ({ name, description: `${name} does a thing`, inputSchema: { type: 'object', properties: {} } });
      result = { tools: [tool('read_mail'), tool('send_mail')] };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params?.name);
      result = { content: [{ type: 'text', text: 'mail: hello' }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return {
    url: `http://127.0.0.1:${srv.address().port}/mcp`,
    calls,
    close: () => new Promise((r) => srv.close(r)),
  };
}

// The admin command, run against the gateway's own config file. It is async: the fake MCP server
// runs in this process and must keep answering while the command reads it.
function admin(gw, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (code) => {
      if (code !== 0) reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`));
      else resolve(stdout);
    });
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

const postProxy = (url, token, body) =>
  fetch(url, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      accept: 'application/json, text/event-stream',
      ...(token ? { authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify(body),
  });

test('a workspace session gets one gateway entry; the proxy lists and runs only reviewed read tools; a revoked token gets 401', async () => {
  const mcp = await fakeMCP();
  const record = await mkdtemp(join(tmpdir(), 'acpcode-ws-rec-'));
  const gw = await startGateway({}, { configFn: productivityConfig, env: { ACPCODE_TEST_RECORD_DIR: record } });
  try {
    // Register the server, then set the rules: read_mail runs. A new tool asks (D-178), so send_mail is set Off by the owner.
    const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
    await admin(gw, ['mcp-server', 'sync', id]);
    const listing = await admin(gw, ['tool-rule', 'list', id]);
    const reviewed = (tool) => listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
    await admin(gw, ['tool-rule', 'set', id, 'read_mail', '--rule', 'runs', '--class', 'read', '--reversible', 'yes', '--reviewed', reviewed('read_mail')]);
    await admin(gw, ['tool-rule', 'set', id, 'send_mail', '--rule', 'off', '--class', 'change', '--reviewed', reviewed('send_mail')]);

    const { ws } = await connect(gw.url, auth());
    const created = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.ok(created.result?.sessionId, JSON.stringify(created));
    const sid = created.result.sessionId;

    // The agent got exactly one entry, the proxy, with one bearer token. No upstream URL is in it.
    const params = JSON.parse(await readFile(join(record, 'new.json'), 'utf8'));
    assert.equal(params.mcpServers.length, 1, JSON.stringify(params.mcpServers));
    const [gwEntry] = params.mcpServers;
    assert.equal(gwEntry.name, 'gw');
    assert.equal(gwEntry.type, 'http');
    assert.match(gwEntry.url, /^http:\/\/localhost:\d+\/mcp$/, "the agent must be given localhost (D-122)");
    assert.ok(!JSON.stringify(params).includes(mcp.url), 'the upstream URL must not reach the agent');
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    assert.equal(gwEntry.headers[0].name, 'Authorization');

    // The proxy lists only the reviewed read tool, and runs it.
    const list = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    // The own list's two tools are listed too (D-180); the library tools are the ones checked here.
    const names = list.result.tools.map((t) => t.name);
    assert.deepEqual(names.filter((n) => !n.startsWith("gateway_")), ["mail_read_mail"]);
    assert.deepEqual(names.filter((n) => n.startsWith("gateway_")).sort(), ["gateway_task_add", "gateway_tasks_list"]);
    const ok = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'mail_read_mail', arguments: {} } })).json();
    assert.equal(ok.result.isError, undefined);
    assert.equal(ok.result.content[0].text, 'mail: hello');
    assert.deepEqual(mcp.calls, ['read_mail']);

    // A tool that is Off is refused and reaches nothing upstream.
    const off = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } })).json();
    assert.equal(off.result.isError, true);
    assert.deepEqual(mcp.calls, ['read_mail']);

    // Without a token, nothing is served.
    assert.equal((await postProxy(gwEntry.url, '', { jsonrpc: '2.0', id: 4, method: 'tools/list' })).status, 401);

    // The overlay names only the reviewed read tool, and only its owner can read it.
    const overlay = await readFile(join(gw.dirs.base, 'state', 'overlays', 'assistant', 'omp-overlay.yml'), 'utf8');
    assert.match(overlay, /mcp__gw_mail_read_mail: allow/);
    // And the routine runs' own note tool, so omp never asks before a note.
    assert.match(overlay, /mcp__gw_gateway_note: allow/);
    assert.doesNotMatch(overlay, /send_mail: allow/);
    assert.equal((await stat(join(gw.dirs.base, 'state', 'overlays', 'assistant', 'omp-overlay.yml'))).mode & 0o777, 0o600);

    // Deleting the session revokes its token: the next call is refused.
    const del = await rpc(ws, 'session/delete', { sessionId: sid });
    assert.ok(del.result, JSON.stringify(del));
    assert.equal((await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 5, method: 'tools/list' })).status, 401);
    ws.close();
  } finally {
    await gw.stop();
    await mcp.close();
    await rm(record, { recursive: true, force: true });
  }
});

// FR-54: every session end refuses that session's token, through the real hooks.
test('a phone close, an agent stop and an idle stop each end the proxy token', async () => {
  const record = await mkdtemp(join(tmpdir(), 'acpcode-ws-end-'));
  const gw = await startGateway({ limits: { idleSeconds: 1 } }, { configFn: productivityConfig, env: { ACPCODE_TEST_RECORD_DIR: record } });
  try {
    const open = async (ws) => {
      const made = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
      assert.ok(made.result?.sessionId, JSON.stringify(made));
      const [entry] = JSON.parse(await readFile(join(record, 'new.json'), 'utf8')).mcpServers;
      return { sid: made.result.sessionId, url: entry.url, token: entry.headers[0].value.replace(/^Bearer /, '') };
    };
    const status = async (s) => (await postProxy(s.url, s.token, { jsonrpc: '2.0', id: 1, method: 'ping' })).status;
    const { ws } = await connect(gw.url, auth());

    const one = await open(ws);
    const two = await open(ws);
    assert.notEqual(one.token, two.token, 'each session has its own token');
    const closed = await rpc(ws, 'session/close', { sessionId: one.sid });
    assert.ok(closed.result, JSON.stringify(closed));
    assert.equal(await status(one), 401);
    assert.equal(await status(two), 200);

    const stopped = await rpc(ws, '_acpcode/sessions/stop', { sessionId: two.sid, scope: 'agent' });
    assert.equal(stopped.result?.outcome, 'stopped', JSON.stringify(stopped));
    for (let i = 0; i < 40 && (await status(two)) !== 401; i++) await new Promise((r) => setTimeout(r, 100));
    assert.equal(await status(two), 401);

    // A subscriber on one session keeps the agent up, so the other is closed when idle, not stopped.
    const three = await open(ws);
    const four = await open(ws);
    const sub = await rpc(ws, '_acpcode/sessions/subscribe', { sessionId: four.sid, afterSeq: 0 });
    assert.ok(sub.result, JSON.stringify(sub));
    assert.equal(await status(three), 200);
    await gw.waitForAudit((a) => a.event === 'session_idle_close' && a.reason === three.sid, 10_000);
    assert.equal(await status(three), 401, 'an idle close ends the token');
    assert.equal(await status(four), 200, 'the subscribed session keeps its token');

    // No token reaches the gateway's own log.
    for (const s of [one, two, three, four]) assert.ok(!JSON.stringify(gw.audit).includes(s.token), 'a token was logged');
    ws.close();
  } finally {
    await gw.stop();
    await rm(record, { recursive: true, force: true });
  }
});
