// Routine runs and rehearsals on the wire (D-141, D-143, D-144, FR-57, FR-58, FR-60, NFR-19): the
// real session start path. A fake MCP server counts the upstream calls. The routine's agent.md holds
// the fake agent's [slow] directive, so the run's turn stays open while the test calls the proxy with
// the one token the agent was given, as the agent would.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, sleep, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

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
      result = { tools: ['read_mail', 'send_mail', 'archive_mail', 'label_mail'].map(tool) };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params?.name);
      result =
        msg.params?.name === 'read_mail'
          ? { content: [], structuredContent: { tasks: [{ id: 'm-1', title: 'Reply to Priya' }] } }
          : { content: [{ type: 'text', text: 'ok' }] };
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
const callTool = async (s, name) => (await (await proxy(s.url, s.token, 'tools/call', { name: `mail_${name}`, arguments: {} })).json()).result;
const listTools = async (s) => (await (await proxy(s.url, s.token, 'tools/list')).json()).result.tools.map((t) => t.name).sort();

// read_mail Runs (read), send_mail Asks, archive_mail Runs (change), label_mail Off.
async function setup() {
  const mcp = await fakeMCP();
  const record = await mkdtemp(join(tmpdir(), 'acpcode-run-rec-'));
  const gw = await startGateway({}, { configFn: productivityConfig, env: { ACPCODE_TEST_RECORD_DIR: record } });
  const server = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
  await admin(gw, ['mcp-server', 'sync', server]);
  const listing = await admin(gw, ['tool-rule', 'list', server]);
  const rule = (tool, value, cls) => {
    const hash = listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
    return admin(gw, ['tool-rule', 'set', server, tool, '--rule', value, '--class', cls, ...(value === 'runs' ? ['--reversible', 'yes'] : []), '--reviewed', hash]);
  };
  await rule('read_mail', 'runs', 'read');
  await rule('send_mail', 'asks', 'send');
  await rule('archive_mail', 'runs', 'change');
  // A new tool asks (D-178); the owner sets label_mail Off, as the admin would.
  await rule('label_mail', 'off', 'change');
  const { ws } = await connect(gw.url, auth());

  const save = async (agent, extra = {}) => {
    const res = await rpc(ws, '_acpcode/routines/save', {
      name: 'Morning', agent, skill: 'Be brief.', serverIds: [server],
      schedule: { days: [1, 2, 3, 4, 5, 6, 7], times: ['03:00'] }, ...extra,
    });
    assert.ok(res.result?.routine, JSON.stringify(res));
    return res.result.routine.id;
  };
  const start = async (method, id) => {
    await rm(join(record, 'new.json'), { force: true });
    const res = await rpc(ws, `_acpcode/routines/${method}`, { id });
    assert.ok(res.result?.runId, JSON.stringify(res));
    return res.result.runId;
  };
  // The proxy entry the run's agent received.
  const session = async () => {
    for (let i = 0; i < 100; i++) {
      try {
        const params = JSON.parse(await readFile(join(record, 'new.json'), 'utf8'));
        assert.ok(!JSON.stringify(params).includes('acpcode/routineRun'), 'the run marker reached the agent');
        const [entry] = params.mcpServers;
        return { url: entry.url, token: entry.headers[0].value.replace(/^Bearer /, '') };
      } catch (err) {
        if (err.code !== 'ENOENT' && !(err instanceof SyntaxError)) throw err;
        await sleep(50);
      }
    }
    throw new Error('the run made no session');
  };
  const getRun = async (runId) => (await rpc(ws, '_acpcode/routines/run', { runId })).result;
  const sessionOf = async (runId) => {
    for (let i = 0; i < 100; i++) {
      const sid = (await getRun(runId)).run.sessionId;
      if (sid) return sid;
      await sleep(50);
    }
    throw new Error('the run has no session');
  };
  const ended = async (runId, ms = 30_000) => {
    for (let i = 0; i < ms / 100; i++) {
      const got = await getRun(runId);
      if (got.run.state !== 'running') return got;
      await sleep(100);
    }
    throw new Error('the run did not end');
  };
  const prompts = async () =>
    (await readFile(join(record, 'calls.jsonl'), 'utf8')).trim().split('\n').map((l) => JSON.parse(l)).filter((c) => c.method === 'session/prompt');
  const stop = async () => {
    ws.close();
    await gw.stop();
    await mcp.close();
    await rm(record, { recursive: true, force: true });
  };
  return { gw, mcp, ws, record, server, rule, save, start, session, sessionOf, ended, getRun, prompts, stop };
}

const SLOW = '[chunks:40][slow:100]';

