// Version 2 config and the owner's devices file, through the real binary (simplify 2.5, K1).
// A device is a token the owner enrols in devices.json; the gateway reloads that file on SIGHUP,
// closes the sockets of a removed device, and refuses to start on an empty or damaged file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { createServer } from 'node:net';
import { auth, connect, FAKE_AGENT, hashToken, makeDirs, nextClose, rpc, spawnGateway } from './helpers.mjs';

const NEW_TOKEN = 'device-two-token-abcdefghijklmnop';

async function freePort() {
  const srv = createServer();
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  const { port } = srv.address();
  await new Promise((r) => srv.close(r));
  return port;
}

/** A version 2 file with one unknown agent (the fake agent) and the devices file written first. */
async function setup(devicesText) {
  const dirs = await makeDirs();
  const state = join(dirs.base, 'state');
  const { mkdir } = await import('node:fs/promises');
  await mkdir(state, { recursive: true, mode: 0o700 });
  const devicesPath = join(state, 'devices.json');
  if (devicesText !== null) await writeFile(devicesPath, devicesText, { mode: 0o600 });
  const config = {
    version: 2,
    projects: dirs.root,
    agents: { echo: { command: [process.execPath, FAKE_AGENT] } },
    advanced: { testHost: true, stateDir: state, ports: { listen: 0, proxy: await freePort() } },
  };
  return { dirs, state, devicesPath, config };
}

const devicesJSON = (list) => JSON.stringify({ version: 1, devices: list });
const phone = { id: 'phone', identity: 'owner', sha256: hashToken('test-token-abcdefghijklmnop'), scope: 'full' };
const second = { id: 'tablet', identity: 'owner', sha256: hashToken(NEW_TOKEN), scope: 'full' };

test('a version 2 file starts, and an enrolled device runs a prompt through the agent', async () => {
  const s = await setup(devicesJSON([phone]));
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  try {
    const { status, ws } = await connect(gw.url, auth('test-token-abcdefghijklmnop'));
    assert.equal(status, 101);
    const made = await rpc(ws, '_acpcode/projects/create', { name: 'alpha', path: s.dirs.project });
    assert.ok(made.result?.project, JSON.stringify(made));
    const sid = (await rpc(ws, 'session/new', { cwd: s.dirs.project, mcpServers: [] })).result.sessionId;
    const turn = await rpc(ws, 'session/prompt', { sessionId: sid, prompt: [{ type: 'text', text: 'ping' }] });
    assert.equal(turn.result.stopReason, 'end_turn');
    ws.close();
  } finally {
    await gw.stop();
    await s.dirs.cleanup();
  }
});

test('a token that is not in devices.json is refused before upgrade', async () => {
  const s = await setup(devicesJSON([phone]));
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  try {
    const res = await connect(gw.url, auth(NEW_TOKEN));
    assert.equal(res.status, 401);
  } finally {
    await gw.stop();
    await s.dirs.cleanup();
  }
});

test('SIGHUP picks up a device added to devices.json at once', async () => {
  const s = await setup(devicesJSON([phone]));
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  try {
    assert.equal((await connect(gw.url, auth(NEW_TOKEN))).status, 401);
    await writeFile(s.devicesPath, devicesJSON([phone, second]), { mode: 0o600 });
    process.kill(gw.pid, 'SIGHUP');
    await gw.waitForAudit((a) => a.event === 'devices_reload');
    const res = await connect(gw.url, auth(NEW_TOKEN));
    assert.equal(res.status, 101);
    res.ws.close();
  } finally {
    await gw.stop();
    await s.dirs.cleanup();
  }
});

test('SIGHUP after a device is removed closes its socket and refuses its token', async () => {
  const s = await setup(devicesJSON([phone, second]));
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  try {
    const { ws } = await connect(gw.url, auth(NEW_TOKEN));
    const closed = nextClose(ws);
    await writeFile(s.devicesPath, devicesJSON([phone]), { mode: 0o600 });
    process.kill(gw.pid, 'SIGHUP');
    const { code } = await closed;
    assert.equal(code, 1008, 'a removed device is closed with a policy violation');
    assert.equal((await connect(gw.url, auth(NEW_TOKEN))).status, 401);
    assert.equal((await connect(gw.url, auth('test-token-abcdefghijklmnop'))).status, 101);
  } finally {
    await gw.stop();
    await s.dirs.cleanup();
  }
});

test('an empty devices.json stops the start', async () => {
  const s = await setup('');
  try {
    await assert.rejects(spawnGateway(s.config, { configDir: s.dirs.base }), /exited|devices/);
  } finally {
    await s.dirs.cleanup();
  }
});

test('a damaged devices.json stops the start', async () => {
  const s = await setup('{"version": 1, "devices": [');
  try {
    await assert.rejects(spawnGateway(s.config, { configDir: s.dirs.base }), /exited|devices/);
  } finally {
    await s.dirs.cleanup();
  }
});
