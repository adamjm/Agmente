// Held calls in a live workspace session (D-141, FR-56, T-64, T-65). The owner's answer to an Asks
// call is the only thing that runs it. A fake MCP server counts the upstream calls; the test reads
// the approval from the same queue the phones use and answers it with the same method.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { auth, connect, gatewayCommand, rpc, sleep, spawnGateway, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

// A fake MCP server with a read tool and an Asks tool. It records every tools/call it receives.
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
      calls.push({ name: msg.params?.name, args: msg.params?.arguments });
      result = { content: [{ type: 'text', text: 'mail: sent' }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, calls, close: () => new Promise((r) => srv.close(r)) };
}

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

const postProxy = (url, token, body, signal) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json, text/event-stream', authorization: `Bearer ${token}` },
    body: JSON.stringify(body),
    signal,
  });

// Sets up one registered server with read_mail Runs and send_mail Asks, and one workspace session.
async function setup(overrides = {}, { env = {}, configFn = productivityConfig } = {}) {
  const mcp = await fakeMCP();
  const record = await mkdtemp(join(tmpdir(), 'acpcode-held-rec-'));
  const gw = await startGateway(overrides, { configFn, env: { ACPCODE_TEST_RECORD_DIR: record, ...env } });
  const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
  await admin(gw, ['mcp-server', 'sync', id]);
  const listing = await admin(gw, ['tool-rule', 'list', id]);
  const reviewed = (tool) => listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
  await admin(gw, ['tool-rule', 'set', id, 'read_mail', '--rule', 'runs', '--class', 'read', '--reversible', 'yes', '--reviewed', reviewed('read_mail')]);
  await admin(gw, ['tool-rule', 'set', id, 'send_mail', '--rule', 'asks', '--class', 'send', '--reviewed', reviewed('send_mail')]);
  const ws = (await connect(gw.url, auth())).ws;
  const made = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
  assert.ok(made.result?.sessionId, JSON.stringify(made));
  const [entry] = JSON.parse(await readFile(join(record, 'new.json'), 'utf8')).mcpServers;
  const token = entry.headers[0].value.replace(/^Bearer /, '');
  const stop = async () => {
    ws.close();
    await gw.stop();
    await mcp.close();
    await rm(record, { recursive: true, force: true });
  };
  return { gw, mcp, ws, sid: made.result.sessionId, url: entry.url, token, record, stop };
}

// Waits for the one open approval and returns it.
async function waitApproval(ws, want = 1) {
  for (let i = 0; i < 100; i++) {
    const { approvals } = (await rpc(ws, '_acpcode/approvals/pending', {})).result;
    if (approvals.length === want) return approvals[approvals.length - 1];
    await sleep(50);
  }
  throw new Error('no approval appeared');
}

const SEND_ARGS = { to: 'pat@example.test', subject: 'Hi' };
const sendCall = (id, args = SEND_ARGS) => ({ jsonrpc: '2.0', id, method: 'tools/call', params: { name: 'mail_send_mail', arguments: args } });

test('approve runs the call once, with the exact bytes the owner saw', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(1));
    const approval = await waitApproval(s.ws);
    assert.equal(approval.toolCall.title, 'mail: send_mail');
    assert.equal(approval.toolCall.kind, 'other');
    assert.deepEqual(approval.toolCall.rawInput, SEND_ARGS);
    assert.deepEqual(approval.options.map((o) => o.optionId), ['allow_once', 'reject_once']);
    assert.equal(approval.sessionId, s.sid);
    const index = (await rpc(s.ws, '_acpcode/sessions/index', {})).result.sessions.find((x) => x.sessionId === s.sid);
    assert.equal(index.status, 'awaiting_approval', 'the session shows the held call as waiting');
    const del = await rpc(s.ws, '_acpcode/sessions/delete', { sessionId: s.sid });
    assert.equal(del.error?.code, -32001, 'a session with a held call open cannot be deleted');
    const answer = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.deepEqual(answer.result, {}, JSON.stringify(answer));
    const reply = await (await pending).json();
    assert.equal(reply.result.isError, undefined, JSON.stringify(reply));
    assert.equal(reply.result.content[0].text, 'mail: sent');
    assert.deepEqual(s.mcp.calls, [{ name: 'send_mail', args: SEND_ARGS }]);
    assert.deepEqual((await rpc(s.ws, '_acpcode/approvals/pending', {})).result, { approvals: [] });
    // The arguments never reach the audit log.
    assert.ok(!JSON.stringify(s.gw.audit).includes('pat@example.test'), 'arguments are never audited');
  } finally {
    await s.stop();
  }
});

