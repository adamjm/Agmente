// Today, Upcoming, Tasks, refresh and act on the wire (docs/design/productivity-area-plan.md 5.2, 13.2
// to 13.4). Two fake MCP servers stand in for the owner's mail and calendar. The first one records
// every tools/call it receives, and the test reads that log. The second one is registered and then
// stopped, so its refresh fails with a fixed word while the first one's rows stay fresh.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

const TOOLS = ['list_events', 'list_tasks', 'create_task', 'complete_task'];
const TODAY = new Date().toISOString().slice(0, 10);

// A fake MCP server. Its calls log is served on GET /calls.
async function fakeMCP({ manyTasks = 0 } = {}) {
  const calls = [];
  const srv = createServer(async (req, res) => {
    if (req.method === 'GET' && req.url === '/calls') {
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(calls));
      return;
    }
    let body = '';
    for await (const chunk of req) body += chunk;
    const msg = JSON.parse(body);
    if (msg.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let result;
    if (msg.method === 'initialize') {
      result = { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fake', version: '1' } };
    } else if (msg.method === 'tools/list') {
      result = { tools: TOOLS.map((name) => ({ name, description: `${name} does a thing`, inputSchema: { type: 'object', properties: {} } })) };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params.name);
      result = answer(msg.params.name, manyTasks);
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return {
    url: `http://127.0.0.1:${srv.address().port}/mcp`,
    calls: async () => (await fetch(`http://127.0.0.1:${srv.address().port}/calls`)).json(),
    close: () => new Promise((r) => srv.close(r)),
  };
}

// The answers of the fake tools, with dates relative to today so the day views have something to show.
function answer(name, manyTasks = 0) {
  switch (name) {
    case 'list_events':
      return { structuredContent: { events: [
        { id: 'e1', summary: 'Design sync', start: `${TODAY}T10:00:00Z`, end: `${TODAY}T11:00:00Z`, location: 'Room 4', attendees: [{ displayName: 'Lena' }] },
        { id: 'e2', summary: 'Standup', start: `${TODAY}T10:30:00Z`, end: `${TODAY}T10:45:00Z` },
      ] } };
    case 'list_tasks':
      if (manyTasks > 0) {
        // Tasks with no due date fall in the Later section, one page of 20 at a time.
        return { structuredContent: { tasks: Array.from({ length: manyTasks }, (_, i) => ({ id: `t${String(i).padStart(3, '0')}`, title: `Task ${i}`, due: null, done: false })) } };
      }
      return { structuredContent: { tasks: [{ id: 't1', title: 'Renew passport', due: TODAY, done: false }, { id: 't2', title: 'File taxes', due: null, done: false }] } };
    default:
      return { content: [{ type: 'text', text: 'done' }] };
  }
}

// The admin command, run against the gateway's own config file.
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

const MAPPING = {
  events: { tool: 'list_events', args: { start: '{from}', end: '{to}' }, list: 'events',
    fields: { id: 'id', title: 'summary', start: 'start', end: 'end', location: 'location', people: 'attendees[].displayName' } },
  tasks: { tool: 'list_tasks', list: 'tasks', fields: { id: 'id', title: 'title', due: 'due', done: 'done' } },
  writes: {
    task_add: { tool: 'create_task', args: { title: '{title}', due: '{due}' } },
    task_done: { tool: 'complete_task', args: { id: '{id}' } },
  },
};

// Registers a server, syncs its catalogue and sets the owner's rules: reads run, the writes are asked.
async function register(gw, mcp, name, rules) {
  const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name, transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
  await admin(gw, ['mcp-server', 'sync', id]);
  const listing = await admin(gw, ['tool-rule', 'list', id]);
  const reviewed = (tool) => listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
  for (const [tool, [rule, cls]] of Object.entries(rules)) {
    await admin(gw, ['tool-rule', 'set', id, tool, '--rule', rule, '--class', cls, ...(rule === 'off' ? [] : ['--reversible', 'yes']), '--reviewed', reviewed(tool)]);
  }
  return id;
}

const withGateway = (fn) => async () => {
  const mcp = await fakeMCP();
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    await fn({ gw, mcp });
  } finally {
    await gw.stop();
    await mcp.close();
  }
};

test('the methods are method-not-found without the productivity block', async () => {
  const gw = await startGateway({});
  try {
    const { ws } = await connect(gw.url, auth());
    for (const method of ['_acpcode/productivity/today', '_acpcode/productivity/upcoming', '_acpcode/productivity/tasks', '_acpcode/productivity/refresh', '_acpcode/productivity/act']) {
      const res = await rpc(ws, method, {});
      assert.equal(res.error?.code, -32601, `${method}: ${JSON.stringify(res)}`);
    }
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a token that is not full scope is refused with -32003', withGateway(async ({ gw }) => {
  const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
  for (const method of ['_acpcode/productivity/today', '_acpcode/productivity/tasks', '_acpcode/productivity/refresh']) {
    const res = await rpc(ws, method, {});
    assert.equal(res.error?.code, -32003, `${method}: ${JSON.stringify(res)}`);
  }
  const act = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'x', clientId: '11111111-2222-4333-8444-555555555555' });
  assert.equal(act.error?.code, -32003, JSON.stringify(act));
  ws.close();
}));

