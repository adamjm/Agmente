// Stored proposals on the wire (plan 5.2, plan 12.4, D-141). The first tests cover the refusals: each
// is answered before any row is read or any upstream is reached. The last two queue a proposal from a
// routine run and count the calls a fake MCP server gets: one approval runs it once (T-67), and a
// gateway killed during the call never calls again (T-69). Edit and discard are covered in Go
// (internal/server/proposals_test.go).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, sleep, spawnGateway, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

const H = 'a'.repeat(64);

async function withBlock(fn) {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const { ws } = await connect(gw.url, auth());
  try {
    await fn(gw, ws);
  } finally {
    ws.close();
    await gw.stop();
  }
}

// Holds the run open for a while, so the test can call the proxy as the agent would.
const SLOW = '[chunks:40][slow:100]';

async function fakeMCP({ hang = false } = {}) {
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
      result = { tools: ['read_mail', 'send_mail'].map(tool) };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params?.name);
      if (hang) return; // never answered
      result = { content: [{ type: 'text', text: 'ok' }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, calls, close: () => new Promise((r) => { srv.close(r); srv.closeAllConnections(); }) };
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
    child.on('close', (code) => (code ? reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`)) : resolve(stdout)));
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

const proxy = (url, token, method, params) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json, text/event-stream', authorization: `Bearer ${token}` },
    body: JSON.stringify({ jsonrpc: '2.0', id: Math.floor(Math.random() * 1e9), method, params }),
  });

async function poll(fn, ms = 30_000, what = 'condition') {
  for (let i = 0; i < ms / 100; i++) {
    const v = await fn();
    if (v) return v;
    await sleep(100);
  }
  throw new Error(`timed out waiting for ${what}`);
}

// Starts a gateway with read_mail Runs and send_mail Asks, runs a routine whose agent asks to send,
// and returns the one pending proposal.
async function queueProposal(opts) {
  const mcp = await fakeMCP(opts);
  const record = await mkdtemp(join(tmpdir(), 'acpcode-approve-once-rec-'));
  const gw = await startGateway({}, { configFn: productivityConfig, env: { ACPCODE_TEST_RECORD_DIR: record } });
  const stop = async () => {
    await gw.stop();
    await mcp.close();
    await rm(record, { recursive: true, force: true });
  };
  try {
    const server = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
    await admin(gw, ['mcp-server', 'sync', server]);
    const listing = await admin(gw, ['tool-rule', 'list', server]);
    const rule = (tool, value, cls) => {
      const hash = listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
      return admin(gw, ['tool-rule', 'set', server, tool, '--rule', value, '--class', cls, '--reviewed', hash, ...(value === 'runs' ? ['--reversible', 'yes'] : [])]);
    };
    await rule('read_mail', 'runs', 'read');
    await rule('send_mail', 'asks', 'send');
    const ws = (await connect(gw.url, auth())).ws;

    const save = await rpc(ws, '_acpcode/routines/save', {
      name: 'Morning', agent: `${SLOW} sort the mail`, skill: 'Be brief.', serverIds: [server],
      schedule: { days: [1, 2, 3, 4, 5, 6, 7], times: ['03:00'] },
    });
    assert.ok(save.result?.routine, JSON.stringify(save));
    const routineId = save.result.routine.id;
    // A version runs only after a rehearsal that ends normally (D-150). The rehearsal's proposals are
    // never executable, so it is only here to count.
    const reh = await rpc(ws, '_acpcode/routines/rehearse', { id: routineId });
    assert.ok(reh.result?.runId, JSON.stringify(reh));
    await poll(async () => {
      const got = (await rpc(ws, '_acpcode/routines/run', { runId: reh.result.runId })).result;
      return got.run.state !== 'running' ? got : null;
    }, 30_000, 'the rehearsal to end');
    await rm(join(record, 'new.json'), { force: true });
    const run = await rpc(ws, '_acpcode/routines/runNow', { id: routineId });
    assert.ok(run.result?.runId, JSON.stringify(run));
    const runId = run.result.runId;

    // The run's agent token: the proxy entry the run's session received.
    const token = await poll(async () => {
      try {
        const params = JSON.parse(await readFile(join(record, 'new.json'), 'utf8'));
        return params.mcpServers[0].headers[0].value.replace(/^Bearer /, '');
      } catch (err) {
        if (err.code !== 'ENOENT' && !(err instanceof SyntaxError)) throw err;
        return null;
      }
    }, 30_000, 'the run session');
    const url = JSON.parse(await readFile(join(record, 'new.json'), 'utf8')).mcpServers[0].url;

    const asked = await (await proxy(url, token, 'tools/call', { name: 'mail_send_mail', arguments: { to: 'pat@example.test', subject: 'Hi' } })).json();
    assert.match(asked.result.content[0].text, /stored for the owner/, JSON.stringify(asked));
    assert.deepEqual(mcp.calls, [], 'a queued Asks call reached the server before approval');

    const ended = await poll(async () => {
      const got = (await rpc(ws, '_acpcode/routines/run', { runId })).result;
      return got.run.state !== 'running' ? got : null;
    }, 30_000, 'the run to end');
    assert.equal(ended.run.state, 'done', JSON.stringify(ended));

    const { proposals } = (await rpc(ws, '_acpcode/proposals/list', {})).result;
    const pending = proposals.filter((p) => p.state === 'pending' && p.tool === 'send_mail');
    assert.equal(pending.length, 1, JSON.stringify(proposals));
    const [p] = pending;
    assert.deepEqual(mcp.calls, [], 'storing the proposal called the server');

    return { gw, mcp, ws, p, stop };
  } catch (err) {
    await stop();
    throw err;
  }
}

test('without the productivity block the proposal methods are method not found', async () => {
  const gw = await startGateway({});
  const { ws } = await connect(gw.url, auth());
  try {
    for (const method of ['_acpcode/proposals/list', '_acpcode/proposals/approve', '_acpcode/proposals/discard']) {
      const res = await rpc(ws, method, { items: [], ids: [] });
      assert.equal(res.error?.code, -32601, `${method}: ${JSON.stringify(res)}`);
    }
  } finally {
    ws.close();
    await gw.stop();
  }
});

test('list with an empty store is an empty list; an unknown state is a bad parameter', async () => {
  await withBlock(async (_gw, ws) => {
    const ok = await rpc(ws, '_acpcode/proposals/list', {});
    assert.deepEqual(ok.result, { proposals: [] });
    const bad = await rpc(ws, '_acpcode/proposals/list', { state: 'gone' });
    assert.equal(bad.error?.code, -32602);
  });
});

test('get, edit and discard of an unknown id are refused with unknown_proposal, and change nothing', async () => {
  await withBlock(async (_gw, ws) => {
    for (const [method, params] of [
      ['_acpcode/proposals/get', { id: 'nope' }],
      ['_acpcode/proposals/discard', { ids: ['nope'] }],
      ['_acpcode/proposals/edit', { id: 'nope', argsHash: H, args: { to: 'x' } }],
      ['_acpcode/proposals/approve', { items: [{ id: 'nope', argsHash: H }] }],
    ]) {
      const res = await rpc(ws, method, params);
      assert.equal(res.error?.code, -32602, `${method}: ${JSON.stringify(res)}`);
      assert.equal(res.error?.data?.reason, 'unknown_proposal', method);
    }
  });
});

test('approve refuses a bad batch: empty, too many, repeated, extra keys, bad hash', async () => {
  await withBlock(async (_gw, ws) => {
    const many = Array.from({ length: 21 }, (_, i) => ({ id: `p${i}`, argsHash: H }));
    const cases = [
      { items: [] },
      { items: many },
      { items: [{ id: 'a', argsHash: H }, { id: 'a', argsHash: H }] },
      { items: [{ id: 'a', argsHash: H, args: {} }] },
      { items: [{ id: 'a', argsHash: 'short' }] },
      { items: [{ id: 'a' }] },
      { items: 'x' },
    ];
    for (const params of cases) {
      const res = await rpc(ws, '_acpcode/proposals/approve', params);
      assert.equal(res.error?.code, -32602, JSON.stringify(params).slice(0, 80));
    }
  });
});

test('discard refuses an empty list and a repeated id', async () => {
  await withBlock(async (_gw, ws) => {
    assert.equal((await rpc(ws, '_acpcode/proposals/discard', { ids: [] })).error?.code, -32602);
    assert.equal((await rpc(ws, '_acpcode/proposals/discard', { ids: ['a', 'a'] })).error?.code, -32602);
  });
});

test('edit refuses an args value that is not an object, and a bad hash, before any lookup', async () => {
  await withBlock(async (_gw, ws) => {
    assert.equal((await rpc(ws, '_acpcode/proposals/edit', { id: 'a', argsHash: H, args: ['x'] })).error?.code, -32602);
    assert.equal((await rpc(ws, '_acpcode/proposals/edit', { id: 'a', argsHash: 'no', args: {} })).error?.code, -32602);
  });
});

test('an intent token is refused with -32003 for every proposal method', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
  try {
    for (const [method, params] of [
      ['_acpcode/proposals/list', {}],
      ['_acpcode/proposals/approve', { items: [{ id: 'a', argsHash: H }] }],
      ['_acpcode/proposals/discard', { ids: ['a'] }],
    ]) {
      const res = await rpc(ws, method, params);
      assert.equal(res.error?.code, -32003, `${method}: ${JSON.stringify(res)}`);
    }
  } finally {
    ws.close();
    await gw.stop();
  }
});

test('a queued proposal runs once after approval of its exact arguments; a second approval runs nothing', async () => {
  const { mcp, ws, p, stop } = await queueProposal();
  try {
    // A wrong hash runs nothing.
    const wrong = await rpc(ws, '_acpcode/proposals/approve', { items: [{ id: p.id, argsHash: '0'.repeat(64) }] });
    assert.equal(wrong.result.results[0].reason, 'changed', JSON.stringify(wrong));
    assert.deepEqual(mcp.calls, []);

    // The owner approves the exact arguments once.
    const first = await rpc(ws, '_acpcode/proposals/approve', { items: [{ id: p.id, argsHash: p.argsHash }] });
    assert.equal(first.result.results[0].state, 'executed', JSON.stringify(first));
    assert.deepEqual(mcp.calls, ['send_mail'], 'approval ran the call once');

    // A second approval, with the same hash, runs nothing.
    const again = await rpc(ws, '_acpcode/proposals/approve', { items: [{ id: p.id, argsHash: p.argsHash }] });
    assert.equal(again.result.results[0].reason, 'already_decided', JSON.stringify(again));
    assert.deepEqual(mcp.calls, ['send_mail'], 'a second approval ran the call again');
  } finally {
    ws.close();
    await stop();
  }
});

test('a gateway killed during an approved call marks it unknown and never calls again', async () => {
  const { gw, mcp, ws, p, stop } = await queueProposal({ hang: true });
  let second;
  try {
    const approve = { items: [{ id: p.id, argsHash: p.argsHash }] };
    rpc(ws, '_acpcode/proposals/approve', approve).catch(() => {});
    await poll(async () => mcp.calls.length === 1, 30_000, 'the call to reach the server');
    process.kill(gw.pid, 'SIGKILL');
    ws.close();
    await poll(async () => {
      try {
        process.kill(gw.pid, 0);
        return false;
      } catch {
        return true;
      }
    }, 10_000, 'the gateway to die');

    second = await spawnGateway(gw.config, { configDir: gw.dirs.base });
    const after = (await connect(second.url, auth())).ws;
    const got = (await rpc(after, '_acpcode/proposals/get', { id: p.id })).result;
    assert.equal(got.proposal.state, 'unknown', JSON.stringify(got));
    const again = await rpc(after, '_acpcode/proposals/approve', approve);
    assert.equal(again.result.results[0].reason, 'already_decided', JSON.stringify(again));
    assert.deepEqual(mcp.calls, ['send_mail'], 'the call was made again after the restart');
    after.close();
  } finally {
    await second?.stop();
    await stop();
  }
});
