// Acting without asking, per session (simplify 5, D-179; amends D-124 and D-128). A session acts
// without asking only when its own setting is on. The setting is off for every session, is set at
// creation (`_meta["acpcode/autoApprove"]` on session/new, or `autoApprove` on _acpcode/sessions/create)
// or later (_acpcode/sessions/setAutoApprove), and only the full scope may set it. The project-wide
// switch is gone (method not found), and an upgrade clears every stored setting. The gateway's _meta
// key never reaches the agent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { mkdir, mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import {
  auth, connect, FAKE_AGENT, hashToken, makeDirs, rawConfig, rpc, sleep, spawnGateway, startGateway, TOKEN, useProject,
} from './helpers.mjs';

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

/**
 * A gateway that can be stopped and started again on the same folders, so a test can restart it or
 * change its database while it is down. startGateway removes its folders on stop, so this does not use it.
 */
async function startKeeping(overrides = {}) {
  const dirs = await makeDirs();
  const config = rawConfig(dirs.root, overrides);
  let proc = await spawnGateway(config, { configDir: dirs.base });
  return {
    dirs,
    config,
    get url() { return proc.url; },
    get audit() { return proc.audit; },
    waitForAudit: (pred, ms) => proc.waitForAudit(pred, ms),
    async restart() {
      await proc.stop();
      proc = await spawnGateway(config, { configDir: dirs.base });
    },
    async stopProcess() { await proc.stop(); },
    async stop() {
      await proc.stop();
      await dirs.cleanup();
    },
  };
}

function query(stateDir, sql, ...args) {
  const db = new DatabaseSync(join(stateDir, 'gateway.db'), { readOnly: true });
  try {
    return db.prepare(sql).all(...args);
  } finally {
    db.close();
  }
}

/** The index row of one session. */
async function indexRow(ws, sid) {
  return (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((s) => s.sessionId === sid);
}

/** Wait until the session's turn has ended (sessions/create sends its own first prompt). */
async function waitIdle(ws, sid) {
  for (let i = 0; i < 300; i++) {
    const row = await indexRow(ws, sid);
    if (row && row.status !== 'running') return;
    await sleep(20);
  }
}

/**
 * Send a prompt that asks for permission. Returns the turn promise and the approvals the phone
 * sees, polled for up to three seconds. When the gateway answers by itself nothing is waiting.
 */
async function askedTurn(ws, sid) {
  const turn = rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'run it [permission]' }] });
  const pending = async () => (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
  for (let i = 0; i < 300 && (await pending()).length === 0; i++) {
    const settled = await Promise.race([turn.then(() => true), sleep(10).then(() => false)]);
    if (settled) break;
  }
  return { turn, waiting: await pending() };
}

