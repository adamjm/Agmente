// The MCP proxy for ordinary coding sessions (D-168, PLAN 24.2, FR-97). The gateway runs with
// mcpProxyPort and the host runner, so the agent can reach loopback. A fake MCP server holds the
// tools; the gateway list points at it. The agent gets one entry, `gw`, with a token. The test calls
// the proxy with that token as the agent would, and checks the owner's rules: Off is refused,
// Runs passes, Asks is held for the owner, and an auto-approve setting does not answer a held call.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer as netServer } from 'node:net';
import { auth, connect, FAKE_AGENT, gatewayCommand, hashToken, rpc, sleep, startGateway } from './helpers.mjs';

const FAKE_PODMAN = fileURLToPath(new URL('./fixtures/fake-podman.mjs', import.meta.url));

// A fake MCP server with two tools. Its read tool's description can be changed after the review.
async function fakeMCP() {
  const calls = [];
  const state = { readDescription: 'read mail', sendDescription: 'send mail', extra: false };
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
          { name: 'read_mail', description: state.readDescription, inputSchema: { type: 'object', properties: {} } },
          { name: 'send_mail', description: state.sendDescription, inputSchema: { type: 'object', properties: {} } },
          ...(state.extra ? [{ name: 'list_mail', description: 'list mail', inputSchema: { type: 'object', properties: {} } }] : []),
        ],
      };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params?.name);
      result = { content: [{ type: 'text', text: `ran ${msg.params?.name}` }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, calls, state, close: () => new Promise((r) => srv.close(r)) };
}

// A free loopback port for the proxy.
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

