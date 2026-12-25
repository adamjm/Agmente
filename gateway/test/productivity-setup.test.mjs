// `productivity setup` on the built binary (D-172, T-134 to T-136): the command writes a config the
// gateway loads, a second run changes nothing, and the started gateway offers the productivity
// extension. The programs are stand-ins in <base>/bin, as in workspace-helpers.mjs.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { chmodSync, readFileSync, writeFileSync, existsSync, readdirSync, mkdirSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { FAKE_AGENT, auth, connect, gatewayCommand, makeDirs, rpc, spawnGateway, rawConfig } from './helpers.mjs';

const q = (s) => `'${s.replaceAll("'", "'\\''")}'`;

function script(path, body) {
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
}

function run(config, args) {
  const [cmd, ...rest] = gatewayCommand();
  return spawnSync(cmd, [...rest, '--config', config, 'productivity', ...args], { encoding: 'utf8', timeout: 30_000 });
}

test('setup writes a config the gateway loads; a second run changes nothing; the gateway reports productivity', async () => {
  const dirs = await makeDirs();
  let gw;
  try {
    const bin = join(dirs.base, 'bin');
    mkdirSync(bin, { recursive: true });
    script(join(bin, 'srt'), 'while [ "$1" != "--" ]; do shift; done\nshift\nexec "$@"');
    script(join(bin, 'omp'), `if [ "$1" = "--version" ]; then echo 19.8.11; exit 0; fi\nexec ${q(process.execPath)} ${q(FAKE_AGENT)}`);
    const config = rawConfig(dirs.root);
    const file = join(dirs.base, 'config.json');
    writeFileSync(file, JSON.stringify(config), { mode: 0o600 });
    const workspace = join(dirs.root, 'assistant');
    const port = 20000 + Math.floor(Math.random() * 40000);
    const setupArgs = [
      'setup', '--no-model', '--yes', '--omp', join(bin, 'omp'), '--srt', join(bin, 'srt'),
      '--workspace', workspace, '--timezone', 'Europe/London', '--proxy-port', String(port),
    ];

    const first = run(file, setupArgs);
    assert.equal(first.status, 0, `${first.stdout}\n${first.stderr}`);
    assert.match(first.stdout, /Productivity is on/);
    const written = readFileSync(file, 'utf8');
    const parsed = JSON.parse(written);
    assert.equal(parsed.productivity.workspace, workspace);
    assert.equal(parsed.productivity.runner, 'assistant');
    assert.equal(parsed.productivity.shellRunner, 'assistant-shell');
    assert.equal(parsed.defaultRunner, 'default');
    assert.equal(parsed.runners.default.command[0], config.agent.command[0], 'the agent kept its command');
    assert.equal(parsed.listen.port, config.listen.port, 'other keys are kept');
    assert.ok(existsSync(workspace), 'the workspace folder was made');
    const backups = readdirSync(dirs.base).filter((n) => n.startsWith('config.json.backup-'));
    assert.equal(backups.length, 1, 'one backup, next to the file');

    const second = run(file, setupArgs);
    assert.equal(second.status, 0, second.stderr);
    assert.match(second.stdout, /already on/);
    assert.equal(readFileSync(file, 'utf8'), written, 'a second run changed nothing');

    gw = await spawnGateway(JSON.parse(written), { configDir: dirs.base });
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    ws.close();
    assert.ok(init.result._meta['acpcode/gateway'].extensions.includes('productivity'), JSON.stringify(init.result._meta));
  } finally {
    if (gw) await gw.stop();
    await dirs.cleanup();
  }
});

test('setup refuses a non-terminal run without --yes, and writes nothing', async () => {
  const dirs = await makeDirs();
  try {
    const omp = join(dirs.base, 'omp');
    script(omp, 'echo 19.8.11');
    const file = join(dirs.base, 'config.json');
    writeFileSync(file, JSON.stringify(rawConfig(dirs.root)));
    const before = readFileSync(file, 'utf8');
    const res = await runAsync(file, ['setup', '--no-model', '--workspace', join(dirs.root, 'assistant'), '--timezone', 'Europe/London', '--omp', omp, '--srt', '/bin/sh']);
    assert.equal(res.status, 1, res.stdout + res.stderr);
    assert.match(res.stderr, /--yes is needed/);
    assert.equal(readFileSync(file, 'utf8'), before);
  } finally {
    await dirs.cleanup();
  }
});