test('reject, and a second answer, run nothing', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(2));
    const approval = await waitApproval(s.ws);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'reject_once' });
    const reply = await (await pending).json();
    assert.equal(reply.result.isError, true);
    assert.deepEqual(s.mcp.calls, []);
    const late = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.equal(late.error?.code, -32001, JSON.stringify(late));
    assert.deepEqual(s.mcp.calls, []);
  } finally {
    await s.stop();
  }
});

test('an option that is not allow_once, or cancelled, runs nothing', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(3));
    const approval = await waitApproval(s.ws);
    const bad = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'proceed_once' });
    assert.equal(bad.error?.code, -32602, JSON.stringify(bad));
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, cancelled: true });
    assert.equal((await (await pending).json()).result.isError, true);
    assert.deepEqual(s.mcp.calls, []);
  } finally {
    await s.stop();
  }
});

test('a timeout rejects the call and runs nothing', async () => {
  const s = await setup({ limits: { approvalTimeoutSeconds: 1 } });
  try {
    const reply = await (await postProxy(s.url, s.token, sendCall(4))).json();
    assert.equal(reply.result.isError, true);
    assert.deepEqual(s.mcp.calls, []);
    assert.deepEqual((await rpc(s.ws, '_acpcode/approvals/pending', {})).result, { approvals: [] });
  } finally {
    await s.stop();
  }
});

test('the agent giving up closes the approval; a late yes gets "cancelled" and runs nothing', async () => {
  const s = await setup();
  try {
    const controller = new AbortController();
    const pending = postProxy(s.url, s.token, sendCall(5), controller.signal).catch(() => null);
    const approval = await waitApproval(s.ws);
    controller.abort(); // omp gave up: the proxy request ends
    await pending;
    await waitApproval(s.ws, 0);
    const late = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.equal(late.error?.code, -32001, JSON.stringify(late));
    assert.equal(late.error.message, 'cancelled');
    assert.deepEqual(s.mcp.calls, []);
  } finally {
    await s.stop();
  }
});

test('a token that is not full scope cannot answer a held call', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(6));
    const approval = await waitApproval(s.ws);
    const intent = (await connect(s.gw.url, auth(INTENT_TOKEN))).ws;
    const refused = await rpc(intent, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.ok(refused.error, JSON.stringify(refused));
    intent.close();
    assert.deepEqual(s.mcp.calls, [], 'the refused answer ran nothing');
    // The approval stays open for the owner.
    assert.equal((await rpc(s.ws, '_acpcode/approvals/pending', {})).result.approvals.length, 1);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'reject_once' });
    await pending;
  } finally {
    await s.stop();
  }
});

test('a read tool still runs with no approval', async () => {
  const s = await setup();
  try {
    const reply = await (await postProxy(s.url, s.token, { jsonrpc: '2.0', id: 7, method: 'tools/call', params: { name: 'mail_read_mail', arguments: {} } })).json();
    assert.equal(reply.result.content[0].text, 'mail: sent');
    assert.deepEqual((await rpc(s.ws, '_acpcode/approvals/pending', {})).result, { approvals: [] });
  } finally {
    await s.stop();
  }
});

test('the workspace overlay allows the Asks tool, so omp does not ask a second time', async () => {
  const s = await setup();
  try {
    const overlay = await readFile(join(s.gw.dirs.base, 'state', 'overlays', 'assistant', 'omp-overlay.yml'), 'utf8');
    assert.match(overlay, /mcp__gw_mail_send_mail: allow/);
    assert.match(overlay, /mcp__gw_mail_read_mail: allow/);
  } finally {
    await s.stop();
  }
});

// Every message a socket receives from now on.
function record(ws) {
  const seen = [];
  ws.on('message', (data) => seen.push(JSON.parse(data.toString())));
  return seen;
}

async function waitFor(seen, pred) {
  for (let i = 0; i < 100; i++) {
    const hit = seen.find(pred);
    if (hit) return hit;
    await sleep(50);
  }
  throw new Error(`no such message in ${JSON.stringify(seen.map((m) => m.params?.message?.method ?? m.method ?? 'response'))}`);
}

const eventOf = (method) => (m) => m.method === '_acpcode/event' && m.params.message.method === method;

// The events a new socket gets when it subscribes from the start.
async function replay(s) {
  const ws = (await connect(s.gw.url, auth())).ws;
  const seen = record(ws);
  const { result } = await rpc(ws, '_acpcode/sessions/subscribe', { sessionId: s.sid, afterSeq: 0 });
  for (let i = 0; i < 100; i++) {
    const events = seen.filter((m) => m.method === '_acpcode/event');
    if (events.length >= result.headSeq) {
      ws.close();
      return events;
    }
    await sleep(50);
  }
  throw new Error('the replay did not finish');
}

