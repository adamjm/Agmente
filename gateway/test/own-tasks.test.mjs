// The gateway's own task list on the wire (simplify-build-plan section 6, D-180). No MCP server is needed:
// Today, Upcoming and Tasks show the tasks, the phone adds, finishes and undoes them with a stored client
// id, and the workspace agent sees two gateway tools: gateway_tasks_list (runs) and gateway_task_add (asks,
// as any change). A held add waits for the owner, and a rejected one adds nothing.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, makeDirs, rawConfig, rpc, sleep, spawnGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const TODAY = new Date().toISOString().slice(0, 10);
const CID = (n) => `6f1c2b3a-4d5e-4f60-8a71-9${String(n).padStart(3, '0')}c4d5e6f7`;
const HEX32 = /^[0-9a-f]{32}$/;

// The gateway, started from a fresh folder. stop() keeps the folder, so a restart reads the same state.
async function boot() {
  const dirs = await makeDirs();
  const rec = await mkdtemp(join(tmpdir(), 'acpcode-own-rec-'));
  const config = rawConfig(dirs.root, {});
  productivityConfig(dirs, config);
  const start = () => spawnGateway(config, { configDir: dirs.base, env: { ACPCODE_TEST_RECORD_DIR: rec } });
  return {
    dirs,
    rec,
    start,
    cleanup: async () => {
      await dirs.cleanup();
      await rm(rec, { recursive: true, force: true });
    },
  };
}

async function openTasks(gw) {
  const { ws } = await connect(gw.url, auth());
  return { ws, close: () => ws.close() };
}

const titles = (res) => res.result.sections.flatMap((s) => s.tasks).map((t) => t.title);

test('a fresh gateway with no server: the task list works, and the info says so', async () => {
  const h = await boot();
  const gw = await h.start();
  try {
    const { ws } = await connect(gw.url, auth());
    const info = await rpc(ws, '_acpcode/productivity/info', {});
    assert.equal(info.error, undefined, JSON.stringify(info));
    assert.deepEqual(info.result.sources, { tasks: null, events: null }, 'no server is used for tasks or calendar');

    const add = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Buy milk', due: TODAY, clientId: CID(1) });
    assert.equal(add.error, undefined, JSON.stringify(add));
    const item = add.result.item;
    assert.equal(item.serverId, 'gateway');
    assert.match(item.id, HEX32);
    assert.equal(item.title, 'Buy milk');
    assert.equal(item.due, TODAY);
    assert.equal(item.done, false);
    assert.equal(item.canComplete, true);

    const tasks = await rpc(ws, '_acpcode/productivity/tasks', {});
    assert.equal(tasks.error, undefined, JSON.stringify(tasks));
    assert.equal(tasks.result.openCount, 1);
    assert.equal(tasks.result.canAddTask, true, 'the gateway can always add to its own list');
    assert.ok(titles(tasks).includes('Buy milk'), JSON.stringify(tasks.result.sections));

    const today = await rpc(ws, '_acpcode/productivity/today', {});
    assert.equal(today.error, undefined, JSON.stringify(today));
    assert.ok(today.result.tasks.some((t) => t.title === 'Buy milk' && t.serverId === 'gateway'), JSON.stringify(today.result.tasks));

    const done = await rpc(ws, '_acpcode/productivity/act', { action: 'task_done', serverId: 'gateway', itemId: item.id });
    assert.equal(done.error, undefined, JSON.stringify(done));
    assert.equal(done.result.item.done, true);
    assert.equal((await rpc(ws, '_acpcode/productivity/tasks', {})).result.openCount, 0);

    const undo = await rpc(ws, '_acpcode/productivity/act', { action: 'task_undo', serverId: 'gateway', itemId: item.id });
    assert.equal(undo.error, undefined, JSON.stringify(undo));
    assert.equal(undo.result.item.done, false);
    assert.equal((await rpc(ws, '_acpcode/productivity/tasks', {})).result.openCount, 1);

    // Undo of a task that is already open changes nothing and is not an error.
    const again = await rpc(ws, '_acpcode/productivity/act', { action: 'task_undo', serverId: 'gateway', itemId: item.id });
    assert.equal(again.error, undefined, JSON.stringify(again));
    assert.equal(again.result.item.done, false);
    ws.close();
  } finally {
    await gw.stop();
    await h.cleanup();
  }
});

test('one client id makes one task, however many times it is sent', async () => {
  const h = await boot();
  const gw = await h.start();
  try {
    const { ws } = await connect(gw.url, auth());
    const first = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Pay rent', clientId: CID(2) });
    const second = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Pay rent', clientId: CID(2) });
    assert.equal(first.error, undefined, JSON.stringify(first));
    assert.deepEqual(second.result, first.result, 'a resend gets the first answer');
    assert.equal((await rpc(ws, '_acpcode/productivity/tasks', {})).result.openCount, 1);

    // The same client id for another title is refused, and nothing is added.
    const other = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Something else', clientId: CID(2) });
    assert.equal(other.error?.data?.reason, 'client_id_reused', JSON.stringify(other));
    assert.equal((await rpc(ws, '_acpcode/productivity/tasks', {})).result.openCount, 1);
    ws.close();
  } finally {
    await gw.stop();
    await h.cleanup();
  }
});