test('only mapped read tools that run are called; one server down leaves the other fresh', async () => {
  const mcp = await fakeMCP();
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const mail = await register(gw, mcp, 'calendar', {
      list_events: ['runs', 'read'], list_tasks: ['off', 'read'], create_task: ['asks', 'change'], complete_task: ['asks', 'change'],
    });
    // A second server, registered while it is up and then stopped before any read.
    const down = await fakeMCP();
    const other = await register(gw, down, 'stale', { list_events: ['runs', 'read'] });
    await down.close();
    await admin(gw, ['mcp-server', 'mapping', 'put', mail], JSON.stringify(MAPPING));
    await admin(gw, ['mcp-server', 'mapping', 'put', other], JSON.stringify({ events: MAPPING.events }));

    const { ws } = await connect(gw.url, auth());
    const today = await rpc(ws, '_acpcode/productivity/today', {});
    assert.equal(today.error, undefined, JSON.stringify(today));
    const r = today.result;
    assert.equal(r.configured, true);
    assert.equal(r.timezone, 'Europe/London');
    const events = r.events.filter((e) => e.serverId === mail);
    assert.deepEqual(events.map((e) => e.title).sort(), ['Design sync', 'Standup']);
    const design = events.find((e) => e.title === 'Design sync');
    assert.deepEqual(design.people, ['Lena']);
    assert.equal(design.location, 'Room 4');
    assert.deepEqual(design.flags, [], 'the first event is not early and not a clash');
    assert.ok(r.events.some((e) => e.flags.includes('clash')), 'the overlapping standup is flagged as a clash');

    const src = (serverId, kind) => r.sources.find((s) => s.serverId === serverId && s.kind === kind);
    assert.equal(src(mail, 'events').ok, true);
    assert.equal(src(mail, 'tasks').ok, false);
    assert.equal(src(mail, 'tasks').errorCode, 'rule_off');
    assert.equal(src(other, 'events').ok, false);
    assert.equal(src(other, 'events').errorCode, 'server_offline', 'a down server gives a fixed word');
    assert.equal(JSON.stringify(r).includes('127.0.0.1'), false, 'no URL in the answer');

    const calls = await mcp.calls();
    assert.ok(calls.length > 0 && calls.every((c) => c === 'list_events'), `calls = ${JSON.stringify(calls)}`);
    ws.close();
  } finally {
    await gw.stop();
    await mcp.close();
  }
});

test('upcoming, tasks and today return the section 5.2 shapes, with lists never null', withGateway(async ({ gw, mcp }) => {
  const id = await register(gw, mcp, 'calendar', {
    list_events: ['runs', 'read'], list_tasks: ['runs', 'read'], create_task: ['asks', 'change'], complete_task: ['asks', 'change'],
  });
  await admin(gw, ['mcp-server', 'mapping', 'put', id], JSON.stringify(MAPPING));
  const { ws } = await connect(gw.url, auth());

  const up = await rpc(ws, '_acpcode/productivity/upcoming', { days: 3 });
  assert.equal(up.error, undefined, JSON.stringify(up));
  assert.equal(up.result.days.length, 3);
  assert.equal(up.result.from, up.result.days[0].date);
  for (const d of up.result.days) {
    assert.ok(Array.isArray(d.events) && Array.isArray(d.due) && Array.isArray(d.routines) && Array.isArray(d.proposed) && Array.isArray(d.flags), JSON.stringify(d));
  }
  const bad = await rpc(ws, '_acpcode/productivity/upcoming', { days: 0 });
  assert.equal(bad.error?.code, -32602);

  const tasks = await rpc(ws, '_acpcode/productivity/tasks', {});
  assert.equal(tasks.error, undefined, JSON.stringify(tasks));
  assert.equal(tasks.result.openCount, 2);
  const ids = tasks.result.sections.map((s) => s.id);
  assert.ok(ids.includes('today') && ids.includes('later'), JSON.stringify(ids));
  const today = tasks.result.sections.find((s) => s.id === 'today');
  assert.equal(today.tasks[0].title, 'Renew passport');
  assert.equal(today.tasks[0].canComplete, true);
  assert.ok(Array.isArray(tasks.result.proposals));
  ws.close();
}));

