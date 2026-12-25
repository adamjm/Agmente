// The run queue and gateway_note annotations (plan 12.3, D-141, D-158): an Asks call of a run is stored
// with the id the agent is told; a note may give that proposal a summary and the items it came from
// and is about, once, while it is pending and only for items the run read; missing-preparation notes
// are stored apart. No upstream call is made by a note or by a queued call.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile, rm } from 'node:fs/promises';
import { rpc, sleep } from './helpers.mjs';
import { setupRun, SLOW, proxyCall } from './run-helpers.mjs';

test('a queued call gives its proposal id; a note annotates it once, from items the run read', async () => {
  const s = await setupRun();
  try {
    const save = await rpc(s.ws, '_acpcode/routines/save', {
      name: 'Morning', agent: `${SLOW} sort the mail`, skill: 'Be brief.', serverIds: [s.server],
      schedule: { days: [1, 2, 3, 4, 5, 6, 7], times: ['03:00'] },
    });
    assert.ok(save.result?.routine, JSON.stringify(save));
    const routineId = save.result.routine.id;
    // A run needs a passed rehearsal of the current version (FR-79). The rehearsal ends by itself.
    const reh = await rpc(s.ws, '_acpcode/routines/rehearse', { id: routineId });
    assert.ok(reh.result?.runId, JSON.stringify(reh));
    for (let i = 0; i < 300; i++) {
      const got = (await rpc(s.ws, '_acpcode/routines/run', { runId: reh.result.runId })).result;
      if (got?.run?.state === 'done') break;
      await sleep(100);
    }
    await rm(`${s.record}/new.json`, { force: true });
    const started = await rpc(s.ws, '_acpcode/routines/runNow', { id: routineId });
    assert.ok(started.result?.runId, JSON.stringify(started));
    let run;
    for (let i = 0; i < 100 && !run; i++) {
      try {
        const { readFile } = await import('node:fs/promises');
        const params = JSON.parse(await readFile(`${s.record}/new.json`, 'utf8'));
        const [entry] = params.mcpServers;
        run = { url: entry.url, token: entry.headers[0].value.replace(/^Bearer /, '') };
      } catch (err) {
        if (err.code !== 'ENOENT' && !(err instanceof SyntaxError)) throw err;
        await sleep(50);
      }
    }
    assert.ok(run, 'the run made no session');
    const call = async (name, args) => (await (await proxyCall(run.url, run.token, 'tools/call', { name, arguments: args })).json()).result;
    const note = (args) => call('gateway_note', args);

    // The run reads one task, then asks for a send. The send is queued and the agent is told its id.
    assert.equal((await call('mail_read_mail', {})).isError, undefined);
    const queued = await call('mail_send_mail', { to: 'priya@example.test', body: 'Hi' });
    const id = queued.content[0].text.match(/\(proposal ([0-9a-f]{16})\)/)?.[1];
    assert.ok(id, queued.content[0].text);
    assert.deepEqual(s.mcp.calls, ['read_mail'], 'a queued call reached the server');

    // A summary with the item it came from.
    const ok = await note({ kind: 'proposal', proposalId: id, summary: 'Reply to Priya before noon', sourceRef: { kind: 'task', itemId: 'm-1' } });
    assert.equal(ok.isError, undefined, JSON.stringify(ok));
    const listed = (await rpc(s.ws, '_acpcode/proposals/list', {})).result.proposals.find((p) => p.id === id);
    assert.equal(listed.summary, "Assistant's note: Reply to Priya before noon");
    // One note per proposal.
    const twice = await note({ kind: 'proposal', proposalId: id, summary: 'Another' });
    assert.equal(twice.isError, true);
    assert.match(twice.content[0].text, /already has its note/);
    // Not a proposal of this run, and an item the run never read.
    const unknown = await note({ kind: 'proposal', proposalId: 'ffffffffffffffff', summary: 'x' });
    assert.match(unknown.content[0].text, /not one of this run's/);
    const unread = await note({ kind: 'proposal', proposalId: id, summary: 'x', tentative: { kind: 'event', itemId: 'zz' } });
    assert.match(unread.content[0].text, /not returned to this run/);
    // Missing preparation is stored, and an ordinary note on the same item still works.
    const missing = await note({ kind: 'missing', itemKind: 'task', itemId: 'm-1', note: 'Needs a call time' });
    assert.equal(missing.isError, undefined, JSON.stringify(missing));
    const plain = await note({ itemKind: 'task', itemId: 'm-1', note: 'Call back' });
    assert.equal(plain.isError, undefined, JSON.stringify(plain));
    assert.deepEqual(s.mcp.calls, ['read_mail'], 'a note called upstream');
  } finally {
    await s.stop();
  }
});
