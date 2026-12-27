// `acpcode-gateway setup` on the built binary (simplify-build-plan 2.4): a new Mac gets a config the
// gateway loads and runs, a second run changes nothing, and a script without --yes writes nothing.
// The programs are stand-ins in <base>/bin.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { chmodSync, mkdirSync, readdirSync, readFileSync, existsSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { createServer as netServer } from 'node:net';
import { join } from 'node:path';
import { auth, connect, FAKE_AGENT, gatewayCommand, hashToken, makeDirs, rpc, spawnGateway, TOKEN } from './helpers.mjs';

const q = (s) => `'${s.replaceAll("'", "'\\''")}'`;

function script(path, body) {
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
}

async function freePort() {
  const srv = netServer();
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  const { port } = srv.address();
  await new Promise((r) => srv.close(r));
  return port;
}

/** A home with a projects folder, stand-in programs on PATH and a model server. */
async function newMac() {
  const dirs = await makeDirs();
  const bin = join(dirs.base, 'bin');
  const home = join(dirs.base, 'home');
  const projects = join(home, 'Projects');
  mkdirSync(bin, { recursive: true });
  mkdirSync(projects, { recursive: true });
  script(join(bin, 'srt'), 'while [ "$1" != "--" ]; do shift; done\nshift\nexec "$@"');
  script(join(bin, 'omp'), `if [ "$1" = "--version" ]; then echo 19.8.11; exit 0; fi\nexec ${q(process.execPath)} ${q(FAKE_AGENT)}`);
  const models = createServer((req, res) => res.end(JSON.stringify({ data: [{ id: 'model-a' }] })));
  await new Promise((r) => models.listen(0, '127.0.0.1', r));
  const env = { HOME: home, PATH: `${bin}:/usr/bin:/bin` };
  // Not spawnSync: the model server runs in this process and has to answer.
  const run = (...args) => new Promise((resolve) => {
    const [cmd, ...rest] = gatewayCommand();
    const child = spawn(cmd, [...rest, ...args], { env, stdio: ['ignore', 'pipe', 'pipe'], timeout: 30_000 });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => { stdout += d; });
    child.stderr.on('data', (d) => { stderr += d; });
    child.on('close', (status) => resolve({ status, stdout, stderr }));
  });
  const flags = [
    'setup', '--projects', projects, '--agents', 'assistant', '--model-url',
    `http://localhost:${models.address().port}/v1`, '--login-item', 'no',
  ];
  return {
    dirs, home, projects, run, flags,
    config: join(home, '.acpcode', 'config.json'),
    state: join(home, '.acpcode', 'state'),
    cleanup: async () => { models.close(); await dirs.cleanup(); },
  };
}

test('setup writes a config the gateway runs; a second run changes nothing', async () => {
  const mac = await newMac();
  let gw;
  try {
    const first = await mac.run(...mac.flags, '--yes');
    assert.equal(first.status, 0, `${first.stdout}\n${first.stderr}`);
    const written = readFileSync(mac.config, 'utf8');
    assert.equal(JSON.parse(written).version, 2);
    assert.ok(existsSync(join(mac.projects, 'workspace')), 'the assistant has its folder');

    const second = await mac.run(...mac.flags, '--yes');
    assert.equal(second.status, 0, `${second.stdout}\n${second.stderr}`);
    assert.match(second.stdout, /Nothing to change/);
    assert.equal(readFileSync(mac.config, 'utf8'), written);
    assert.deepEqual(readdirSync(join(mac.home, '.acpcode')).sort(), ['config.json', 'state']);

    // Free ports for the test, and a device as pairing would add it.
    const config = JSON.parse(written);
    config.advanced = { ports: { listen: 0, proxy: await freePort() } };
    writeFileSync(mac.config, JSON.stringify(config), { mode: 0o600 });
    const phone = { id: 'phone', identity: 'owner', sha256: hashToken(TOKEN), scope: 'full' };
    writeFileSync(join(mac.state, 'devices.json'), JSON.stringify({ version: 1, devices: [phone] }), { mode: 0o600 });
    gw = await spawnGateway(config, { configDir: join(mac.home, '.acpcode') });
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    ws.close();
    assert.ok(init.result._meta['acpcode/gateway'].extensions.includes('productivity'), JSON.stringify(init.result._meta));
  } finally {
    if (gw) await gw.stop();
    await mac.cleanup();
  }
});

test('setup without --yes and with no terminal input writes nothing', async () => {
  const mac = await newMac();
  try {
    const res = await mac.run(...mac.flags);
    assert.equal(res.status, 1, `${res.stdout}\n${res.stderr}`);
    assert.match(res.stderr, /--yes/);
    assert.equal(existsSync(join(mac.home, '.acpcode')), false);
    assert.equal(existsSync(join(mac.projects, 'workspace')), false);
  } finally {
    await mac.cleanup();
  }
});