test('a subscriber gets the held call as a permission request; a replay shows it only while it is open', async () => {
  const s = await setup();
  try {
    const sub = (await connect(s.gw.url, auth())).ws;
    const seen = record(sub);
    await rpc(sub, '_acpcode/sessions/subscribe', { sessionId: s.sid, afterSeq: 0 });
    const plain = record(s.ws); // attached by session/new, not subscribed
    const pending = postProxy(s.url, s.token, sendCall(20));
    const approval = await waitApproval(s.ws);
    const event = await waitFor(seen, eventOf('session/request_permission'));
    const asked = event.params.message;
    assert.equal(asked.id, approval.approvalId);
    assert.equal(asked.params.sessionId, s.sid);
    assert.equal(asked.params.toolCall.title, 'mail: send_mail');
    assert.deepEqual(asked.params.toolCall.rawInput, SEND_ARGS);
    assert.deepEqual(asked.params.options.map((o) => o.optionId), ['allow_once', 'reject_once']);
    await waitFor(plain, (m) => m.method === 'session/request_permission' && m.id === approval.approvalId);
    const open = await replay(s);
    assert.ok(open.some((m) => m.params.seq === event.params.seq && eventOf('session/request_permission')(m)), 'replayed while open');

    await rpc(sub, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    await pending;
    const answered = await waitFor(seen, eventOf('_acpcode/approval_answered'));
    assert.ok(answered.params.seq > event.params.seq, 'the answer follows the request');
    assert.equal(s.mcp.calls.length, 1);
    const closed = await replay(s);
    assert.ok(!closed.some(eventOf('session/request_permission')), 'a closed held call is not replayed as a request');
    const skipped = closed.find((m) => m.params.seq === event.params.seq);
    assert.equal(skipped?.params.message.method, '_acpcode/skipped', 'its seq is kept');
    assert.deepEqual(closed.map((m) => m.params.seq), closed.map((_, i) => i + 1), 'no hole in seq');
    assert.ok(!JSON.stringify(closed).includes('pat@example.test'), 'the arguments are not replayed');
    sub.close();
  } finally {
    await s.stop();
  }
});

test('the plain JSON-RPC response of the current app answers a held call once', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(21));
    const approval = await waitApproval(s.ws);
    const respond = (optionId) =>
      s.ws.send(JSON.stringify({ jsonrpc: '2.0', id: approval.approvalId, result: { outcome: { outcome: 'selected', optionId } } }));
    const intent = (await connect(s.gw.url, auth(INTENT_TOKEN))).ws;
    intent.send(JSON.stringify({ jsonrpc: '2.0', id: approval.approvalId, result: { outcome: { outcome: 'selected', optionId: 'allow_once' } } }));
    await sleep(300);
    assert.equal((await rpc(s.ws, '_acpcode/approvals/pending', {})).result.approvals.length, 1, 'an intent token cannot answer');
    assert.deepEqual(s.mcp.calls, []);
    respond('allow_once');
    respond('allow_once');
    assert.equal((await (await pending).json()).result.content[0].text, 'mail: sent');
    assert.equal(s.mcp.calls.length, 1);
    intent.close();
  } finally {
    await s.stop();
  }
});

// The agent here accepts a prompt and never answers it, so a turn is open while the call is held.
const hangConfig = (dirs, config) => {
  productivityConfig(dirs, config);
  config.runners.assistant.envPassthrough.push('ACPCODE_TEST_HANG');
};

for (const scope of ['turn', 'agent']) {
  test(`a stop of the ${scope} closes a held call and runs nothing`, async () => {
    const s = await setup({}, { configFn: hangConfig, env: { ACPCODE_TEST_HANG: '1' } });
    try {
      s.ws.send(JSON.stringify({ jsonrpc: '2.0', id: 'turn', method: 'session/prompt', params: { sessionId: s.sid, prompt: [{ type: 'text', text: 'send it' }] } }));
      const pending = postProxy(s.url, s.token, sendCall(22)).then((r) => r.status === 200 ? r.json() : r.status, () => null);
      const approval = await waitApproval(s.ws);
      const stopped = await rpc(s.ws, '_acpcode/sessions/stop', { sessionId: s.sid, scope });
      assert.ok(stopped.result, JSON.stringify(stopped));
      await waitApproval(s.ws, 0);
      const late = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
      assert.equal(late.error?.code, -32001, JSON.stringify(late));
      const reply = await pending;
      if (reply && typeof reply === 'object') assert.equal(reply.result.isError, true);
      assert.deepEqual(s.mcp.calls, []);
    } finally {
      await s.stop();
    }
  });
}

