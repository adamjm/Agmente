// Files a session made, found by time (goals plan 22.1, D-166, FR-87, T-113): _acpcode/artifacts/list.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, utimesSync, writeFileSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { auth, connect, rpc, startGateway, useProject } from './helpers.mjs';

// The turn_started and turn_ended times of a session, read from the gateway's own log.
function turnTimes(gw, sessionId) {
  const db = new DatabaseSync(join(gw.dirs.base, 'state', 'gateway.db'), { readOnly: true });
  try {
    const rows = db.prepare(`SELECT kind, ts FROM events WHERE session_id = ? AND kind IN ('turn_started','turn_ended') ORDER BY seq`).all(sessionId);
    return rows;
  } finally {
    db.close();
  }
}

// Set a file's modification time to a moment inside the first turn of a session.
function mtimeInTurn(gw, sessionId, offsetMs = 0) {
  const rows = turnTimes(gw, sessionId);
  const start = Date.parse(rows.find((r) => r.kind === 'turn_started').ts);
  return new Date(start + offsetMs);
}

async function runOneTurn(ws, sessionId) {
  const res = await rpc(ws, 'session/prompt', { sessionId, prompt: [{ type: 'text', text: 'make files' }] });
  assert.equal(res.error, undefined, JSON.stringify(res.error));
}

test('artifacts list the files a session modified during its turn, tracked, ignored and secret ones included or not', async () => {
  const gw = await startGateway();
  const { ws } = await connect(gw.url, auth());
  try {
    const { project, sessionId } = await useProject(gw, ws);
    const dir = gw.dirs.project;
    // A git repository with one tracked file and an ignored one.
    execFileSync('git', ['init', '-q', '-b', 'main'], { cwd: dir });
    writeFileSync(join(dir, '.gitignore'), 'ignored.log\n');
    writeFileSync(join(dir, 'tracked.txt'), 'old');
    execFileSync('git', ['add', '.gitignore', 'tracked.txt'], { cwd: dir });
    execFileSync('git', ['-c', 'user.email=t@example.com', '-c', 'user.name=t', 'commit', '-q', '-m', 'init'], { cwd: dir });
    // Before the turn: an old file that must not count.
    writeFileSync(join(dir, 'before.txt'), 'before');
    utimesSync(join(dir, 'before.txt'), new Date('2020-01-01T00:00:00Z'), new Date('2020-01-01T00:00:00Z'));

    await runOneTurn(ws, sessionId);
    const at = mtimeInTurn(gw, sessionId, 50);
    writeFileSync(join(dir, 'tracked.txt'), 'new');
    writeFileSync(join(dir, 'ignored.log'), 'log');
    writeFileSync(join(dir, '.env'), 'TOKEN=x');
    writeFileSync(join(dir, 'report.md'), 'report');
    for (const f of ['tracked.txt', 'ignored.log', '.env', 'report.md']) utimesSync(join(dir, f), at, at);
    mkdirSync(join(dir, 'node_modules'));
    writeFileSync(join(dir, 'node_modules', 'dep.js'), 'x');
    utimesSync(join(dir, 'node_modules', 'dep.js'), at, at);

    const res = await rpc(ws, '_acpcode/artifacts/list', { sessionId });
    assert.equal(res.error, undefined, JSON.stringify(res.error));
    assert.equal(res.result.projectId, project.id);
    const paths = res.result.artifacts.map((a) => a.path);
    assert.ok(paths.includes('tracked.txt'), 'a tracked file changed in the turn');
    assert.ok(paths.includes('ignored.log'), 'an ignored file is found too');
    assert.ok(paths.includes('report.md'));
    assert.ok(!paths.includes('.env'), 'a secret is never listed');
    assert.ok(!paths.includes('before.txt'), 'a file from before the turn is not listed');
    assert.ok(!paths.some((p) => p.startsWith('node_modules/')), 'a skipped folder is not walked');
    assert.ok(!paths.some((p) => p.startsWith('.git/')));
    for (const a of res.result.artifacts) assert.equal(a.turn, 1);
  } finally {
    ws.close();
    await gw.stop();
  }
});

test('artifacts work in a folder that is not a repository, and a link is not followed', async () => {
  const gw = await startGateway();
  const { ws } = await connect(gw.url, auth());
  try {
    const { sessionId } = await useProject(gw, ws);
    const dir = gw.dirs.project;
    await runOneTurn(ws, sessionId);
    const at = mtimeInTurn(gw, sessionId, 10);
    writeFileSync(join(dir, 'plain.csv'), 'a,b');
    utimesSync(join(dir, 'plain.csv'), at, at);
    const outside = mkdtempSync(join(tmpdir(), 'acpcode-artifact-out-'));
    try {
      writeFileSync(join(outside, 'x.txt'), 'x');
      utimesSync(join(outside, 'x.txt'), at, at);
      symlinkSync(join(outside, 'x.txt'), join(dir, 'link.txt'));
      const res = await rpc(ws, '_acpcode/artifacts/list', { sessionId });
      const paths = res.result.artifacts.map((a) => a.path);
      assert.deepEqual(paths, ['plain.csv']);
    } finally {
      rmSync(outside, { recursive: true, force: true });
    }
  } finally {
    ws.close();
    await gw.stop();
  }
});

test('artifacts take exactly one of sessionId and runId, and an unknown session is refused', async () => {
  const gw = await startGateway();
  const { ws } = await connect(gw.url, auth());
  try {
    const { sessionId } = await useProject(gw, ws);
    const neither = await rpc(ws, '_acpcode/artifacts/list', {});
    assert.equal(neither.error?.code, -32602);
    const both = await rpc(ws, '_acpcode/artifacts/list', { sessionId, runId: 'x' });
    assert.equal(both.error?.code, -32602);
    const unknown = await rpc(ws, '_acpcode/artifacts/list', { sessionId: 'nope' });
    assert.equal(unknown.error?.code, -32602);
    const empty = await rpc(ws, '_acpcode/artifacts/list', { sessionId });
    assert.deepEqual(empty.result.artifacts, [], 'a session with no turn has no artifacts');
  } finally {
    ws.close();
    await gw.stop();
  }
});
