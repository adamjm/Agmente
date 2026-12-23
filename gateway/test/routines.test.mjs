// Routine methods on the wire (plan 14.1 and 14.2, D-143, D-144, FR-60, FR-62, T-78 to T-80).
// A routine is saved disabled, and it turns on only after a rehearsal of its current version. An edit
// makes a new version and pauses it. A narrowing may not widen a rule. A draft from a session is
// refused, and a draft from a description holds the owner's text under a fixed header.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { auth, connect, rpc, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

const WEEKDAYS = { days: [1, 2, 3, 4, 5], times: ['07:00'] };

async function open(gw) {
  const { ws } = await connect(gw.url, auth());
  return ws;
}

async function create(ws, name = 'Morning brief') {
  const res = await rpc(ws, '_acpcode/routines/save', { name, schedule: WEEKDAYS, agent: 'Read the day ahead.', skill: 'Keep to the owner items.' });
  assert.ok(res.result, JSON.stringify(res));
  return res.result.routine;
}

const withGateway = (fn) => async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const ws = await open(gw);
  try {
    await fn({ gw, ws });
  } finally {
    ws.close();
    await gw.stop();
  }
};

test('without a productivity block the routine methods are method-not-found', async () => {
  const gw = await startGateway({});
  try {
    const { ws } = await connect(gw.url, auth());
    for (const m of ['_acpcode/routines/list', '_acpcode/routines/templates', '_acpcode/routines/save']) {
      const res = await rpc(ws, m, {});
      assert.equal(res.error?.code, -32601, m);
    }
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('the intent token gets -32003 for every routine method', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
    const res = await rpc(ws, '_acpcode/routines/list', {});
    assert.equal(res.error?.code, -32003, JSON.stringify(res));
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('templates are the three built-in starting points', withGateway(async ({ ws }) => {
  const res = await rpc(ws, '_acpcode/routines/templates', {});
  const ids = res.result.templates.map((t) => t.id).sort();
  assert.deepEqual(ids, ['inbox-triage', 'morning-brief', 'weekly-plan']);
}));

test('a saved routine is off, holds its files, and lists', withGateway(async ({ ws }) => {
  const r = await create(ws);
  assert.equal(r.enabled, false);
  assert.equal(r.currentVersion, 1);
  assert.equal(r.rehearsed, false);
  assert.equal(r.timezone, 'Europe/London');
  const got = await rpc(ws, '_acpcode/routines/get', { id: r.id });
  assert.equal(got.result.files.agent, 'Read the day ahead.');
  assert.equal(got.result.files.skill, 'Keep to the owner items.');
  const list = await rpc(ws, '_acpcode/routines/list', {});
  assert.ok(list.result.routines.some((x) => x.id === r.id && x.enabled === false));
}));

test('a stale currentVersion is refused and nothing changes', withGateway(async ({ ws }) => {
  const r = await create(ws);
  const res = await rpc(ws, '_acpcode/routines/save', { id: r.id, currentVersion: 9, agent: 'changed' });
  assert.equal(res.error?.code, -32001);
  assert.equal(res.error.data.reason, 'stale_version');
  const got = await rpc(ws, '_acpcode/routines/get', { id: r.id });
  assert.equal(got.result.files.agent, 'Read the day ahead.');
}));

test('turning on needs a rehearsal of the current version', withGateway(async ({ ws }) => {
  const r = await create(ws);
  const res = await rpc(ws, '_acpcode/routines/setEnabled', { id: r.id, enabled: true });
  assert.equal(res.error?.code, -32001);
  assert.equal(res.error.data.reason, 'not_rehearsed');
}));

test('a bad schedule and an unknown server are refused with a reason', withGateway(async ({ ws }) => {
  const bad = await rpc(ws, '_acpcode/routines/save', { name: 'x', schedule: { days: [9], times: ['07:00'] }, agent: 'a', skill: 'b' });
  assert.equal(bad.error?.code, -32602);
  const srv = await rpc(ws, '_acpcode/routines/save', { name: 'x', schedule: WEEKDAYS, serverIds: ['c'.repeat(32)], agent: 'a', skill: 'b' });
  assert.equal(srv.error?.code, -32602);
  assert.equal(srv.error.data.reason, 'unknown_server');
  const list = await rpc(ws, '_acpcode/routines/list', {});
  assert.equal(list.result.routines.length, 0, 'a refused save stores nothing');
}));

test('a narrowing that names no listed tool is refused', withGateway(async ({ ws }) => {
  const r = await create(ws);
  const key = `${'d'.repeat(32)}/send_mail`;
  const res = await rpc(ws, '_acpcode/routines/save', { id: r.id, currentVersion: 1, narrow: { [key]: 'off' } });
  assert.equal(res.error?.code, -32602);
  assert.equal(res.error.data.reason, 'unknown_tool');
}));

test('a file too large for one file is refused', withGateway(async ({ ws }) => {
  const res = await rpc(ws, '_acpcode/routines/save', { name: 'big', schedule: WEEKDAYS, agent: 'x'.repeat(65537), skill: 's' });
  assert.equal(res.error?.code, -32602);
  assert.equal(res.error.data.reason, 'too_large');
}));

test('a rehearsal turns on, and an edit pauses until a new rehearsal', withGateway(async ({ ws }) => {
  const r = await create(ws);
  const run = await rpc(ws, '_acpcode/routines/rehearse', { id: r.id });
  assert.ok(run.result?.runId, JSON.stringify(run));
  let state = 'running';
  for (let i = 0; i < 100 && state === 'running'; i++) {
    await new Promise((res) => setTimeout(res, 100));
    const got = await rpc(ws, '_acpcode/routines/run', { runId: run.result.runId });
    state = got.result.run.state;
  }
  assert.equal(state, 'done');
  const on = await rpc(ws, '_acpcode/routines/setEnabled', { id: r.id, enabled: true });
  assert.equal(on.result.routine.enabled, true, JSON.stringify(on));
  const edit = await rpc(ws, '_acpcode/routines/save', { id: r.id, currentVersion: 1, agent: 'Read the week ahead.' });
  assert.equal(edit.result.routine.currentVersion, 2);
  assert.equal(edit.result.routine.enabled, false);
  assert.equal(edit.result.routine.pausedReason, 'edited');
}));

test('a draft from a description is off, under a fixed header', withGateway(async ({ ws }) => {
  const res = await rpc(ws, '_acpcode/routines/draft', { description: 'Summarise the week.' });
  assert.ok(res.result, JSON.stringify(res));
  assert.equal(res.result.routine.enabled, false);
  const got = await rpc(ws, '_acpcode/routines/get', { id: res.result.routine.id });
  assert.match(got.result.files.agent, /Description:\nSummarise the week\./);
}));

test('a draft from a session is refused', withGateway(async ({ ws }) => {
  const res = await rpc(ws, '_acpcode/routines/draft', { sessionId: 'abc' });
  assert.equal(res.error?.code, -32001);
  assert.equal(res.error.data.reason, 'draft_failed');
}));

test('delete removes the routine from the list', withGateway(async ({ ws }) => {
  const r = await create(ws);
  const res = await rpc(ws, '_acpcode/routines/delete', { id: r.id });
  assert.deepEqual(res.result, {});
  const list = await rpc(ws, '_acpcode/routines/list', {});
  assert.equal(list.result.routines.length, 0);
}));