test('the task list survives a restart', async () => {
  const h = await boot();
  let gw = await h.start();
  try {
    const { ws } = await connect(gw.url, auth());
    const add = await rpc(ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Survive me', clientId: CID(3) });
    assert.equal(add.error, undefined, JSON.stringify(add));
    ws.close();
    await gw.stop();

    gw = await h.start();
    const again = await connect(gw.url, auth());
    const tasks = await rpc(again.ws, '_acpcode/productivity/tasks', {});
    assert.equal(tasks.result.openCount, 1, JSON.stringify(tasks));
    assert.ok(titles(tasks).includes('Survive me'));
    // The stored client id still answers a resend after the restart: no second task.
    const resend = await rpc(again.ws, '_acpcode/productivity/act', { action: 'task_add', title: 'Survive me', clientId: CID(3) });
    assert.deepEqual(resend.result, add.result);
    assert.equal((await rpc(again.ws, '_acpcode/productivity/tasks', {})).result.openCount, 1);
    again.ws.close();
  } finally {
    await gw.stop();
    await h.cleanup();
  }
});

test('a finish or undo of a task that is not on the list is refused, and nothing changes', async () => {
  const h = await boot();
  const gw = await h.start();
  try {
    const { ws } = await connect(gw.url, auth());
    const unknown = await rpc(ws, '_acpcode/productivity/act', { action: 'task_done', serverId: 'gateway', itemId: 'ffffffffffffffffffffffffffffffff' });
    assert.equal(unknown.error?.code, -32602, JSON.stringify(unknown));
    assert.equal(unknown.error?.data?.reason, 'unknown_item');
    const undo = await rpc(ws, '_acpcode/productivity/act', { action: 'task_undo', serverId: 'a'.repeat(32), itemId: 'ffffffffffffffffffffffffffffffff' });
    assert.equal(undo.error?.code, -32602, 'only the gateway list can be undone from here');
    ws.close();
  } finally {
    await gw.stop();
    await h.cleanup();
  }
});

// The workspace agent's two gateway tools. The session's proxy token is read from its session/new.
const postProxy = (url, token, body) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json, text/event-stream', ...(token ? { authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify(body),
  });

async function workspaceAgent(gw, h) {
  const { ws } = await connect(gw.url, auth());
  const created = await rpc(ws, 'session/new', { cwd: h.dirs.workspace, mcpServers: [] });
  assert.ok(created.result?.sessionId, JSON.stringify(created));
  const params = JSON.parse(await readFile(join(h.rec, 'new.json'), 'utf8'));
  const [entry] = params.mcpServers;
  return { ws, url: entry.url, token: entry.headers[0].value.replace(/^Bearer /, '') };
}

test('the workspace agent sees gateway_tasks_list (runs) and gateway_task_add (asks); a held add waits for the owner', async () => {
  const h = await boot();
  const gw = await h.start();
  try {
    const agent = await workspaceAgent(gw, h);
    const list = await (await postProxy(agent.url, agent.token, { jsonrpc: '2.0', id: 1, method: 'tools/list' })).json();
    const names = list.result.tools.map((t) => t.name).sort();
    assert.ok(names.includes('gateway_tasks_list') && names.includes('gateway_task_add'), JSON.stringify(names));

    // Reading runs at once; it shows the open tasks of the list.
    const read = await (await postProxy(agent.url, agent.token, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'gateway_tasks_list', arguments: {} } })).json();
    assert.equal(read.result.isError, undefined, JSON.stringify(read));

    // An add is held: the call does not return until the owner answers.
    const held = postProxy(agent.url, agent.token, { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'gateway_task_add', arguments: { title: 'Call the bank' } } });
    let pending = [];
    for (let i = 0; i < 50 && pending.length === 0; i++) {
      await sleep(100);
      pending = (await rpc(agent.ws, '_acpcode/approvals/pending', {})).result.approvals;
    }
    assert.equal(pending.length, 1, 'the add is waiting for the owner');
    const reject = await rpc(agent.ws, '_acpcode/approvals/answer', { approvalId: pending[0].approvalId, optionId: 'reject_once' });
    assert.equal(reject.error, undefined, JSON.stringify(reject));
    await held;
    assert.equal((await rpc(agent.ws, '_acpcode/productivity/tasks', {})).result.openCount, 0, 'a rejected add adds nothing');

    // The same call, allowed by the owner, adds the task.
    const second = postProxy(agent.url, agent.token, { jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: 'gateway_task_add', arguments: { title: 'Call the bank' } } });
    pending = [];
    for (let i = 0; i < 50 && pending.length === 0; i++) {
      await sleep(100);
      pending = (await rpc(agent.ws, '_acpcode/approvals/pending', {})).result.approvals;
    }
    const allow = await rpc(agent.ws, '_acpcode/approvals/answer', { approvalId: pending[0].approvalId, optionId: 'allow_once' });
    assert.equal(allow.error, undefined, JSON.stringify(allow));
    const done = await (await second).json();
    assert.equal(done.result.isError, undefined, JSON.stringify(done));
    const tasks = await rpc(agent.ws, '_acpcode/productivity/tasks', {});
    assert.ok(titles(tasks).includes('Call the bank'), 'the approved add is on the list');
    agent.ws.close();
  } finally {
    await gw.stop();
    await h.cleanup();
  }
});

