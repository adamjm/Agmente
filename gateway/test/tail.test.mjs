// Tail replay (docs/design/goals-build-plan.md, phase 23, extension "tail"; T-118 gateway part).
// `tailTurns` replays from the start of the n-th last turn, and reports fromSeq, turnsBefore and the
// last session-wide updates (state). Each turn of the fake agent with [chunks:2] logs turn_started,
// two chunk updates and turn_ended, and the first turn also a session_info_update.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { DatabaseSync } from 'node:sqlite';
import { join } from 'node:path';
import { auth, connect, rpc, sleep, startGateway, useProject } from './helpers.mjs';

function readEvents(stateDir, sessionId) {
  const db = new DatabaseSync(join(stateDir, 'gateway.db'), { readOnly: true });
  try {
    return db.prepare('SELECT seq, kind, message FROM events WHERE session_id = ? ORDER BY seq').all(sessionId)
      .map((r) => ({ seq: Number(r.seq), kind: r.kind, message: JSON.parse(r.message) }));
  } finally {
    db.close();
  }
}

const collect = (ws) => {
  const seen = [];
  ws.on('message', (d) => seen.push(JSON.parse(d.toString())));
  return seen;
};
const eventsOf = (seen, sid) => seen.filter((m) => m.method === '_acpcode/event' && m.params.sessionId === sid);
const seqs = (evs) => evs.map((e) => e.params.seq);
async function until(pred, what, ms = 10000) {
  for (const t0 = Date.now(); Date.now() - t0 < ms; await sleep(10)) if (pred()) return;
  throw new Error(`timed out waiting for ${what}`);
}
const updateKind = (msg) => msg?.params?.update?.sessionUpdate;

// Four turns: turn starts at seq 1, 6, 10 and 14; headSeq 17.
async function fourTurns(gw) {
  const a = (await connect(gw.url, auth())).ws;
  const { sessionId } = await useProject(gw, a);
  for (let i = 0; i < 4; i++) {
    await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: `turn ${i + 1} [chunks:2]` }] });
  }
  a.close();
  return sessionId;
}

test('tailTurns starts the replay at the n-th last turn and reports turnsBefore and state', async () => {
  const gw = await startGateway();
  try {
    const sessionId = await fourTurns(gw);
    const logged = readEvents(gw.config.stateDir, sessionId);
    const turnStarts = logged.filter((e) => e.kind === 'turn_started').map((e) => e.seq);
    assert.deepEqual(turnStarts, [1, 6, 10, 14], 'the fake agent logs four turns');
    const head = logged.at(-1).seq;

    const b = (await connect(gw.url, auth())).ws;
    const seen = collect(b);
    const res = await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0, tailTurns: 2 });
    assert.equal(res.result.headSeq, head);
    assert.equal(res.result.fromSeq, 10, 'the replay starts at the third turn');
    assert.equal(res.result.turnsBefore, 2, 'two turns come before it');
    // The first turn's session_info_update is before fromSeq, so it is in state, as logged.
    const lastInfo = logged.filter((e) => e.seq < 10 && updateKind(e.message) === 'session_info_update').at(-1);
    assert.ok(lastInfo, 'the fixture logs a session_info_update before the third turn');
    assert.deepEqual(res.result.state, [lastInfo.message], 'state holds the last of each kind before fromSeq');
    await until(() => eventsOf(seen, sessionId).length === head - 10 + 1, 'the tail');
    assert.deepEqual(seqs(eventsOf(seen, sessionId)), Array.from({ length: head - 9 }, (_, i) => 10 + i));
    b.close();
  } finally {
    await gw.stop();
  }
});

test('a tail asking for more turns than the session has starts at 1 with no state before it', async () => {
  const gw = await startGateway();
  try {
    const sessionId = await fourTurns(gw);
    const b = (await connect(gw.url, auth())).ws;
    const seen = collect(b);
    const res = await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0, tailTurns: 50 });
    assert.deepEqual(res.result, { headSeq: 17, fromSeq: 1, turnsBefore: 0, state: [] });
    await until(() => eventsOf(seen, sessionId).length === 17, 'the whole session');
    assert.equal(seqs(eventsOf(seen, sessionId))[0], 1);
    b.close();
  } finally {
    await gw.stop();
  }
});

test('tailTurns with exactly as many turns as asked also starts at 1', async () => {
  const gw = await startGateway();
  try {
    const sessionId = await fourTurns(gw);
    const b = (await connect(gw.url, auth())).ws;
    const res = await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0, tailTurns: 4 });
    assert.equal(res.result.fromSeq, 1, 'no more turns than asked: the whole session');
    assert.equal(res.result.turnsBefore, 0);
    b.close();
  } finally {
    await gw.stop();
  }
});

test('tailTurns refusals: out of range, not a number, and with a non-zero afterSeq', async () => {
  const gw = await startGateway();
  try {
    const sessionId = await fourTurns(gw);
    const b = (await connect(gw.url, auth())).ws;
    for (const params of [
      { sessionId, tailTurns: 0 },
      { sessionId, tailTurns: 51 },
      { sessionId, tailTurns: 1.5 },
      { sessionId, tailTurns: '2' },
      { sessionId, afterSeq: 3, tailTurns: 2 },
    ]) {
      const res = await rpc(b, '_acpcode/sessions/subscribe', params);
      assert.equal(res.error?.code, -32602, JSON.stringify(params));
    }
    b.close();
  } finally {
    await gw.stop();
  }
});

test('without tailTurns the reply has only headSeq', async () => {
  const gw = await startGateway();
  try {
    const sessionId = await fourTurns(gw);
    const b = (await connect(gw.url, auth())).ws;
    const res = await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0 });
    assert.deepEqual(res.result, { headSeq: 17 });
    b.close();
  } finally {
    await gw.stop();
  }
});

test('a tail subscriber gets live events after the replay with no gap or duplicate', async () => {
  const gw = await startGateway();
  try {
    const a = (await connect(gw.url, auth())).ws;
    const { sessionId } = await useProject(gw, a);
    await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'first [chunks:2]' }] });
    const b = (await connect(gw.url, auth())).ws;
    const seen = collect(b);
    const res = await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0, tailTurns: 1 });
    const head = res.result.headSeq;
    await rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'second [chunks:2]' }] });
    const last = readEvents(gw.config.stateDir, sessionId).at(-1).seq;
    await until(() => eventsOf(seen, sessionId).length === last - res.result.fromSeq + 1, 'replay and live events');
    assert.deepEqual(seqs(eventsOf(seen, sessionId)), Array.from({ length: last - res.result.fromSeq + 1 }, (_, i) => res.result.fromSeq + i));
    assert.ok(last > head, 'the second turn logged live events');
    a.close();
    b.close();
  } finally {
    await gw.stop();
  }
});

test('the initialize extensions list names tail', async () => {
  const gw = await startGateway();
  try {
    const c = (await connect(gw.url, auth())).ws;
    const init = await rpc(c, 'initialize', { protocolVersion: 1 });
    assert.ok(init.result._meta['acpcode/gateway'].extensions.includes('tail'));
    c.close();
  } finally {
    await gw.stop();
  }
});
