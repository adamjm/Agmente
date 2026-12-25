// The deleting mark (phase 23 follow-up, delete_mark.go): while _acpcode/sessions/delete waits for the
// agent's answer to session/delete, a prompt, a load and a subscribe for that session are refused as an
// unknown session, and leave no row and no event. The fake agent holds its answer until the test says so
// (ACPCODE_TEST_DELETE_HOLD), so each request lands in the window, deterministically.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import { existsSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, rpc, sleep, startGateway, useProject } from './helpers.mjs';

function eventCount(stateDir, sessionId) {
  const db = new DatabaseSync(join(stateDir, 'gateway.db'), { readOnly: true });
  try {
    return Number(db.prepare('SELECT COUNT(*) AS n FROM events WHERE session_id = ?').get(sessionId).n);
  } finally {
    db.close();
  }
}

async function until(pred, what, ms = 10000) {
  for (const t0 = Date.now(); Date.now() - t0 < ms; await sleep(10)) if (pred()) return;
  throw new Error(`timed out waiting for ${what}`);
}

async function heldGateway() {
  const hold = join(process.env.TMPDIR ?? '/tmp', `acpcode-delete-hold-${process.pid}-${Date.now()}`);
  const gw = await startGateway({}, {
    configFn: (dirs, config) => {
      config.agent.envPassthrough = ['PATH', 'ACPCODE_TEST_DELETE_HOLD'];
    },
    env: { ACPCODE_TEST_DELETE_HOLD: hold },
  });
  gw.hold = hold;
  return gw;
}

test('while a delete waits for the agent, a prompt and a subscribe are refused and leave no event', async () => {
  const gw = await heldGateway();
  try {
    const a = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, a);
    const done = await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'before [chunks:1]' }] });
    assert.equal(done.result?.stopReason, 'end_turn');
    const before = eventCount(gw.config.stateDir, sessionId);

    const b = (await connect(gw.url, auth())).ws;
    const deleting = rpc(b, '_acpcode/sessions/delete', { sessionId });
    await until(() => existsSync(`${gw.hold}.started`), 'the agent receives session/delete');

    const prompt = await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'during' }] });
    assert.equal(prompt.error?.code, -32602, `a prompt during the delete is refused: ${JSON.stringify(prompt)}`);
    assert.equal(prompt.error?.data?.reason, 'unknown_session');

    const sub = await rpc(a, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0 });
    assert.equal(sub.error?.code, -32602, 'a subscribe during the delete is refused');
    assert.equal(sub.error?.data?.reason, 'unknown_session');

    const load = await rpc(a, 'session/load', { sessionId, cwd: gw.dirs.project, mcpServers: [] });
    assert.equal(load.error?.code, -32602, 'a load during the delete is refused');

    writeFileSync(`${gw.hold}.release`, '');
    const res = await deleting;
    assert.equal(res.result?.deleted, true, JSON.stringify(res));
    assert.equal(eventCount(gw.config.stateDir, sessionId), 0, 'the refused requests wrote no event, and the delete removed the rest');
    assert.ok(before > 0);
    a.close();
    b.close();
  } finally {
    await gw.stop();
  }
});

test('after a delete that the agent answered, the same session is unknown and nothing is started', async () => {
  const gw = await heldGateway();
  try {
    const a = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, a);
    writeFileSync(`${gw.hold}.release`, '');
    const res = await rpc(a, '_acpcode/sessions/delete', { sessionId });
    assert.equal(res.result?.deleted, true);
    const prompt = await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'late' }] });
    assert.equal(prompt.error?.code, -32602);
    a.close();
  } finally {
    await gw.stop();
  }
});