test('a rehearsal writes nothing and counts only when it ran to the end; a run stores Asks calls and keeps its rules', async () => {
  const s = await setup();
  try {
    const id = await s.save(`${SLOW} sort the mail`, { narrow: { [`${s.server}/archive_mail`]: 'off' } });
    const view = async () => (await rpc(s.ws, '_acpcode/routines/get', { id })).result.routine;

    // A stopped rehearsal does not count.
    const first = await s.start('rehearse', id);
    await s.session();
    const sid1 = await s.sessionOf(first);
    await sleep(300);
    const stopped = await rpc(s.ws, '_acpcode/sessions/stop', { sessionId: sid1, scope: 'turn' });
    assert.equal(stopped.result?.outcome, 'cancelled', JSON.stringify(stopped));
    const firstEnd = await s.ended(first);
    assert.equal(firstEnd.run.state, 'failed', JSON.stringify(firstEnd));
    assert.equal((await view()).rehearsed, false, 'a cancelled rehearsal must not count');

    // A rehearsal that ends: the read tool runs, every other call is recorded only.
    const second = await s.start('rehearse', id);
    const reh = await s.session();
    // The own list's two tools are listed too (D-180); this test checks the mail tools the routine narrows.
    assert.deepEqual((await listTools(reh)).filter((name) => !name.startsWith("gateway_")), ["mail_read_mail", "mail_send_mail"]);
    await callTool(reh, 'read_mail');
    await callTool(reh, 'send_mail');
    assert.equal((await callTool(reh, 'archive_mail')).isError, true, 'the narrowed-off tool is refused');
    assert.deepEqual(s.mcp.calls, ['read_mail']);
    const secondEnd = await s.ended(second);
    assert.equal(secondEnd.run.state, 'done', JSON.stringify(secondEnd));
    assert.equal(secondEnd.proposals.length, 1);
    assert.equal(secondEnd.proposals[0].rehearsal, true);
    assert.equal((await view()).rehearsed, true);
    assert.equal((await proxy(reh.url, reh.token, 'ping')).status, 401, 'the run token ends with the run');

    // A real run. The mapping says read_mail gives tasks, so what the run reads with it can be noted.
    await admin(s.gw, ['mcp-server', 'mapping', 'put', s.server],
      JSON.stringify({ tasks: { tool: 'read_mail', list: 'tasks', fields: { id: 'id', title: 'title' } } }));
    s.mcp.calls.length = 0;
    const third = await s.start('runNow', id);
    const run = await s.session();
    // A real run also has gateway_note (run_note.go); a rehearsal above does not.
    // The own list's two tools are listed too (D-180); this test checks the note and the mail tools.
    assert.deepEqual((await listTools(run)).filter((name) => !name.startsWith("gateway_task")), ["gateway_note", "mail_read_mail", "mail_send_mail"]);
    // A note on an item this run has not read is refused, and calls nothing upstream.
    const noteCall = async () => (await (await proxy(run.url, run.token, 'tools/call', {
      name: 'gateway_note', arguments: { itemKind: 'task', itemId: 'm-1', note: 'Call back' },
    })).json()).result;
    const early = await noteCall();
    assert.equal(early.isError, true, JSON.stringify(early));
    assert.match(early.content[0].text, /not returned to this run/);
    assert.deepEqual(s.mcp.calls, [], 'a note called upstream');
    // Loosened while the run is open: label_mail was off at its start and stays unusable.
    await s.rule('label_mail', 'runs', 'read');
    await s.rule('send_mail', 'runs', 'change');
    assert.equal((await callTool(run, 'label_mail')).isError, true, 'a rule loosened mid-run widened the run');
    const asked = await callTool(run, 'send_mail');
    assert.match(asked.content[0].text, /stored for the owner/);
    assert.deepEqual(s.mcp.calls, [], 'a loosened Asks rule sent the call');
    await callTool(run, 'read_mail');
    assert.deepEqual(s.mcp.calls, ['read_mail']);
    const stored = await noteCall();
    assert.ok(!stored.isError, JSON.stringify(stored));
    const tasks = (await rpc(s.ws, '_acpcode/productivity/tasks', {})).result;
    const [task] = tasks.sections.flatMap((x) => x.tasks);
    assert.equal(task?.assistantNote?.text, 'Call back', JSON.stringify(tasks));
    assert.equal(task.assistantNote.by, 'assistant');
    assert.equal(task.assistantNote.runId, third);
    // Tightened while the run is open: it applies at once.
    await admin(s.gw, ['tool-rule', 'set', s.server, 'read_mail', '--rule', 'off']);
    assert.equal((await callTool(run, 'read_mail')).isError, true);

    const thirdEnd = await s.ended(third);
    assert.equal(thirdEnd.run.state, 'done', JSON.stringify(thirdEnd));
    assert.equal(thirdEnd.proposals.length, 1);
    assert.equal(thirdEnd.proposals[0].state, 'pending');
    assert.equal(thirdEnd.proposals[0].rehearsal, false);
    const sent = (await s.prompts()).at(-1).params;
    assert.equal(sent.sessionId, thirdEnd.run.sessionId);
    assert.match(sent.prompt[0].text, /<agent\.md>\n\[chunks:40\]\[slow:100\] sort the mail/);
    assert.equal((await proxy(run.url, run.token, 'ping')).status, 401);
    assert.ok(!JSON.stringify(s.gw.audit).includes(run.token), 'a token was logged');

    // Opening the finished run's session again gives it no tools: it must not come back as a live session that holds and runs calls.
    const runSid = thirdEnd.run.sessionId;
    const set = await rpc(s.ws, '_acpcode/mcp/servers/setEnabled', { sessionId: runSid, ids: [s.server] });
    assert.equal(set.error?.data?.reason, 'productivity', JSON.stringify(set));
    // Close it first, so the load reaches the agent and is not answered from the gateway's cache.
    assert.ok((await rpc(s.ws, 'session/close', { sessionId: runSid })).result);
    await rm(join(s.record, 'load.json'), { force: true });
    const loaded = await rpc(s.ws, 'session/load', { sessionId: runSid, cwd: s.gw.dirs.workspace, mcpServers: [] });
    assert.ok(loaded.result, JSON.stringify(loaded));
    assert.deepEqual(JSON.parse(await readFile(join(s.record, 'load.json'), 'utf8')).mcpServers, []);
  } finally {
    await s.stop();
  }
});