test('a session created on acts without asking: the first permission request is answered by the gateway', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { project } = await useProject(gw, ws);
    assert.equal(project.autoApprove, undefined, 'the project has no switch to read');
    const created = await rpc(ws, '_acpcode/sessions/create', { cwd: gw.dirs.project, autoApprove: true, prompt: [{ type: 'text', text: 'hi' }] });
    assert.ok(created.result?.sessionId, `create: ${JSON.stringify(created.error)}`);
    const sid = created.result.sessionId;
    assert.equal((await indexRow(ws, sid)).autoApprove, true, 'the stored setting is on');
    await waitIdle(ws, sid);
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    const row = query(gw.config.stateDir, 'SELECT answered_by FROM approvals WHERE session_id = ?', sid)[0];
    assert.equal(row.answered_by, 'auto', 'the request was answered with answered_by auto');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a session created off asks the phone, in any project', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await useProject(gw, ws);
    const created = await rpc(ws, '_acpcode/sessions/create', { cwd: gw.dirs.project, autoApprove: false, prompt: [{ type: 'text', text: 'hi' }] });
    const sid = created.result.sessionId;
    assert.equal((await indexRow(ws, sid)).autoApprove, false, 'the stored setting is off');
    await waitIdle(ws, sid);
    const { turn, waiting } = await askedTurn(ws, sid);
    assert.equal(waiting.length, 1, 'the phone is asked');
    assert.equal(waiting[0].sessionId, sid);
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('one session on does not turn on another session in the same project', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId: first } = await useProject(gw, ws);
    const second = (await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [] })).result.sessionId;
    assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId: first, enabled: true })).result.enabled, true);
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId: first, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    const { turn, waiting } = await askedTurn(ws, second);
    assert.equal(waiting.length, 1, 'the other session still asks the phone');
    assert.equal(waiting[0].sessionId, second);
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('turning the setting off applies to the next request', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true });
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    assert.deepEqual((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: false })).result, { sessionId, enabled: false, effective: false });
    const { turn, waiting } = await askedTurn(ws, sessionId);
    assert.equal(waiting.length, 1, 'after off, the phone is asked');
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('session/new with _meta autoApprove on: the session acts without asking', async () => {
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

test('an intent token may not set autoApprove on create, on session/new, or on the session setting', async () => {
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

test('sessions/setAutoApprove on the wire: the stored setting, null means false, bad input refused', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    assert.deepEqual((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true })).result, { sessionId, enabled: true, effective: true });
    assert.deepEqual((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: false })).result, { sessionId, enabled: false, effective: false });
    // An app from before D-179 requires `effective`: without it, it reports a failure for a change that was made.
    assert.deepEqual((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: null })).result, { sessionId, enabled: false, effective: false }, 'null asks the phone');
    assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: 'yes' })).error.code, -32602);
    assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId })).error.code, -32602, 'an absent key is refused');
    const unknown = await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId: 'nope', enabled: true });
    assert.equal(unknown.error.code, -32602);
    assert.equal(unknown.error.data?.reason, 'unknown_session');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('the project switch is gone: its method is method not found, and no project or session list carries it', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { project, sessionId } = await useProject(gw, ws);
    assert.equal((await rpc(ws, '_acpcode/projects/setAutoApprove', { projectId: project.id, enabled: true })).error.code, -32601);
    assert.equal((await rpc(ws, '_acpcode/projects/setAutoApprove', { projectId: project.id })).error.code, -32601, 'the old call with nothing gets the same answer');
    const listed = (await rpc(ws, '_acpcode/projects/list', {})).result.projects.find((p) => p.id === project.id);
    assert.equal(Object.hasOwn(listed, 'autoApprove'), false, 'projects/list has no autoApprove');
    assert.equal((await indexRow(ws, sessionId)).autoApprove, false, 'a session that never had a setting asks');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('the setting survives a restart of the gateway', async () => {
  const gw = await startKeeping();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true })).result.enabled, true);
    ws.close();
    await gw.restart();

    const again = (await connect(gw.url, auth())).ws;
    assert.equal((await indexRow(again, sessionId)).autoApprove, true, 'the index shows the stored setting after a restart');
    assert.deepEqual((await rpc(again, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    assert.equal(query(join(gw.dirs.base, 'state'), 'SELECT answered_by FROM approvals WHERE session_id = ?', sessionId)[0].answered_by, 'auto');
    again.close();
  } finally {
    await gw.stop();
  }
});

test('the setting survives an idle stop of the agent', async () => {
  const gw = await startKeeping({ limits: { idleSeconds: 1 } });
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true });
    assert.deepEqual((await rpc(ws, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'hi' }] })).result, { stopReason: 'end_turn' });
    ws.close();
    await gw.waitForAudit((a) => a.event === 'agent_idle_stop', 10_000);

    const again = (await connect(gw.url, auth())).ws;
    assert.equal((await indexRow(again, sessionId)).autoApprove, true, 'still on after the agent stopped');
    assert.deepEqual((await rpc(again, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'run it [permission]' }] })).result, { stopReason: 'end_turn' });
    again.close();
  } finally {
    await gw.stop();
  }
});

test('an upgrade from a schema 24 database clears the project switch and session settings', async () => {
  const gw = await startKeeping();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { project, sessionId } = await useProject(gw, ws);
    const second = (await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [] })).result.sessionId;
    ws.close();
    await gw.stopProcess();

    // What an old gateway left behind: the project switch on, and one session set to act without asking.
    const db = new DatabaseSync(join(gw.dirs.base, 'state', 'gateway.db'));
    db.exec(`UPDATE projects SET auto_approve = 1 WHERE id = '${project.id}'`);
    db.prepare('UPDATE sessions SET auto_approve = 1 WHERE session_id = ?').run(sessionId);
    db.exec('PRAGMA user_version = 24');
    db.close();
    await gw.restart();

    const again = (await connect(gw.url, auth())).ws;
    assert.equal((await indexRow(again, sessionId)).autoApprove, false, 'the migrated session asks');
    assert.equal((await indexRow(again, second)).autoApprove, false, 'another session asks');
    const { turn, waiting } = await askedTurn(again, sessionId);
    assert.equal(waiting.length, 1, 'after the upgrade the phone is asked, not the gateway');
    await rpc(again, '_acpcode/approvals/answer', { approvalId: waiting[0].approvalId, optionId: 'cancel' });
    await turn;
    // A session made after the upgrade in the same project asks too.
    const fresh = (await rpc(again, 'session/new', { cwd: gw.dirs.project, mcpServers: [] })).result.sessionId;
    assert.equal((await indexRow(again, fresh)).autoApprove, false, 'a new session asks');
    const asked = await askedTurn(again, fresh);
    assert.equal(asked.waiting.length, 1, 'a new session asks the phone');
    await rpc(again, '_acpcode/approvals/answer', { approvalId: asked.waiting[0].approvalId, optionId: 'cancel' });
    await asked.turn;
    again.close();
  } finally {
    await gw.stop();
  }
});

