// The workspace on the wire (goals plan 22.1 follow-up): artifacts of a routine run, found by runId, and
// the browse methods on the productivity workspace. Full scope may browse it; an intent token may not. The
// workspace folder must not expose anything outside it: no omp config, overlay, home or state folder.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, symlinkSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, rpc, sleep } from './helpers.mjs';
import { setupRun } from './run-helpers.mjs';
import { INTENT_TOKEN } from './workspace-helpers.mjs';

const SLOW = '[chunks:40][slow:100]';

async function runEnded(ws, runId) {
  for (let i = 0; i < 300; i++) {
    const got = (await rpc(ws, '_acpcode/routines/run', { runId })).result;
    if (got?.run?.state && got.run.state !== 'running') return got;
    await sleep(100);
  }
  throw new Error('the run did not end');
}

test('artifacts/list by runId finds the file a routine run wrote during its turn', async () => {
  const s = await setupRun();
  try {
    const saved = await rpc(s.ws, '_acpcode/routines/save', {
      name: 'Morning', agent: `${SLOW} [write:report.md] sort the mail`, skill: 'Be brief.', serverIds: [s.server],
      schedule: { days: [1, 2, 3, 4, 5, 6, 7], times: ['03:00'] },
    });
    assert.ok(saved.result?.routine, JSON.stringify(saved));
    // A run needs a passed rehearsal of the current version (D-150, plan 14.6). The rehearsal writes the
    // same file in its own window; the run's window is the newer one, so the run owns the file.
    const rehearsal = await rpc(s.ws, '_acpcode/routines/rehearse', { id: saved.result.routine.id });
    assert.ok(rehearsal.result?.runId, JSON.stringify(rehearsal));
    assert.equal((await runEnded(s.ws, rehearsal.result.runId)).run.state, 'done');
    const started = await rpc(s.ws, '_acpcode/routines/runNow', { id: saved.result.routine.id });
    assert.ok(started.result?.runId, JSON.stringify(started));
    const ended = await runEnded(s.ws, started.result.runId);
    assert.equal(ended.run.state, 'done', JSON.stringify(ended.run));
    assert.ok(ended.run.sessionId, 'the run has a session');

    const byRun = await rpc(s.ws, '_acpcode/artifacts/list', { runId: started.result.runId });
    assert.equal(byRun.error, undefined, JSON.stringify(byRun.error));
    const report = byRun.result.artifacts.find((a) => a.path === 'report.md');
    assert.ok(report, JSON.stringify(byRun.result));
    assert.equal(report.turn, 1);

    const bySession = await rpc(s.ws, '_acpcode/artifacts/list', { sessionId: ended.run.sessionId });
    assert.deepEqual(bySession.result.artifacts.map((a) => a.path), byRun.result.artifacts.map((a) => a.path));

    const unknown = await rpc(s.ws, '_acpcode/artifacts/list', { runId: 'no-such-run' });
    assert.equal(unknown.error?.code, -32602);
  } finally {
    await s.stop();
  }
});

test('the workspace is browsable with a full token, refused to an intent token, and nothing outside it is reachable', async () => {
  const s = await setupRun();
  try {
    const projects = (await rpc(s.ws, '_acpcode/projects/list', {})).result.projects;
    const ws0 = projects.find((p) => p.kind === 'productivity');
    assert.ok(ws0, 'the workspace is listed for a full token');

    // Full scope: the workspace root lists, and only what is in the workspace folder.
    const root = await rpc(s.ws, '_acpcode/files/list', { projectId: ws0.id });
    assert.equal(root.error, undefined, JSON.stringify(root.error));
    const names = root.result.entries.map((e) => e.name);
    const onDisk = readdirSync(s.gw.dirs.workspace).filter((n) => n !== '.git');
    for (const n of names) assert.ok(onDisk.includes(n) || n === '.git', `${n} is not in the workspace folder`);

    // Intent token: refused for listing and reading the workspace.
    const { ws: intent } = await connect(s.gw.url, auth(INTENT_TOKEN));
    try {
      const refused = await rpc(intent, '_acpcode/files/list', { projectId: ws0.id });
      assert.equal(refused.error?.code, -32003, JSON.stringify(refused));
      const refusedRead = await rpc(intent, '_acpcode/files/read', { projectId: ws0.id, path: 'x.txt' });
      assert.equal(refusedRead.error?.code, -32003);
    } finally {
      intent.close();
    }

    // Outside the workspace: the state folder (database, homes, overlay, config), the bin folder and the
    // sandbox scripts. A link planted inside the workspace to each must not be listed or read.
    const state = join(s.gw.dirs.base, 'state');
    const db = join(state, 'gateway.db');
    assert.ok(existsSync(db), 'the state folder exists in this test');
    symlinkSync(db, join(s.gw.dirs.workspace, 'leak-db'));
    symlinkSync(state, join(s.gw.dirs.workspace, 'leak-state'));
    symlinkSync(join(s.gw.dirs.base, 'bin'), join(s.gw.dirs.workspace, 'leak-bin'));
    const listed = (await rpc(s.ws, '_acpcode/files/list', { projectId: ws0.id })).result.entries.map((e) => e.name);
    for (const n of ['leak-db', 'leak-state', 'leak-bin']) assert.ok(!listed.includes(n), `${n} is listed`);
    for (const p of ['leak-db', 'leak-state/gateway.db', 'leak-bin/srt', '../state/gateway.db', '../bin/srt', '/etc/hosts']) {
      const res = await rpc(s.ws, '_acpcode/files/read', { projectId: ws0.id, path: p });
      assert.equal(res.error?.code, -32602, `${p} was readable: ${JSON.stringify(res)}`);
      assert.ok(!res.result, p);
    }
    const listOut = await rpc(s.ws, '_acpcode/files/list', { projectId: ws0.id, path: '../state' });
    assert.equal(listOut.error?.code, -32602, 'a list above the workspace is refused');
  } finally {
    await s.stop();
  }
});