test('setup with a bad flag exits 2', async () => {
  const dirs = await makeDirs();
  try {
    const file = join(dirs.base, 'config.json');
    writeFileSync(file, JSON.stringify(rawConfig(dirs.root)));
    const res = run(file, ['setup', '--no-model', '--model', 'x'.repeat(201)]);
    assert.equal(res.status, 2, res.stderr);
  } finally {
    await dirs.cleanup();
  }
});

test('the setup is not a socket method: the gateway answers method not found', async () => {
  const gw = await spawnGateway(rawConfig((await makeDirs()).root));
  try {
    const { ws } = await connect(gw.url, auth());
    const res = await rpc(ws, '_acpcode/productivity/setup', { model: 'x' });
    ws.close();
    assert.equal(res.error?.code, -32601, JSON.stringify(res));
  } finally {
    await gw.stop();
  }
});

// runAsync runs the gateway's setup without blocking this process, so an in-process model server answers.
function runAsync(file, args) {
  return new Promise((resolve) => {
    const child = spawn(gatewayCommand()[0], [...gatewayCommand().slice(1), '--config', file, 'productivity', ...args], {
      env: { PATH: process.env.PATH, HOME: process.env.HOME },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('close', (status) => resolve({ status, stdout, stderr }));
  });
}

test('setup against a local model server saves localhost, and the gateway starts on the written config', async () => {
  const model = createServer((req, res) => {
    if (req.url === '/v1/models') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ data: [{ id: 'local-test-model' }] }));
      return;
    }
    res.writeHead(404).end();
  });
  await new Promise((r) => model.listen(0, '127.0.0.1', r));
  const modelPort = model.address().port;
  const dirs = await makeDirs();
  let gw;
  try {
    const bin = join(dirs.base, 'bin');
    mkdirSync(bin, { recursive: true });
    script(join(bin, 'srt'), 'while [ "$1" != "--" ]; do shift; done\nshift\nexec "$@"');
    script(join(bin, 'omp'), `if [ "$1" = "--version" ]; then echo 19.8.11; exit 0; fi\nexec ${q(process.execPath)} ${q(FAKE_AGENT)}`);
    const config = rawConfig(dirs.root);
    const file = join(dirs.base, 'config.json');
    writeFileSync(file, JSON.stringify(config), { mode: 0o600 });
    const port = 20000 + Math.floor(Math.random() * 40000);
    const res = await runAsync(file, [
      'setup', '--model-url', `http://127.0.0.1:${modelPort}/v1`, '--yes', '--omp', join(bin, 'omp'), '--srt', join(bin, 'srt'),
      '--workspace', join(dirs.root, 'assistant'), '--timezone', 'Europe/London', '--proxy-port', String(port),
    ]);
    assert.equal(res.status, 0, `${res.stdout}\n${res.stderr}`);
    const saved = [
      readFileSync(join(config.stateDir, 'productivity', 'omp', 'models.yml'), 'utf8'),
      readFileSync(join(config.stateDir, 'productivity', 'omp', 'config.yml'), 'utf8'),
    ].join('\n');
    assert.ok(saved.includes(`http://localhost:${modelPort}/v1`), 'the saved address is localhost');
    assert.ok(!saved.includes('127.0.0.1'), 'no loopback IP is saved');
    assert.ok(saved.includes('local-test-model'), 'the model is saved');
    assert.ok(!/key|token|secret/i.test(saved.replace(/"[A-Za-z_]*(key|token|secret)[A-Za-z_]*"\s*:\s*"[A-Z_]*"/gi, '')), 'no key-like value is saved');

    gw = await spawnGateway(JSON.parse(readFileSync(file, 'utf8')), { configDir: dirs.base });
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    ws.close();
    assert.ok(init.result._meta['acpcode/gateway'].extensions.includes('productivity'));
  } finally {
    if (gw) await gw.stop();
    model.close();
    await dirs.cleanup();
  }
});
