// A closed elicitation is history, and a replay must not leave a hole in seq (FR-19, FR-44). The replay
// sends a `_acpcode/skipped` placeholder at the seq of each closed question, instead of leaving it out,
// so the phone sees seq 1..headSeq with no gap and does not resubscribe. The helpers are copied from
// elicitation.test.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, FAKE_AGENT, OTHER_TOKEN, rpc, sleep, startGateway, useProject } from './helpers.mjs';

const collect = (ws) => {
  const seen = [];
  ws.on('message', (d) => seen.push(JSON.parse(d.toString())));
  return seen;
};
async function until(pred, what, ms = 10000) {
  for (const t0 = Date.now(); Date.now() - t0 < ms; await sleep(10)) if (await pred()) return;
  throw new Error(`timed out waiting for ${what}`);
}
/** The elicitation requests a subscriber has received, as the gateway relayed them. */
const requests = (seen) => seen
  .filter((m) => m.method === '_acpcode/event' && m.params.message.method === 'elicitation/create')
  .map((m) => m.params.message);

async function startElicitation() {
  const dir = await mkdtemp(join(tmpdir(), 'acpcode-skip-'));
  const record = join(dir, 'answers.jsonl');
  const gw = await startGateway({
    agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_ELICITATION'] },
  }, { env: { ACPCODE_TEST_ELICITATION: record } });
  const stop = gw.stop;
  gw.stop = async () => {
    await stop();
    await rm(dir, { recursive: true, force: true });
  };
  return { gw };
}

/** A phone socket subscribed to a new session of the project. */
async function subscribed(gw) {
  const a = (await connect(gw.url, auth())).ws;
  const { sessionId } = await useProject(gw, a);
  const seen = collect(a);
  await rpc(a, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0 });
  return { a, sessionId, seen };
}

/** Start a turn and wait until the subscriber has the elicitation. */
async function prompt(a, sessionId, seen) {
  const before = requests(seen).length;
  const turn = rpc(a, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'license' }] });
  await until(() => requests(seen).length > before, 'the elicitation');
  return { turn, req: requests(seen).at(-1) };
}

const answer = (ws, params) => rpc(ws, '_acpcode/elicitation/answer', params);

test('a replay sends a placeholder at each closed question seq, so the seqs have no hole', async () => {
  const { gw } = await startElicitation();
  try {
    const { a, sessionId, seen } = await subscribed(gw);
    for (let i = 0; i < 2; i += 1) {
      const { turn, req } = await prompt(a, sessionId, seen);
      assert.deepEqual((await answer(a, { elicitationId: req.id, action: 'decline' })).result, {});
      assert.deepEqual((await turn).result, { stopReason: 'end_turn' });
    }

    // A second device subscribes from the start: every event is replayed, the closed questions included.
    const b = (await connect(gw.url, auth(OTHER_TOKEN))).ws;
    const replayed = collect(b);
    const head = (await rpc(b, '_acpcode/sessions/subscribe', { sessionId, afterSeq: 0 })).result.headSeq;
    assert.ok(head >= 1, 'the session has events');
    const events = () => replayed.filter((m) => m.method === '_acpcode/event').map((m) => m.params);
    await until(() => events().length === head, 'the whole replay');

    assert.deepEqual(events().map((e) => e.seq), Array.from({ length: head }, (_, i) => i + 1), 'seq 1..headSeq, no hole');
    assert.equal(replayed.some((m) => m.params?.message?.method === 'elicitation/create'), false,
      'no closed question is sent again');
    const skipped = events().filter((e) => e.message.method === '_acpcode/skipped');
    assert.equal(skipped.length, 2, 'one placeholder per closed question');
    for (const e of skipped) {
      assert.deepEqual(e.message, { jsonrpc: '2.0', method: '_acpcode/skipped', params: { sessionId } },
        'the placeholder holds nothing from the question');
      assert.equal(e.replay, undefined, 'a placeholder is not marked as a close');
    }
    b.close();
    a.close();
  } finally {
    await gw.stop();
  }
});