test('the agent exiting closes a held call and runs nothing', async () => {
  const s = await setup();
  try {
    const pending = postProxy(s.url, s.token, sendCall(23)).then((r) => r.status === 200 ? r.json() : r.status, () => null);
    const approval = await waitApproval(s.ws);
    s.ws.send(JSON.stringify({ jsonrpc: '2.0', id: 'die', method: '_test/exit', params: { sessionId: s.sid } }));
    await waitApproval(s.ws, 0);
    const late = await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.equal(late.error?.code, -32001, JSON.stringify(late));
    const reply = await pending;
    if (reply && typeof reply === 'object') assert.equal(reply.result.isError, true);
    assert.deepEqual(s.mcp.calls, []);
    const dead = await postProxy(s.url, s.token, sendCall(24));
    assert.equal(dead.status, 401, 'the token of the dead agent is refused');
  } finally {
    await s.stop();
  }
});

test('after a restart a held call of the old gateway cannot be answered or replayed, and its id is not reused', async () => {
  const s = await setup();
  let next;
  try {
    const pending = postProxy(s.url, s.token, sendCall(25)).catch(() => null);
    const approval = await waitApproval(s.ws);
    process.kill(s.gw.pid, 'SIGKILL');
    await pending;
    await sleep(300);
    next = await spawnGateway(s.gw.config, { configDir: s.gw.dirs.base, env: { ACPCODE_TEST_RECORD_DIR: s.record } });
    const ws = (await connect(next.url, auth())).ws;
    const late = await rpc(ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'allow_once' });
    assert.equal(late.error?.code, -32001, JSON.stringify(late));
    const events = await replay({ gw: next, sid: s.sid });
    assert.ok(!events.some(eventOf('session/request_permission')), 'the dead request is not shown');
    assert.deepEqual(s.mcp.calls, []);

    // A call on the new gateway gets a new id, so the old answer cannot reach it.
    const made = await rpc(ws, 'session/new', { cwd: s.gw.dirs.workspace, mcpServers: [] });
    assert.ok(made.result?.sessionId, JSON.stringify(made));
    const [entry] = JSON.parse(await readFile(join(s.record, 'new.json'), 'utf8')).mcpServers;
    const second = postProxy(entry.url, entry.headers[0].value.replace(/^Bearer /, ''), sendCall(26));
    const fresh = await waitApproval(ws);
    assert.notEqual(fresh.approvalId, approval.approvalId);
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: fresh.approvalId, optionId: 'reject_once' });
    await second;
    assert.deepEqual(s.mcp.calls, []);
    ws.close();
  } finally {
    await next?.stop();
    await s.stop();
  }
});

// The gateway refuses to set auto-approve in the workspace (workspace-guard.test.mjs). This forces
// both switches on in the database, as an old or hand-edited row would have them (FR-59, D-142).
test('auto-approve on the project and the session has no effect on a held call or an agent request', async () => {
  const s = await setup();
  try {
    const db = new DatabaseSync(join(s.gw.dirs.base, 'state', 'gateway.db'));
    db.exec('PRAGMA busy_timeout = 5000');
    assert.equal(db.prepare('UPDATE projects SET auto_approve = 1 WHERE kind = ?').run('productivity').changes, 1);
    assert.equal(db.prepare('UPDATE sessions SET auto_approve = 1 WHERE session_id = ?').run(s.sid).changes, 1);
    db.close();

    const pending = postProxy(s.url, s.token, sendCall(20));
    const held = await waitApproval(s.ws);
    assert.deepEqual(s.mcp.calls, [], 'a held call ran before the owner answered');
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: held.approvalId, optionId: 'reject_once' });
    assert.equal((await (await pending).json()).result.isError, true);
    assert.deepEqual(s.mcp.calls, [], 'a rejected held call ran');

    // The agent's own permission request goes through the auto-approve path: it must wait too.
    const turn = rpc(s.ws, 'session/prompt', { sessionId: s.sid, prompt: [{ type: 'text', text: '[permission] go' }] });
    const asked = await waitApproval(s.ws);
    assert.equal(asked.sessionId, s.sid);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: asked.approvalId, cancelled: true });
    await turn;
    assert.ok(!JSON.stringify(s.gw.audit).includes('approval_auto'), 'an approval was answered automatically');
  } finally {
    await s.stop();
  }
});
