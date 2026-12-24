// Per-session auto-approve (D-124 amended, sub-tasks 2 and 3). A session's own setting overrides its
// project's switch. It is set at creation (`_meta["acpcode/autoApprove"]` on session/new, or
// `autoApprove` on _acpcode/sessions/create) or later (_acpcode/sessions/setAutoApprove). Only the
// full scope may set it, and the gateway's _meta key never reaches the agent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { auth, connect, FAKE_AGENT, hashToken, makeDirs, rpc, sleep, startGateway, TOKEN, useProject } from './helpers.mjs';

const INTENT_TOKEN = 'intent-token-abcdefghijklmnop';

/** A gateway whose fake agent writes its session/new params into a fresh folder, with an intent token. */
async function startRecording() {
  const recordDir = await mkdtemp(join(tmpdir(), 'acpcode-sess-autoapprove-'));
  const gw = await startGateway({
    agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_RECORD_DIR'] },
    tokens: [
      { id: 'phone', identity: 'owner', sha256: hashToken(TOKEN) },
      { id: 'intent', identity: 'owner', scope: 'intent', sha256: hashToken(INTENT_TOKEN) },
    ],
  }, { env: { ACPCODE_TEST_RECORD_DIR: recordDir } });
  const stop = gw.stop;
  gw.stop = async () => {
    await stop();
    await rm(recordDir, { recursive: true, force: true });
  };
  return { gw, recordDir };
}

/** The params the agent last received for a session/new, as JSON. */
const recordedNew = async (recordDir) => JSON.parse(readFileSync(join(recordDir, 'new.json'), 'utf8'));

function query(stateDir, sql, ...args) {
  const db = new DatabaseSync(join(stateDir, 'gateway.db'), { readOnly: true });
  try {
    return db.prepare(sql).all(...args);
  } finally {
    db.close();
  }
}

/** Registers the project with its switch set as asked (projectOn), then returns it. */
async function projectWith(gw, ws, projectOn) {
  const { project } = await useProject(gw, ws);
  if (projectOn) assert.equal((await rpc(ws, '_acpcode/projects/setAutoApprove', { projectId: project.id, enabled: true })).result.project.autoApprove, true);
  return project;
}

test('created on in a project that is off: the first permission request is answered by the gateway', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { project } = await useProject(gw, ws); // registers the project, off by default
    assert.equal(project.autoApprove, false);
    const created = await rpc(ws, '_acpcode/sessions/create', { cwd: gw.dirs.project, autoApprove: true, prompt: [{ type: 'text', text: 'hi' }] });
    assert.ok(created.result?.sessionId, `create: ${JSON.stringify(created.error)}`);
    const sid = created.result.sessionId;
    const index = (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((s) => s.sessionId === sid);
    assert.equal(index.autoApprove, true, 'the stored value is on');
    // sessions/create sends its own first prompt; wait for that turn to end, as the next test does.
    for (let i = 0; i < 300; i++) {
      const idx = (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((s) => s.sessionId === sid);
      if (idx && idx.status !== 'running') break;
      await sleep(20);
    }
    const done = await rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'run it [permission]' }] });
    assert.deepEqual(done.result, { stopReason: 'end_turn' });
    const row = query(gw.config.stateDir, 'SELECT answered_by FROM approvals WHERE session_id = ?', sid)[0];
    assert.equal(row.answered_by, 'auto', 'the request was answered with answered_by auto');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('created off in a project that is on: the request reaches the phone and is not auto-answered', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await projectWith(gw, ws, true);
    // sessions/create sends its own first prompt, so the session has a turn in flight. The gateway
    // refuses a second prompt while that turn runs (-32010), so the permission prompt is sent after
    // the creation turn has ended, with no prompt of its own in the create call.
    const created = await rpc(ws, '_acpcode/sessions/create', { cwd: gw.dirs.project, autoApprove: false, prompt: [{ type: 'text', text: 'hi' }] });
    const sid = created.result.sessionId;
    for (let i = 0; i < 300; i++) {
      const idx = (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((s) => s.sessionId === sid);
      if (idx && idx.status !== 'running') break;
      await sleep(20);
    }
    const turn = rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'run it [permission]' }] });
    const pending = async () => (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
    for (let i = 0; i < 300 && (await pending()).length === 0; i++) await sleep(10);
    const waiting = await pending();
    assert.equal(waiting.length, 1, 'the phone is asked');
    assert.equal(waiting[0].sessionId, sid);
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('session/new with _meta autoApprove on in a project that is off: the session is auto-approved', async () => {
  const { gw, recordDir } = await startRecording();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await useProject(gw, ws);
    const res = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode/autoApprove': true } });
    const sid = res.result.sessionId;
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    assert.equal(query(gw.config.stateDir, 'SELECT answered_by FROM approvals WHERE session_id = ?', sid)[0].answered_by, 'auto');
    ws.close();
  } finally {
    await gw.stop();
    await rm(recordDir, { recursive: true, force: true });
  }
});