// The admin command, run against the gateway's own config file (async: the fake MCP runs here).
function admin(gw, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (code) => (code === 0 ? resolve(stdout) : reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`))));
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

const postProxy = (url, token, body) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json, text/event-stream', ...(token ? { authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify(body),
  });

// The intent token of the owner's shortcuts: it can call a few methods, never answer an approval.
const INTENT_TOKEN = 'intent-token-abcdefghijklmnop';

async function setup({ podman = false, blockPort = false } = {}) {
  const mcp = await fakeMCP();
  const record = await mkdtemp(join(tmpdir(), 'acpcode-code-rec-'));
  const boxDir = await mkdtemp(join(tmpdir(), 'acpcode-code-box-'));
  const port = await freePort();
  // A process that holds the proxy port: the gateway's proxy cannot bind it.
  let blocker = null;
  if (blockPort) {
    blocker = netServer();
    await new Promise((r, j) => { blocker.once('error', j); blocker.listen(port, '127.0.0.1', r); });
  }
  const gw = await startGateway({}, {
    configFn: (dirs, config) => {
      config.mcpProxyPort = port;
      config.agent = { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_RECORD_DIR'] };
      config.tokens.push({ id: 'shortcut', identity: 'owner', sha256: hashToken(INTENT_TOKEN), scope: 'intent' });
      if (podman) config.runner = { kind: 'podman', image: 'fake-image:1', podman: FAKE_PODMAN };
    },
    env: { ACPCODE_TEST_RECORD_DIR: record, FAKE_PODMAN_DIR: boxDir },
  });
  const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: false }))).id;
  await admin(gw, ['mcp-server', 'sync', id]);
  const reviewed = async (tool) => {
    const listing = await admin(gw, ['tool-rule', 'list', id]);
    return listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
  };
  await admin(gw, ['tool-rule', 'set', id, 'read_mail', '--rule', 'runs', '--class', 'read', '--reversible', 'yes', '--reviewed', await reviewed('read_mail')]);
  await admin(gw, ['tool-rule', 'set', id, 'send_mail', '--rule', 'asks', '--class', 'change', '--reversible', 'no', '--reviewed', await reviewed('send_mail')]);
  const { ws } = await connect(gw.url, auth());
  await rpc(ws, '_acpcode/projects/create', { name: 'code', path: gw.dirs.project });
  return { gw, mcp, id, ws, record, port, admin: (args, stdin) => admin(gw, args, stdin), cleanup: async () => { ws.close(); await mcp.close(); await gw.stop(); if (blocker) await new Promise((r) => blocker.close(r)); await rm(record, { recursive: true, force: true }); await rm(boxDir, { recursive: true, force: true }); } };
}

// Start a coding session with the gateway server enabled, and return its id and the proxy entry the agent got.
async function codeSession(s, enabled, name = 'new.json') {
  const params = { cwd: s.gw.dirs.project, mcpServers: [{ name: 'own', type: 'http', url: 'http://127.0.0.1:9/mcp', headers: [] }] };
  if (enabled) params._meta = { 'acpcode/mcpEnabled': enabled };
  const res = await rpc(s.ws, 'session/new', params);
  assert.ok(res.result?.sessionId, JSON.stringify(res));
  const sent = JSON.parse(await readFile(join(s.record, name), 'utf8'));
  return { sid: res.result.sessionId, sent, gwEntry: sent.mcpServers.find((m) => m.name === 'gw') };
}

// The first approval that is waiting for the owner, with its title.
async function waitApproval(ws, { want = 1 } = {}) {
  let pending = [];
  for (let i = 0; i < 50 && pending.length < want; i++) {
    await new Promise((r) => setTimeout(r, 50));
    pending = (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
  }
  return pending[0];
}

test('a coding session gets one gw proxy on localhost; the phone entries are ignored and counted (D-178); the upstream URL and secrets never reach the agent', async () => {
  const s = await setup();
  try {
    const { gwEntry, sent } = await codeSession(s, [s.id]);
    assert.deepEqual(sent.mcpServers.map((m) => m.name), ['gw']);
    assert.equal(s.gw.audit.find((l) => l.event === 'mcp_phone_ignored')?.reason, 'count=1', 'the phone list was not counted');
    assert.match(gwEntry.url, /^http:\/\/localhost:\d+\/mcp$/, 'the agent must be given localhost (D-122)');
    assert.equal(gwEntry.url.endsWith(`:${s.port}/mcp`), true, 'the proxy is on the configured port');
    assert.ok(!JSON.stringify(sent).includes(s.mcp.url), 'the upstream URL reached the agent');
  } finally {
    await s.cleanup();
  }
});

test('the proxy hides Off, runs Runs, and holds Asks for the owner until an allow answer', async () => {
  const s = await setup();
  try {
    const { gwEntry, sid } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    const list = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    assert.deepEqual(list.result.tools.map((t) => t.name).sort(), ['mail_read_mail', 'mail_send_mail']);
    const ran = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'mail_read_mail', arguments: {} } })).json();
    assert.equal(ran.result.content[0].text, 'ran read_mail');
    const held = postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } });
    const approval = await waitApproval(s.ws);
    assert.ok(approval, 'the held call is not waiting for the owner');
    assert.equal(approval.sessionId, sid);
    assert.equal(approval.toolCall.title, 'mail: send_mail', 'a reviewed tool carries no unreviewed note');
    assert.equal(s.mcp.calls.includes('send_mail'), false, 'the held call ran before the answer');
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    const reply = await (await held).json();
    assert.equal(reply.result.content[0].text, 'ran send_mail');
    assert.equal(s.mcp.calls.filter((c) => c === 'send_mail').length, 1);
  } finally {
    await s.cleanup();
  }
});

/** Wait until the session's turn shows as running. */
async function waitRunning(ws, sid) {
  for (let i = 0; i < 300; i++) {
    const row = (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((r) => r.sessionId === sid);
    if (row?.status === 'running') return;
    await sleep(10);
  }
  assert.fail('the turn did not start');
}

test('acting without asking on the session does not answer a held call (D-179)', async () => {
  const s = await setup();
  try {
    const { sid, gwEntry } = await codeSession(s, [s.id]);
    assert.deepEqual((await rpc(s.ws, '_acpcode/sessions/setAutoApprove', { sessionId: sid, enabled: true })).result, { sessionId: sid, enabled: true, effective: true });
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    // A tool call comes during a turn, which is when the session's setting could answer anything.
    const turn = rpc(s.ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'work [chunks:30][slow:100]' }] });
    await waitRunning(s.ws, sid);
    const held = postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } });
    const approval = await waitApproval(s.ws);
    assert.ok(approval, 'acting without asking answered the held call');
    await sleep(100);
    assert.equal((await rpc(s.ws, '_acpcode/approvals/pending', {})).result.approvals.length, 1, 'the held call still waits');
    assert.equal(s.mcp.calls.includes('send_mail'), false);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, cancelled: true });
    assert.equal((await (await held).json()).result.isError, true);
    await turn;
  } finally {
    await s.cleanup();
  }
});

test('a tool whose definition changed after the review is listed and held as not reviewed, never run by itself', async () => {
  const s = await setup();
  try {
    const { gwEntry, sid } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    s.mcp.state.readDescription = 'read mail, now with more';
    const list = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    assert.equal(list.result.tools.some((t) => t.name === 'mail_read_mail'), true, 'a changed tool must be listed and held (D-168)');
    const held = postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'mail_read_mail', arguments: {} } });
    const approval = await waitApproval(s.ws);
    assert.equal(approval.sessionId, sid);
    assert.equal(approval.toolCall.title, 'Not reviewed: mail: read_mail');
    assert.equal(s.mcp.calls.includes('read_mail'), false, 'a changed tool ran before the owner answered');
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, cancelled: true });
    assert.equal((await (await held).json()).result.isError, true);
    assert.equal(s.mcp.calls.includes('read_mail'), false);
  } finally {
    await s.cleanup();
  }
});

test('a tool nobody has reviewed is listed and held with a not-reviewed note, and runs only after an allow answer', async () => {
  const s = await setup();
  try {
    s.mcp.state.extra = true;
    await s.admin(['mcp-server', 'sync', s.id]); // the new tool is Off until the owner reviews it
    const { gwEntry } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    const list = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    assert.equal(list.result.tools.some((t) => t.name === 'mail_list_mail'), true, 'an unreviewed tool must be listed and held (D-168)');
    const held = postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'mail_list_mail', arguments: {} } });
    const approval = await waitApproval(s.ws);
    assert.equal(approval.toolCall.title, 'Not reviewed: mail: list_mail');
    assert.equal(s.mcp.calls.includes('list_mail'), false);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'reject_once' });
    assert.equal((await (await held).json()).result.isError, true);
    assert.equal(s.mcp.calls.includes('list_mail'), false, 'a rejected unreviewed call ran');
  } finally {
    await s.cleanup();
  }
});

test('a tool the owner set off is hidden and refused in a coding session, and still refused after its definition changes', async () => {
  const s = await setup();
  try {
    await s.admin(['tool-rule', 'set', s.id, 'send_mail', '--rule', 'off']);
    const { gwEntry } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    const list = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    assert.equal(list.result.tools.some((t) => t.name === 'mail_send_mail'), false, 'an owner-off tool is listed');
    const refused = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } })).json();
    assert.equal(refused.result.isError, true);
    // The definition of the owner-off tool changes too: it is still refused, and nothing runs.
    s.mcp.state.sendDescription = 'send mail, changed';
    const after = await (await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } })).json();
    assert.equal(after.result.isError, true, 'an owner-off tool ran after its definition changed');
    assert.equal(s.mcp.calls.includes('send_mail'), false);
  } finally {
    await s.cleanup();
  }
});

test('each session has its own token; deleting one session refuses only its token', async () => {
  const s = await setup();
  try {
    const first = await codeSession(s, [s.id], 'new.json');
    const second = await codeSession(s, [s.id], 'new.json');
    const tokenA = first.gwEntry.headers[0].value.replace(/^Bearer /, '');
    const tokenB = second.gwEntry.headers[0].value.replace(/^Bearer /, '');
    assert.notEqual(tokenA, tokenB, 'two sessions share one token');
    const listB = await (await postProxy(second.gwEntry.url, tokenB, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    assert.equal(listB.result.tools.length, 2, 'the second session lists its own servers');
    const listA = await (await postProxy(first.gwEntry.url, tokenA, { jsonrpc: '2.0', id: 4, method: 'tools/list' })).json();
    assert.equal(listA.result?.tools?.length, 2, 'a later session ended the first session token');
    await rpc(s.ws, '_acpcode/sessions/delete', { sessionId: second.sid });
    assert.equal((await postProxy(second.gwEntry.url, tokenB, { jsonrpc: '2.0', id: 3, method: 'tools/list' })).status, 401, 'a deleted session token still works');
    assert.equal((await postProxy(first.gwEntry.url, tokenA, { jsonrpc: '2.0', id: 5, method: 'tools/list' })).status, 200, 'deleting another session ended this token');
  } finally {
    await s.cleanup();
  }
});

test('a session with no gateway server gets no proxy and no token; its phone list is ignored', async () => {
  const s = await setup();
  try {
    const { sent, gwEntry } = await codeSession(s, []);
    assert.equal(gwEntry, undefined, 'a session with no gateway server got a proxy');
    assert.deepEqual(sent.mcpServers.map((m) => m.name), []);
    const res = await rpc(s.ws, 'session/new', { cwd: s.gw.dirs.project, mcpServers: [{ name: 'gw', type: 'http', url: 'http://127.0.0.1:9/mcp', headers: [] }] });
    assert.equal(res.error, undefined, JSON.stringify(res));
  } finally {
    await s.cleanup();
  }
});

test('a phone entry named gw is ignored, not refused: the agent gets only the proxy (D-178)', async () => {
  const s = await setup();
  try {
    const res = await rpc(s.ws, 'session/new', {
      cwd: s.gw.dirs.project,
      mcpServers: [{ name: 'gw', type: 'http', url: 'http://127.0.0.1:9/mcp', headers: [] }],
      _meta: { 'acpcode/mcpEnabled': [s.id] },
    });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    assert.equal(s.gw.audit.find((l) => l.event === 'mcp_phone_ignored')?.reason, 'count=1');
  } finally {
    await s.cleanup();
  }
});

test('the agent exiting ends the coding session token', async () => {
  const s = await setup();
  try {
    const { gwEntry, sid } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    assert.equal((await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).status, 200);
    s.ws.send(JSON.stringify({ jsonrpc: '2.0', id: 'die', method: '_test/exit', params: { sessionId: sid } }));
    await new Promise((r) => setTimeout(r, 300));
    assert.equal((await postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 2, method: 'tools/list' })).status, 401, 'the dead agent token still works');
  } finally {
    await s.cleanup();
  }
});

test('an intent token cannot see or answer a coding held call', async () => {
  const s = await setup();
  try {
    const { gwEntry } = await codeSession(s, [s.id]);
    const token = gwEntry.headers[0].value.replace(/^Bearer /, '');
    const held = postProxy(gwEntry.url, token, { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'mail_send_mail', arguments: {} } });
    const approval = await waitApproval(s.ws);
    const { ws: intent } = await connect(s.gw.url, auth(INTENT_TOKEN));
    const seen = await rpc(intent, '_acpcode/approvals/pending', {});
    assert.ok(seen.error || !(seen.result?.approvals ?? []).some((a) => a.approvalId === approval.approvalId), 'an intent token lists the held call');
    const refused = await rpc(intent, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.ok(refused.error, 'an intent token answered the held call');
    intent.close();
    assert.equal(s.mcp.calls.includes('send_mail'), false, 'the refused answer ran the call');
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, cancelled: true });
    assert.equal((await (await held).json()).result.isError, true);
  } finally {
    await s.cleanup();
  }
});

test('on the podman runner the agent gets no gateway server: a container cannot reach the proxy, and no entry is sent (K5, D-178)', async () => {
  const s = await setup({ podman: true });
  try {
    const { sent, gwEntry } = await codeSession(s, [s.id]);
    assert.equal(gwEntry, undefined, 'a container agent got the proxy');
    assert.deepEqual(sent.mcpServers, [], JSON.stringify(sent.mcpServers));
    assert.equal(JSON.stringify(sent).includes(s.mcp.url), false, 'the upstream URL reached the agent');
  } finally {
    await s.cleanup();
  }
});

test('a coding session started while the proxy port is taken gets no gateway server and no secret; the audit says why (D-168)', async () => {
  const s = await setup({ blockPort: true });
  try {
    const init = await rpc(s.ws, 'initialize', {});
    const runner = init.result._meta['acpcode/gateway'].runners.find((r) => r.id === 'default');
    assert.equal(runner.mcpProxy, false, 'initialize says the proxy serves this runner, and it does not');
    const { sent, gwEntry } = await codeSession(s, [s.id]);
    assert.equal(gwEntry, undefined, 'a proxy entry reached the agent');
    assert.equal(sent.mcpServers.some((m) => m.name === 'mail'), false, 'the gateway entry reached the agent by a fallback');
    assert.equal(JSON.stringify(sent).includes(s.mcp.url), false, 'the upstream URL reached the agent');
    assert.deepEqual(sent.mcpServers.map((m) => m.name), [], 'the phone list was kept instead of ignored');
    const line = await s.gw.waitForAudit((a) => a.event === 'mcp_refused' && a.reason === 'proxy_unavailable');
    assert.equal(line.method, 'session/new');
  } finally {
    await s.cleanup();
  }
});

test('initialize says mcpProxy is true for a runner the proxy serves; rules work with only mcpProxyPort; productivity info does not', async () => {
  const s = await setup();
  try {
    const init = await rpc(s.ws, 'initialize', {});
    const runner = init.result._meta['acpcode/gateway'].runners.find((r) => r.id === 'default');
    assert.equal(runner.mcpProxy, true);
    // No productivity block here: the tool rules still answer, the info method does not (D-168).
    const list = await rpc(s.ws, '_acpcode/mcp/rules/list', {});
    assert.ok(Array.isArray(list.result?.servers), JSON.stringify(list));
    const entry = list.result.servers.find((x) => x.id === s.id);
    assert.ok(entry, 'the server is not on the rules list');
    assert.equal(entry.usedBy.length, 0, 'routines are listed without the productivity block');
    const got = await rpc(s.ws, '_acpcode/mcp/rules/get', { serverId: s.id });
    const revision = got.result.revision;
    const send = got.result.tools.find((t) => t.name === 'send_mail');
    const set = await rpc(s.ws, '_acpcode/mcp/rules/set', {
      serverId: s.id, revision, tools: [{ name: 'send_mail', choice: 'off' }],
    });
    assert.equal(set.error, undefined, JSON.stringify(set));
    assert.ok(send, 'send_mail is not on the rules');
    const stale = await rpc(s.ws, '_acpcode/mcp/rules/set', { serverId: s.id, revision, tools: [{ name: 'send_mail', choice: 'off' }] });
    assert.equal(stale.error?.data?.reason, 'stale_revision', JSON.stringify(stale));
    const info = await rpc(s.ws, '_acpcode/productivity/info', {});
    assert.equal(info.error?.code, -32601, 'productivity info is served without its block');
  } finally {
    await s.cleanup();
  }
});
