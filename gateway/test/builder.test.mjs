// The agent builder on the wire (D-165, FR-98 to FR-100): prepare the Agents project, check a folder,
// and import it. An import that brings a tool needs the device signature (D-161), and the tool is stored
// read-only under its hash with its MCP entry Off. A repeat import makes no new version. Nothing here
// runs a model or starts a tool.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import { chmodSync, existsSync, lstatSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

const AGENT = (tools) => JSON.stringify({
  name: 'Morning mail',
  description: 'Summarise the last 8 hours',
  schedule: { days: [1, 2, 3, 4, 5], times: ['07:00'] },
  timezone: 'Europe/London',
  servers: [],
  tools,
});
const TOOL = [{ name: 'mail-reader', command: 'node', entry: 'server.mjs', allowedDomains: ['mail.example.com'] }];

/** Makes the stored tool folders writable again, so the test's temporary folder can be removed. */
function unlockTree(path) {
  if (!existsSync(path)) return;
  const st = lstatSync(path);
  if (st.isDirectory()) {
    chmodSync(path, 0o700);
    for (const name of readdirSync(path)) unlockTree(join(path, name));
  } else {
    chmodSync(path, 0o600);
  }
}

async function boot() {
  return startGateway({}, { configFn: productivityConfig });
}

/** Writes the files of one agent folder into the Agents project (made by prepare). */
function writeAgent(gw, slug, files) {
  const base = join(gw.dirs.root, 'acpcode-agents');
  for (const [name, text] of Object.entries(files)) {
    const p = join(base, name);
    mkdirSync(join(p, '..'), { recursive: true });
    writeFileSync(p, text);
  }
  return join(base, slug);
}

/** Enrols a P-256 key for the phone's device (token id "phone") and returns the signer. */
function enrol(gw) {
  const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
  const pem = publicKey.export({ type: 'spki', format: 'pem' });
  const [cmd, ...pre] = gatewayCommand();
  const res = spawnSync(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), 'enrol-device', 'phone'], { input: pem, encoding: 'utf8', timeout: 20_000 });
  assert.equal(res.status, 0, res.stderr);
  const gwId = /Gateway id \(part of every signed message\): ([0-9a-f]{32})/.exec(res.stdout)[1];
  return (action, content) => {
    const expires = Math.floor(Date.now() / 1000) + 120;
    const nonce = randomBytes(16).toString('hex');
    const msg = ['acpcode-step-sig-v1', gwId, action, content, 'phone', nonce, String(expires)].join('\n');
    const sig = sign('sha256', Buffer.from(msg), { key: privateKey, dsaEncoding: 'der' }).toString('base64');
    return { nonce, expires, sig };
  };
}

async function check(ws, slug) {
  const res = await rpc(ws, '_acpcode/builder/check', { slug });
  assert.ok(res.result, JSON.stringify(res));
  return res.result;
}

