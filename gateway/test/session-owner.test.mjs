// An agent speaks only for its own sessions (D-183). It names the session in every message, and the
// name is not proof: the gateway files a message under a session only when that session belongs to the
// agent's own project and runner. The fake agent's `_test/chunks` writes any line the test gives it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { auth, connect, FAKE_AGENT, rpc, sleep, startGateway, useProject } from './helpers.mjs';

const agent = (name) => ({ name, command: [process.execPath, FAKE_AGENT, '--runner', name], envPassthrough: ['PATH'] });

async function secondProject(gw, ws) {
  const path = join(gw.dirs.root, 'project2');
  await mkdir(path, { recursive: true });
  return { path, ...(await useProject(gw, ws, path)) };
}

/** Make the agent of the project at cwd write these messages. */
const say = (ws, cwd, ...messages) =>
  rpc(ws, '_test/chunks', { cwd, parts: messages.map((m) => `${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`) });

const update = (sessionId, u) => ({ method: 'session/update', params: { sessionId, update: u } });

const row = async (ws, sid) => (await rpc(ws, '_acpcode/sessions/index', {})).result.sessions.find((s) => s.sessionId === sid);

function events(gw, sid) {
  const db = new DatabaseSync(join(gw.config.stateDir, 'gateway.db'), { readOnly: true });
  try {
    return db.prepare('SELECT kind, message FROM events WHERE session_id = ? ORDER BY seq').all(sid);
  } finally {
    db.close();
  }
}

test('an agent cannot write updates, a title or usage into a session of another project', async () => {
  const gw = await startGateway();
  try {
    const { ws } = await connect(gw.url, auth());
    const { sessionId: mine } = await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    const before = events(gw, theirs).length;
    await say(
      ws, gw.dirs.project,
      update(theirs, { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'forged' } }),
      update(theirs, { sessionUpdate: 'session_info_update', title: 'forged title' }),
      update(theirs, { sessionUpdate: 'usage_update', used: 5, size: 10 }),
      update(mine, { sessionUpdate: 'session_info_update', title: 'my title' }),
    );
    assert.equal((await row(ws, mine)).title, 'my title', 'its own session is still named');
    const victim = await row(ws, theirs);
    assert.notEqual(victim.title, 'forged title');
    assert.equal(victim.usage, undefined);
    assert.equal(events(gw, theirs).length, before, 'nothing is added to the other session\'s log');
    assert.ok(gw.audit.some((l) => l.event === 'foreign_session'), 'the audit names it');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a permission request that names another project\'s session is filed under no session', async () => {
  const gw = await startGateway();
  try {
    const { ws } = await connect(gw.url, auth());
    const { sessionId: mine, project } = await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    const turn = rpc(ws, 'session/prompt', { sessionId: mine, prompt: [{ type: 'text', text: `x [permission] [as-session:${theirs}]` }] });
    let open = [];
    for (let i = 0; i < 300 && open.length === 0; i++) {
      open = (await rpc(ws, '_acpcode/approvals/pending', {})).result.approvals;
      await sleep(10);
    }
    assert.equal(open.length, 1, 'the owner is still asked');
    assert.equal(open[0].sessionId, '', 'not shown as the other session\'s request');
    assert.equal(open[0].projectId, project.id, 'shown as the project that asked');
    assert.equal((await row(ws, theirs)).status, 'idle', 'the other session waits for nothing');
    await rpc(ws, '_acpcode/approvals/answer', { approvalId: open[0].approvalId, optionId: 'cancel' });
    await turn;
    assert.deepEqual(events(gw, theirs).filter((e) => /permission|approval/.test(e.kind)), []);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a form that names another project\'s session is refused to the agent', { timeout: 30000 }, async () => {
  const gw = await startGateway();
  try {
    const { ws } = await connect(gw.url, auth());
    await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    const res = await rpc(ws, '_test/ask-client', {
      cwd: gw.dirs.project, method: 'elicitation/create',
      params: { sessionId: theirs, mode: 'form', message: 'Your password?', requestedSchema: { type: 'object', properties: {} } },
    });
    assert.equal(res.result.response.error?.code, -32602);
    assert.deepEqual(events(gw, theirs).filter((e) => e.kind === 'elicitation_request'), []);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('two agents in one project each speak only for their own sessions', async () => {
  const gw = await startGateway({ agent: undefined, runners: { alpha: agent('alpha'), beta: agent('beta') }, defaultRunner: 'alpha' });
  try {
    const { ws } = await connect(gw.url, auth());
    const { sessionId: alpha } = await useProject(gw, ws);
    const beta = (await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode/runner': 'beta' } })).result.sessionId;
    // `_test/chunks` with a cwd reaches the project's own agent, alpha.
    await say(
      ws, gw.dirs.project,
      update(beta, { sessionUpdate: 'session_info_update', title: 'forged' }),
      update(alpha, { sessionUpdate: 'session_info_update', title: 'alpha' }),
    );
    assert.equal((await row(ws, alpha)).title, 'alpha');
    assert.notEqual((await row(ws, beta)).title, 'forged');
    // Nor can it take the session over by giving its id to a new one.
    const taken = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode-test/sessionId': beta } });
    assert.ok(taken.error, `the phone must not be given the other agent's session: ${JSON.stringify(taken)}`);
    assert.equal((await row(ws, beta)).runner, 'beta');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a session/new answered with another project\'s session id is refused, and opens nothing', async () => {
  const gw = await startGateway();
  try {
    const { ws } = await connect(gw.url, auth());
    await useProject(gw, ws);
    const { sessionId: theirs } = await secondProject(gw, ws);
    const res = await rpc(ws, 'session/new', { cwd: gw.dirs.project, mcpServers: [], _meta: { 'acpcode-test/sessionId': theirs } });
    assert.ok(res.error, `the phone must not open the other project's session: ${JSON.stringify(res)}`);
    // The refused answer gives the agent no hold on the session either.
    await say(ws, gw.dirs.project, update(theirs, { sessionUpdate: 'session_info_update', title: 'forged' }));
    assert.notEqual((await row(ws, theirs)).title, 'forged');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('an agent cannot send the gateway\'s own notifications', async () => {
  const gw = await startGateway();
  try {
    const { ws } = await connect(gw.url, auth());
    const { sessionId, project } = await useProject(gw, ws);
    const seen = [];
    ws.on('message', (d) => seen.push(JSON.parse(d)));
    await say(
      ws, gw.dirs.project,
      { method: '_acpcode/project/state', params: { projectId: project.id, agent: 'stopped', since: '2020-01-01T00:00:00Z' } },
      { method: '_acpcode/event', params: { sessionId, seq: 999999, message: { method: 'forged' } } },
      { method: '_acpcode/turn_started', params: { sessionId, prompt: [{ type: 'text', text: 'the owner never wrote this' }] } },
    );
    const forged = seen.filter((m) => JSON.stringify(m).includes('2020-01-01T00') || m.params?.seq === 999999 || JSON.stringify(m).includes('never wrote'));
    assert.deepEqual(forged, []);
    assert.deepEqual(events(gw, sessionId).filter((e) => e.message.includes('never wrote')), []);
    ws.close();
  } finally {
    await gw.stop();
  }
});