test('act: one upstream call per clientId; a rule that is off is refused with no call', withGateway(async ({ gw, mcp }) => {
  const id = await register(gw, mcp, 'calendar', {
    list_events: ['runs', 'read'], list_tasks: ['runs', 'read'], create_task: ['asks', 'change'], complete_task: ['off', 'change'],
  });
  await admin(gw, ['mcp-server', 'mapping', 'put', id], JSON.stringify(MAPPING));
  const { ws } = await connect(gw.url, auth());
  await rpc(ws, '_acpcode/productivity/today', {}); // reads the cache

  const clientId = '6f1c2b3a-4d5e-4f60-8a71-92b3c4d5e6f7';
  const first = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Buy milk', due: TODAY, clientId });
  assert.equal(first.error, undefined, JSON.stringify(first));
  const again = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Buy milk', due: TODAY, clientId });
  assert.deepEqual(again.result, first.result, 'a resend gets the same answer');
  let calls = await mcp.calls();
  assert.equal(calls.filter((c) => c === 'create_task').length, 1, `calls = ${JSON.stringify(calls)}`);

  const refused = await rpc(ws, '_acpcode/productivity/act', { action: 'task_done', serverId: id, itemId: 't1', clientId: '7a2d3c4b-5e6f-4a71-8b92-a3b4c5d6e7f8' });
  assert.equal(refused.error?.code, -32001, JSON.stringify(refused));
  assert.equal(refused.error.data.reason, 'rule_off');
  calls = await mcp.calls();
  assert.equal(calls.includes('complete_task'), false, 'a refused act calls nothing');

  const unknown = await rpc(ws, '_acpcode/productivity/act', { action: 'task_done', serverId: id, itemId: 'nope', clientId: '8b3e4d5c-6f70-4b82-9ca3-b4c5d6e7f809' });
  assert.equal(unknown.error?.code, -32602, JSON.stringify(unknown));
  ws.close();
}));

test('act: a tool the owner has not marked reversible is not called by a tap (FR-83)', withGateway(async ({ gw, mcp }) => {
  const id = await register(gw, mcp, 'calendar', {
    list_events: ['runs', 'read'], list_tasks: ['runs', 'read'], create_task: ['asks', 'change'], complete_task: ['asks', 'change'],
  });
  await admin(gw, ['mcp-server', 'mapping', 'put', id], JSON.stringify(MAPPING));
  const listing = await admin(gw, ['tool-rule', 'list', id]);
  const hash = listing.split('\n').find((l) => l.includes('"complete_task"')).match(/schema=(\S+)/)[1];
  await admin(gw, ['tool-rule', 'set', id, 'complete_task', '--rule', 'asks', '--reversible', 'no', '--reviewed', hash]);
  const { ws } = await connect(gw.url, auth());
  const tasks = await rpc(ws, '_acpcode/productivity/tasks', {});
  assert.equal(tasks.result.sections.find((s) => s.id === 'today').tasks[0].canComplete, false, JSON.stringify(tasks));
  const res = await rpc(ws, '_acpcode/productivity/act', { action: 'task_done', serverId: id, itemId: 't1', clientId: '9c4f5e6d-7081-4c93-8db4-c5d6e7f80910' });
  assert.equal(res.error?.data?.reason, 'irreversible', JSON.stringify(res));
  assert.equal((await mcp.calls()).includes('complete_task'), false);
  ws.close();
}));

test('refresh is refused a second time within 30 s', withGateway(async ({ gw, mcp }) => {
  await register(gw, mcp, 'calendar', { list_events: ['runs', 'read'] });
  const { ws } = await connect(gw.url, auth());
  const first = await rpc(ws, '_acpcode/productivity/refresh', {});
  assert.equal(first.error, undefined, JSON.stringify(first));
  const second = await rpc(ws, '_acpcode/productivity/refresh', {});
  assert.equal(second.error?.code, -32001);
  assert.equal(second.error.data.reason, 'too_soon');
  ws.close();
}));

test('the Later section pages by cursor, and a bad cursor is refused with -32602', async () => {
  const mcp = await fakeMCP({ manyTasks: 45 });
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const id = await register(gw, mcp, 'calendar', {
      list_events: ['runs', 'read'], list_tasks: ['runs', 'read'], create_task: ['asks', 'change'], complete_task: ['asks', 'change'],
    });
    await admin(gw, ['mcp-server', 'mapping', 'put', id], JSON.stringify(MAPPING));
    const { ws } = await connect(gw.url, auth());

    const later = (res) => res.sections.find((s) => s.id === 'later');
    const whole = await rpc(ws, '_acpcode/productivity/tasks', {});
    assert.equal(whole.error, undefined, JSON.stringify(whole));
    assert.equal(later(whole.result).tasks.length, 45, 'a client that does not page gets every task');
    assert.equal(whole.result.nextCursor, undefined);

    const pages = [];
    for (let cursor = ''; cursor !== undefined && pages.length < 5; cursor = pages.at(-1).nextCursor) {
      const page = await rpc(ws, '_acpcode/productivity/tasks', { cursor });
      assert.equal(page.error, undefined, JSON.stringify(page));
      assert.equal(later(page.result).total, 45, 'the total is not paged');
      pages.push(page.result);
    }
    assert.deepEqual(pages.map((p) => later(p).tasks.length), [20, 20, 5]);

    // The three pages hold every task once, in the order of the whole list.
    assert.deepEqual(pages.flatMap((p) => later(p).tasks.map((t) => t.id)), later(whole.result).tasks.map((t) => t.id));

    for (const cursor of ['-1', 'abc', '20', 20]) {
      const bad = await rpc(ws, '_acpcode/productivity/tasks', { cursor });
      assert.equal(bad.error?.code, -32602, `cursor ${JSON.stringify(cursor)}: ${JSON.stringify(bad)}`);
    }
    ws.close();
  } finally {
    await gw.stop();
    await mcp.close();
  }
});