test('the builder extension is listed, and each method exists', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.ok(init.result._meta['acpcode/gateway'].extensions.includes('builder'));
    const list = await rpc(ws, '_acpcode/builder/list', {});
    assert.deepEqual(list.result, { agents: [] });
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('prepare makes the Agents project once, with AGENTS.md, and never overwrites a folder', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    const a = await rpc(ws, '_acpcode/builder/prepare', { name: 'Morning mail', goal: 'Summarise the mail' });
    assert.ok(a.result, JSON.stringify(a));
    assert.equal(a.result.slug, 'morning-mail');
    assert.ok(a.result.prompt.includes('Summarise the mail'));
    assert.ok(existsSync(join(gw.dirs.root, 'acpcode-agents', 'AGENTS.md')));
    writeFileSync(join(gw.dirs.root, 'acpcode-agents', 'morning-mail', 'agent.md'), 'owner edit');
    const b = await rpc(ws, '_acpcode/builder/prepare', { name: 'Morning mail', goal: 'Again' });
    assert.equal(b.result.slug, 'morning-mail-2');
    assert.equal(b.result.projectId, a.result.projectId);
    assert.equal(readFileSync(join(gw.dirs.root, 'acpcode-agents', 'morning-mail', 'agent.md'), 'utf8'), 'owner edit');
    const projects = await rpc(ws, '_acpcode/projects/list', {});
    assert.equal(projects.result.projects.filter((p) => p.name === 'Agents').length, 1);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a token with intent scope cannot use the builder', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
    const res = await rpc(ws, '_acpcode/builder/list', {});
    assert.equal(res.error?.code, -32003, JSON.stringify(res));
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('check returns the files and names a hidden character as a problem', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    await rpc(ws, '_acpcode/builder/prepare', { goal: 'x' });
    writeAgent(gw, 'sneaky', { 'sneaky/agent.json': AGENT([]), 'sneaky/agent.md': 'safe \u202e text' });
    const res = await check(ws, 'sneaky');
    assert.ok(res.problems.some((p) => p.includes('bidirectional')), JSON.stringify(res.problems));
    assert.ok(res.files.some((f) => f.path === 'agent.md' && f.content.includes('safe')));
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('an import with a tool needs a device signature, and the list does not change without one', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    await rpc(ws, '_acpcode/builder/prepare', { goal: 'x' });
    writeAgent(gw, 'morning-mail', {
      'morning-mail/agent.json': AGENT(TOOL),
      'morning-mail/agent.md': 'Read the mail.',
      'morning-mail/tools/mail-reader/server.mjs': '// reads mail\n',
    });
    const { hash } = await check(ws, 'morning-mail');
    const res = await rpc(ws, '_acpcode/builder/import', { slug: 'morning-mail', hash });
    assert.equal(res.error?.code, -32001, JSON.stringify(res));
    assert.equal(res.error.data?.reason, 'signature_required');
    const list = await rpc(ws, '_acpcode/mcp/servers/list', {});
    assert.deepEqual(list.result.servers, []);
    assert.ok(gw.audit.find((l) => l.event === 'agent_import_refused' && l.slug === 'morning-mail' && l.reason === 'signature'));
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a signed import stores the tool read-only and Off, and a repeat makes no new version', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    await rpc(ws, '_acpcode/builder/prepare', { goal: 'x' });
    writeAgent(gw, 'morning-mail', {
      'morning-mail/agent.json': AGENT(TOOL),
      'morning-mail/agent.md': 'Read the mail.',
      'morning-mail/tools/mail-reader/server.mjs': '// reads mail\n',
    });
    const signer = enrol(gw);
    const { hash } = await check(ws, 'morning-mail');
    const res = await rpc(ws, '_acpcode/builder/import', { slug: 'morning-mail', hash, signature: signer('agent_import', hash) });
    assert.ok(res.result, JSON.stringify(res));
    assert.equal(res.result.version, 1);
    assert.equal(res.result.tools[0].name, 'mail-reader');

    const servers = (await rpc(ws, '_acpcode/mcp/servers/list', {})).result.servers;
    const tool = servers.find((s) => s.name === 'mail-reader');
    assert.ok(tool, JSON.stringify(servers));
    assert.equal(tool.defaultEnabled, false);
    assert.equal(tool.source, 'agent:morning-mail');
    assert.equal(tool.sandbox, 'srt');

    const routine = (await rpc(ws, '_acpcode/routines/get', { id: res.result.routineId })).result;
    assert.equal(routine.routine.enabled, false);
    assert.equal(routine.routine.currentVersion ?? routine.versions.length, 1);

    const stored = join(gw.dirs.base, 'state', 'agent-tools');
    const dirs = readdirSync(stored);
    assert.equal(dirs.length, 1);
    assert.match(dirs[0], /^[0-9a-f]{64}$/);
    assert.equal(statSync(join(stored, dirs[0], 'server.mjs')).mode & 0o777, 0o400);

    const again = await rpc(ws, '_acpcode/builder/import', { slug: 'morning-mail', hash, signature: signer('agent_import', hash) });
    assert.ok(again.result, JSON.stringify(again));
    const after = (await rpc(ws, '_acpcode/routines/get', { id: res.result.routineId })).result;
    assert.equal(after.versions.length, 1, 'a repeat of the same content must not make a version');

    writeFileSync(join(gw.dirs.root, 'acpcode-agents', 'morning-mail', 'agent.md'), 'Read it again.');
    const stale = await rpc(ws, '_acpcode/builder/import', { slug: 'morning-mail', hash, signature: signer('agent_import', hash) });
    assert.equal(stale.error?.code, -32001);
    assert.equal(stale.error.data?.reason, 'changed');
    ws.close();
  } finally {
    unlockTree(join(gw.dirs.base, 'state', 'agent-tools'));
    await gw.stop();
  }
});

test('skills of an agent come back by name from the routine', async () => {
  const gw = await boot();
  try {
    const { ws } = await connect(gw.url, auth());
    await rpc(ws, '_acpcode/builder/prepare', { goal: 'x' });
    writeAgent(gw, 'morning-mail', {
      'morning-mail/agent.json': AGENT([]),
      'morning-mail/agent.md': 'Read the mail.',
      'morning-mail/skills/summary/SKILL.md': 'How to summarise.',
      'morning-mail/skills/triage/SKILL.md': 'How to triage.',
    });
    const { hash } = await check(ws, 'morning-mail');
    const res = await rpc(ws, '_acpcode/builder/import', { slug: 'morning-mail', hash });
    assert.ok(res.result, JSON.stringify(res));
    const got = (await rpc(ws, '_acpcode/routines/get', { id: res.result.routineId })).result;
    assert.deepEqual(got.skills.map((s) => s.name), ['summary', 'triage']);
    assert.equal(got.skills[0].content, 'How to summarise.');
    ws.close();
  } finally {
    await gw.stop();
  }
});