test('a phone cannot start a run session by sending the run marker', async () => {
  const s = await setup();
  try {
    const made = await rpc(s.ws, 'session/new', {
      cwd: s.gw.dirs.workspace, mcpServers: [], _meta: { 'acpcode/routineRun': '00'.repeat(16) },
    });
    assert.ok(made.result?.sessionId, JSON.stringify(made));
    const live = await s.session(); // also asserts that the agent never saw the marker
    // An ordinary session: the Asks call is held for the owner, not stored for a run.
    const held = callTool(live, 'send_mail');
    let approvals = [];
    for (let i = 0; i < 100 && approvals.length === 0; i++) {
      ({ approvals } = (await rpc(s.ws, '_acpcode/approvals/pending', {})).result);
      await sleep(50);
    }
    assert.equal(approvals.length, 1);
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approvals[0].approvalId, optionId: 'reject_once' });
    assert.equal((await held).isError, true);
    assert.deepEqual(s.mcp.calls, []);
  } finally {
    await s.stop();
  }
});

test('starts that arrive together open at most two runs, and one per routine', async () => {
  const s = await setup();
  const others = [];
  try {
    const ids = [];
    for (let i = 0; i < 3; i++) ids.push(await s.save(`${SLOW} job ${i}`));
    const answers = await Promise.all([ids[0], ids[0], ids[1], ids[2]].map(async (id) => {
      const { ws } = await connect(s.gw.url, auth());
      others.push(ws);
      return rpc(ws, '_acpcode/routines/rehearse', { id });
    }));
    assert.equal(answers.filter((a) => a.result?.runId).length, 2, JSON.stringify(answers));
    for (const a of answers.filter((x) => x.error)) assert.ok(['run_open', 'capacity'].includes(a.error.data?.reason), JSON.stringify(a));
  } finally {
    for (const ws of others) ws.close();
    await s.stop();
  }
});

// The shortest time limit a routine can have is one minute, so this test takes a little over that.
test('a run is stopped at its time limit and fails', { timeout: 150_000 }, async () => {
  const s = await setup();
  try {
    const id = await s.save('[chunks:900][slow:100] never finishes', { limits: { runMinutes: 1 } });
    const runId = await s.start('rehearse', id);
    const run = await s.session();
    const end = await s.ended(runId, 100_000);
    assert.equal(end.run.state, 'failed', JSON.stringify(end));
    assert.equal(end.run.errorCode, 'time_limit');
    assert.equal(end.stopped, true);
    assert.equal((await proxy(run.url, run.token, 'ping')).status, 401);
    assert.equal((await rpc(s.ws, '_acpcode/routines/get', { id })).result.routine.rehearsed, false);
  } finally {
    await s.stop();
  }
});