// The setting belongs to one session of one agent. A permission request names its session, and an
// agent is not trusted to name the right one.

/** Send a prompt and return the turn with the approvals that wait for the phone. */
async function promptAndPending(ws, sid, text) {
  const turn = rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text }] });
  const pending = async () => (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
  for (let i = 0; i < 300 && (await pending()).length === 0; i++) {
    const settled = await Promise.race([turn.then(() => true), sleep(10).then(() => false)]);
    if (settled) break;
  }
  return { turn, waiting: await pending() };
}

/** Refuse what is waiting, so the turn ends. */
async function refuseAll(ws, turn, waiting) {
  for (const a of waiting) await rpc(ws, '_acpcode/approvals/answer', { approvalId: a.approvalId, optionId: 'cancel' });
  await turn;
}

/** A second registered project beside the first, with one session in it. */
async function secondProject(gw, ws) {
  const path = join(gw.dirs.root, 'project2');
  await mkdir(path, { recursive: true });
  return useProject(gw, ws, path);
}

const turnOn = async (ws, sessionId) => assert.equal((await rpc(ws, '_acpcode/sessions/setAutoApprove', { sessionId, enabled: true })).result.enabled, true);

test('an agent that names a session of another project is not answered by the gateway', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId: mine } = await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    await turnOn(ws, theirs);
    const { turn, waiting } = await promptAndPending(ws, mine, `run it [permission] [as-session:${theirs}]`);
    assert.equal(waiting.length, 1, 'the phone is asked');
    await refuseAll(ws, turn, waiting);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('an agent that names another, idle session of its own is not answered by the gateway', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId: asking } = await useProject(gw, ws);
    const on = (await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [] })).result.sessionId;
    await turnOn(ws, on);
    const { turn, waiting } = await promptAndPending(ws, asking, `run it [permission] [as-session:${on}]`);
    assert.equal(waiting.length, 1, 'a session with no turn running cannot act');
    await refuseAll(ws, turn, waiting);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a permission request that names no session is not answered by the gateway', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    await turnOn(ws, sessionId);
    const { turn, waiting } = await promptAndPending(ws, sessionId, 'run it [permission] [as-session:none]');
    assert.equal(waiting.length, 1, 'the phone is asked');
    await refuseAll(ws, turn, waiting);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('session/new answered with another project\'s session id does not turn that session on', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode/autoApprove': true, 'acpcode-test/sessionId': theirs } });
    assert.equal((await indexRow(ws, theirs)).autoApprove, false, 'the other project\'s session still asks');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a new session that reuses the id of a session that was on starts off', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, ws);
    await turnOn(ws, sessionId);
    const again = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode-test/sessionId': sessionId } });
    assert.equal(again.result?.sessionId, sessionId, JSON.stringify(again));
    assert.equal((await indexRow(ws, sessionId)).autoApprove, false, 'a new session asks');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('sessions/create with autoApprove false starts off, whatever _meta says', async () => {
  const gw = await startGateway();
  try {
    const ws = (await connect(gw.url, auth())).ws;
    await useProject(gw, ws);
    const created = await rpc(ws, '_acpcode/sessions/create', {
      cwd: gw.dirs.project, autoApprove: false, _meta: { 'acpcode/autoApprove': true }, prompt: [{ type: 'text', text: 'hi' }],
    });
    const sid = created.result.sessionId;
    assert.equal((await indexRow(ws, sid)).autoApprove, false, 'the explicit false wins');
    await waitIdle(ws, sid);
    ws.close();
  } finally {
    await gw.stop();
  }
});
