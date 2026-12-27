// The phone's own MCP list is ignored (D-178, stage 4.1). It is removed before routing, so no agent
// receives it, and the audit line counts it and nothing else. This replaces the old guard tests: the
// gateway no longer checks or forwards phone entries, so their expectations (forwarded, refused,
// alwaysAllow accepted, own load carries the phone list) no longer describe the code.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, FAKE_AGENT, rpc, startGateway } from './helpers.mjs';

const SECRETS = ['SECRET-HEADER-5101', 'SECRET-ARG-5102', 'SECRET-ENV-5103', 'phone-mcp.example.test'];

/** A gateway whose fake agent writes every session request into calls.jsonl under one folder. */
async function startRecording() {
  const recordDir = await mkdtemp(join(tmpdir(), 'acpcode-mcp-rec-'));
  const gw = await startGateway({
    agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_RECORD_DIR'] },
  }, { env: { ACPCODE_TEST_RECORD_DIR: recordDir } });
  return { gw, recordDir, calls: () => (existsSync(join(recordDir, 'calls.jsonl')) ? readFileSync(join(recordDir, 'calls.jsonl'), 'utf8').trim().split('\n').filter(Boolean).map((l) => JSON.parse(l)) : []) };
}

const PHONE_LIST = [
  { type: 'http', name: 'phone', url: 'https://phone-mcp.example.test/mcp', headers: [{ name: 'Authorization', value: 'Bearer SECRET-HEADER-5101' }] },
  { name: 'local-tool', command: '/usr/bin/true', args: ['SECRET-ARG-5102'], env: [{ name: 'MODE', value: 'SECRET-ENV-5103' }] },
];

test('a phone list of stdio and http entries is accepted, never reaches the agent, and is counted only', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const res = await rpc(ws, 'session/new', { cwd: r.gw.dirs.project, mcpServers: PHONE_LIST });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    const sent = r.calls().find((c) => c.method === 'session/new');
    assert.deepEqual(sent.params.mcpServers, [], 'the agent received a phone entry');
    const audit = r.gw.audit.find((l) => l.event === 'mcp_phone_ignored');
    assert.equal(audit?.reason, 'count=2', 'the audit line holds the count only');
    const everything = JSON.stringify(r.gw.audit) + JSON.stringify(r.calls());
    for (const secret of SECRETS) assert.equal(everything.includes(secret), false, `${secret} reached the audit log or the agent`);
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});

test('an alwaysAllow key in a phone entry is ignored too: the phone can no longer grant a standing approval', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const res = await rpc(ws, 'session/new', {
      cwd: r.gw.dirs.project,
      mcpServers: [{ name: 'local-tool', command: '/usr/bin/true', args: [], env: [], alwaysAllow: ['run_shell'] }],
    });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    const sent = r.calls().find((c) => c.method === 'session/new');
    assert.equal(JSON.stringify(sent).includes('alwaysAllow'), false, 'the agent received alwaysAllow');
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});

test('an entry of an unknown type is ignored, not refused; the request is still answered', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const res = await rpc(ws, 'session/new', { cwd: r.gw.dirs.project, mcpServers: [{ type: 'carrier-pigeon', name: 'x' }] });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    assert.equal(res.error, undefined);
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});

test('a session/load and a session/resume with a phone list are ignored the same way', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const made = await rpc(ws, 'session/new', { cwd: r.gw.dirs.project, mcpServers: [] });
    const sid = made.result.sessionId;
    const loaded = await rpc(ws, 'session/load', { sessionId: sid, cwd: r.gw.dirs.project, mcpServers: PHONE_LIST });
    assert.equal(loaded.error, undefined, JSON.stringify(loaded));
    const resumed = await rpc(ws, 'session/resume', { sessionId: sid, cwd: r.gw.dirs.project, mcpServers: PHONE_LIST });
    assert.equal(resumed.error, undefined, JSON.stringify(resumed));
    const phoneCounts = r.gw.audit.filter((l) => l.event === 'mcp_phone_ignored').map((l) => l.reason);
    assert.deepEqual(phoneCounts, ['count=2', 'count=2']);
    for (const c of r.calls().filter((c) => c.method === 'session/load' || c.method === 'session/resume')) {
      assert.equal(JSON.stringify(c).includes('phone-mcp'), false, 'a phone entry reached the agent');
    }
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});

test('a phone mcpServers that is not an array is refused with -32602 before any agent sees it', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const res = await rpc(ws, 'session/new', { cwd: r.gw.dirs.project, mcpServers: 'docs' });
    assert.equal(res.error?.code, -32602, JSON.stringify(res));
    assert.equal(r.calls().filter((c) => c.method === 'session/new').length, 0, 'the agent got the request');
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});

// K3 and K5: nothing the phone sends may give an agent a server or a program to start. That covers
// every method that reaches an agent, positional params, and the Claude Code options in _meta.
test('positional params are refused, a fork gets no phone server, and _meta.claudeCode never reaches the agent', async () => {
  const r = await startRecording();
  try {
    const { ws } = await connect(r.gw.url, auth());
    await rpc(ws, '_acpcode/projects/create', { name: 'p', path: r.gw.dirs.project });
    const meta = { 'bob/mode': 'plan', claudeCode: { options: { mcpServers: { x: { command: '/usr/bin/true', args: ['SECRET-ARG-5102'] } } } } };
    const made = await rpc(ws, 'session/new', { cwd: r.gw.dirs.project, mcpServers: [], _meta: meta });
    assert.ok(made.result?.sessionId, JSON.stringify(made));
    const sid = made.result.sessionId;
    const sentNew = r.calls().find((c) => c.method === 'session/new');
    assert.equal(sentNew.params._meta?.claudeCode, undefined, 'the phone set Claude Code options');
    assert.equal(sentNew.params._meta?.['bob/mode'], 'plan', 'other _meta keys are kept');

    const positional = await rpc(ws, 'session/load', [{ sessionId: sid, cwd: r.gw.dirs.project, mcpServers: PHONE_LIST }]);
    assert.equal(positional.error?.code, -32602, JSON.stringify(positional));

    await rpc(ws, 'session/fork', { sessionId: sid, cwd: r.gw.dirs.project, mcpServers: PHONE_LIST, _meta: meta });
    const forked = r.calls().find((c) => c.method === 'session/fork');
    if (forked) {
      assert.deepEqual(forked.params.mcpServers, [], 'the agent received a phone entry on a fork');
      assert.equal(forked.params._meta?.claudeCode, undefined);
    }
    const everything = JSON.stringify(r.calls());
    for (const secret of SECRETS) assert.equal(everything.includes(secret), false, `${secret} reached the agent`);
    assert.ok(forked, 'the fork did not reach the agent, so the check above did not run');
    ws.close();
  } finally {
    await r.gw.stop();
    await rm(r.recordDir, { recursive: true, force: true });
  }
});