test('the gateway key never reaches the agent, and an invalid type is refused before the agent starts', async () => {
  const { gw, recordDir } = await startRecording();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await useProject(gw, ws);
    const ok = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode/autoApprove': false } });
    assert.ok(ok.result?.sessionId);
    const got = await recordedNew(recordDir);
    assert.equal(got._meta?.['acpcode/autoApprove'], undefined, 'the agent must not see the key');
    const bad = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode/autoApprove': 'yes' } });
    assert.equal(bad.error?.code, -32602, 'a non-boolean value is -32602');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('an intent token may not set autoApprove on create or on session/new', async () => {
  const gw = await startGateway({
    tokens: [
      { id: 'phone', identity: 'owner', sha256: hashToken(TOKEN) },
      { id: 'intent', identity: 'owner', scope: 'intent', sha256: hashToken(INTENT_TOKEN) },
    ],
  });
  try {
    const phone = (await connect(gw.url, auth())).ws;
    await useProject(gw, phone);
    const intent = (await connect(gw.url, auth(INTENT_TOKEN))).ws;
    const create = await rpc(intent, '_acpcode/sessions/create', { cwd: gw.dirs.project, autoApprove: true, prompt: [{ type: 'text', text: 'hi' }] });
    assert.equal(create.error?.code, -32003, 'sessions/create with autoApprove is refused for intent');
    const sessionNew = await rpc(intent, 'session/new', { cwd: gw.dirs.project, _meta: { 'acpcode/autoApprove': true } });
    assert.equal(sessionNew.error?.code, -32003, 'session/new with _meta autoApprove is refused for intent');
    const set = await rpc(intent, '_acpcode/sessions/setAutoApprove', { sessionId: 'x', enabled: true });
    assert.equal(set.error?.code, -32003, 'setAutoApprove is refused for intent');
    phone.close();
    intent.close();
  } finally {
    await gw.stop();
  }
});

test('setAutoApprove on the wire: stored and effective values, unknown session and bad enabled', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws); // project off
    const on = await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true });
    assert.deepEqual(on.result, { sessionId, enabled: true, effective: true });
    const off = await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: false });
    assert.deepEqual(off.result, { sessionId, enabled: false, effective: false });
    const inherit = await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: null });
    assert.deepEqual(inherit.result, { sessionId, enabled: null, effective: false }, 'inherit follows the project (off)');
    assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: 'yes' })).error.code, -32602);
    const unknown = await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId: 'nope', enabled: true });
    assert.equal(unknown.error.code, -32602);
    assert.equal(unknown.error.data?.reason, 'unknown_session');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a session set on overrides a project that is off, and a session set off overrides a project that is on', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { project, sessionId } = await useProject(gw, ws); // project off
    await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true });
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    await rpc(ws, '_acpcode/projects/setAutoApprove', { projectId: project.id, enabled: true });
    await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: false });
    const turn = rpc(ws, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'run it [permission]' }] });
    for (let i = 0; i < 300; i++) {
      if ((await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals.length) break;
      await sleep(10);
    }
    const waiting = (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
    assert.equal(waiting.length, 1, 'session off over project on: the phone is asked');
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    ws.close();
  } finally {
    await gw.stop();
  }
});
