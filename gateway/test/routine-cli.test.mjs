// `acpcode-gateway --config <file> routine put|list` (plan 10.16): the host CLI saves a routine with the
// same rules as the phone's save. A new routine is off until it is rehearsed; a refusal saves nothing.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rpc, startGateway, auth, connect } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';
import { admin } from './run-helpers.mjs';

const routineJSON = (extra = {}) =>
  JSON.stringify({
    name: 'Morning mail', agent: 'Sort the mail.', skill: 'Be brief.', serverIds: [],
    schedule: { days: [1, 2, 3, 4, 5], times: ['07:00'] }, ...extra,
  });

test('routine put creates a routine that stays off; list and the socket agree; refusals save nothing', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const out = JSON.parse(await admin(gw, ['routine', 'put'], routineJSON()));
    assert.equal(out.routine.enabled, false, 'a new routine must stay off until rehearsed');
    assert.equal(out.routine.currentVersion, 1);
    const id = out.routine.id;

    const listed = JSON.parse(await admin(gw, ['routine', 'list']));
    assert.deepEqual(listed.routines.map((r) => [r.id, r.name, r.enabled]), [[id, 'Morning mail', false]]);

    const { ws } = await connect(gw.url, auth());
    try {
      const socket = await rpc(ws, '_acpcode/routines/list', {});
      assert.ok(JSON.stringify(socket.result).includes(id), JSON.stringify(socket));
    } finally {
      ws.close();
    }

    // An edit with the version it was read at makes version 2; a stale version is refused.
    const edited = JSON.parse(await admin(gw, ['routine', 'put'], JSON.stringify({ id, currentVersion: 1, name: 'Morning mail', agent: 'Sort the mail, briefly.' })));
    assert.equal(edited.routine.currentVersion, 2);
    await assert.rejects(admin(gw, ['routine', 'put'], JSON.stringify({ id, currentVersion: 1, name: 'x', agent: 'y' })), /changed since it was read/);

    // Same rules as the phone: a bad schedule and bad JSON are refused and nothing new is saved.
    await assert.rejects(admin(gw, ['routine', 'put'], routineJSON({ schedule: { days: [9], times: ['07:00'] } })), /nothing was saved/);
    await assert.rejects(admin(gw, ['routine', 'put'], 'not json'), /nothing was saved/);
    const after = JSON.parse(await admin(gw, ['routine', 'list']));
    assert.equal(after.routines.length, 1);
  } finally {
    await gw.stop();
  }
});
