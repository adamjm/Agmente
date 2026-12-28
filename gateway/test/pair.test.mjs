// Pairing a phone through the real binary (simplify-build-plan 3, D-177). The `pair` command opens a
// window over the control socket; a phone opens /pair with the one-time secret; the person types yes
// when both show the same six digits. Each test runs the binary, a phone (a WebSocket with a P-256
// key), and reads the audit log. The secret and the token must never reach the command's output or
// the audit log.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { existsSync } from 'node:fs';
import { mkdir, readFile, stat, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { join } from 'node:path';
import WebSocket, { WebSocketServer } from 'ws';
import { auth, connect, FAKE_AGENT, gatewayCommand, makeDirs, rpc, sleep, spawnGateway } from './helpers.mjs';

const sha256hex = (data) => createHash('sha256').update(data).digest('hex');

async function freePort() {
  const srv = createServer();
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  const { port } = srv.address();
  await new Promise((r) => srv.close(r));
  return port;
}

/** A version 2 config with one agent (the fake agent) and its state folder. */
async function v2Setup(extra = {}) {
  const dirs = await makeDirs();
  const state = join(dirs.base, 'state');
  await mkdir(state, { recursive: true, mode: 0o700 });
  const config = {
    version: 2,
    projects: dirs.root,
    address: 'gateway.test:8443',
    agents: { echo: { command: [process.execPath, FAKE_AGENT] } },
    advanced: { testHost: true, stateDir: state, ports: { listen: 0, proxy: await freePort() } },
    ...extra,
  };
  const configFile = join(dirs.base, 'config.json');
  await writeFile(configFile, JSON.stringify(config), { mode: 0o600 });
  return { dirs, state, config, configFile, devicesFile: join(state, 'devices.json') };
}

/** Start the gateway for a v2 setup. */
async function boot(setup = null) {
  const s = setup ?? (await v2Setup());
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  return { ...s, gw, async cleanup() { await gw.stop(); await s.dirs.cleanup(); } };
}

/** Run `pair --force` with the config. The command's output and exit are read as they come. */
function runPair(configFile, { args = [], env = {}, replaceEnv = false } = {}) {
  const [cmd, ...pre] = gatewayCommand();
  const child = spawn(cmd, [...pre, '--config', configFile, 'pair', '--force', ...args], {
    env: replaceEnv ? env : { ...process.env, ...env },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  let out = '';
  let err = '';
  child.stdout.on('data', (d) => { out += d; });
  child.stderr.on('data', (d) => { err += d; });
  const exited = new Promise((r) => child.once('exit', (code, signal) => r({ code, signal })));
  const waitFor = (text, ms = 8000) => poll(() => out.includes(text), ms, `the command output to show ${JSON.stringify(text)}`);
  return {
    child,
    out: () => out,
    err: () => err,
    exited,
    waitFor,
    answer: (text) => child.stdin.end(text),
  };
}

async function poll(check, ms, what) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (check()) return;
    await sleep(25);
  }
  throw new Error(`timed out waiting for ${what}`);
}

/** The secret and the address out of the code line the command printed. */
function codeFrom(text) {
  const line = text.split('\n').find((l) => l.startsWith('acpcode-pair:2?'));
  assert.ok(line, `no code line in:\n${text}`);
  const q = new URLSearchParams(line.slice('acpcode-pair:2?'.length));
  return { url: q.get('u'), secret: q.get('s'), name: q.get('n') };
}

/** Digits as the phone computes them: the same formula as the gateway (pairing.Digits). */
function digitsFor(gatewayId, nonce, spkiDer, secret) {
  const line = ['acpcode-pair-v2', gatewayId, nonce, sha256hex(spkiDer), sha256hex(Buffer.from(secret, 'utf8'))].join('\n');
  const value = createHash('sha256').update(line).digest().readUInt32BE(0) % 1_000_000;
  return String(value).padStart(6, '0');
}

/** A phone: a P-256 key and a socket on /pair. Messages from the Mac are collected in order. */
function newPhone() {
  const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
  return {
    pem: publicKey.export({ type: 'spki', format: 'pem' }),
    der: publicKey.export({ type: 'spki', format: 'der' }),
    privateKey,
    inbox: [],
    closed: null,
    ws: null,
  };
}

/**
 * Open /pair with a secret. Resolves { status, phone } where phone.ws is open when status is 101. The listeners
 * are set before the socket opens: the Mac's hello can arrive in the same packet as the upgrade response, and
 * a listener added after `connect` resolves would miss it.
 */
function openPair(url, secret, phone = newPhone(), headers = {}) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(`${url}pair`, { headers: { Authorization: `Bearer ${secret}`, ...headers }, perMessageDeflate: false });
    ws.on('message', (d) => phone.inbox.push(JSON.parse(d.toString())));
    ws.on('close', (code, reason) => {
      if (phone.ws === ws) phone.closed = { code, reason: reason.toString() };
    });
    ws.once('open', () => {
      phone.ws = ws;
      resolve({ status: 101, phone });
    });
    ws.once('unexpected-response', (req, res) => {
      req.destroy();
      resolve({ status: res.statusCode, phone });
    });
    ws.once('error', reject);
  });
}

async function nextFrom(phone, type, ms = 8000) {
  let found;
  await poll(() => {
    found = phone.inbox.find((m) => m.type === type);
    return Boolean(found);
  }, ms, `the phone to get ${type}`);
  return found;
}

async function waitClosed(phone, ms = 8000) {
  await poll(() => phone.closed !== null, ms, 'the phone socket to close');
  return phone.closed;
}

/** The commitment the phone checks: SHA-256 of the domain, the gateway id and the nonce (pairing.Commit). */
const commitmentFor = (gatewayId, nonce) => sha256hex(`acpcode-pair-commit-v2\n${gatewayId}\n${nonce}`);

/**
 * A copy of the app's rule (GatewayPairingMachine, tested in ACPClient): the check's nonce and gateway id must make
 * the commitment that the hello sent. Returns the digits, or null when the phone refuses and shows none. It shows
 * that what the gateway sends gives the phone enough to refuse; it does not test the app.
 */
function phoneDigits(hello, check, phone, secret) {
  if (commitmentFor(check.gatewayId, check.nonce) !== hello.commit) return null;
  return digitsFor(check.gatewayId, check.nonce, phone.der, secret);
}

/**
 * The phone waits for the Mac's hello, sends its offer, and waits for the check. The check must match the
 * commitment. Returns the check.
 */
async function offer(phone, name = "Adam's iPhone") {
  const h = await nextFrom(phone, 'hello');
  phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name, publicKey: phone.pem }));
  const check = await nextFrom(phone, 'check');
  assert.equal(commitmentFor(check.gatewayId, check.nonce), h.commit, 'the check does not match the commitment');
  return check;
}

/**
 * A man in the middle: a relay on loopback between the phone and the gateway. The gateway's `check` goes through
 * `mutate` first, so the phone receives what the attacker chose. Everything else passes unchanged.
 */
async function relay(gatewayUrl, secret, mutate = null) {
  const wss = new WebSocketServer({ host: '127.0.0.1', port: 0 });
  await new Promise((r) => wss.once('listening', r));
  const { port } = wss.address();
  const sockets = [];
  wss.on('connection', (client) => {
    const upstream = new WebSocket(`${gatewayUrl}pair`, { headers: { Authorization: `Bearer ${secret}` } });
    sockets.push(client, upstream);
    upstream.on('message', (d) => {
      const msg = JSON.parse(d.toString());
      client.send(JSON.stringify(mutate && msg.type === 'check' ? mutate(msg) : msg));
    });
    upstream.on('close', () => client.close());
    client.on('message', (d) => { if (upstream.readyState === WebSocket.OPEN) upstream.send(d.toString()); });
    client.on('close', () => upstream.close());
  });
  return {
    url: `ws://127.0.0.1:${port}/`,
    async close() {
      for (const s of sockets) s.terminate();
      await new Promise((r) => wss.close(r));
    },
  };
}

/** Nothing was stored: no devices file, or an empty list. */
async function nothingStored(file) {
  if (!existsSync(file)) return true;
  return (await deviceList(file)).length === 0;
}

const deviceList = async (file) => JSON.parse(await readFile(file, 'utf8')).devices;

test('a good pairing: the same digits on both sides, a token that connects, and a signed change', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const code = codeFrom(cli.out());
    assert.equal(code.url, 'wss://gateway.test:8443');
    const { status, phone } = await openPair(h.gw.url, code.secret);
    assert.equal(status, 101);
    const check = await offer(phone);
    const digits = digitsFor(check.gatewayId, check.nonce, phone.der, code.secret);
    const shown = `${digits.slice(0, 3)} ${digits.slice(3)}`;
    await cli.waitFor(`Does the phone show ${shown}?`);
    assert.match(cli.out(), /Phone name: "Adam's iPhone"/);
    cli.answer('yes\n');
    const paired = await nextFrom(phone, 'paired');
    assert.equal(paired.gatewayId, check.gatewayId);
    assert.equal(paired.identity, 'owner');
    assert.match(paired.device, /^adam-s-iphone-[0-9a-f]{4}$/);
    assert.equal((await waitClosed(phone)).code, 1000);
    const exit = await cli.exited;
    assert.equal(exit.code, 0, cli.err());
    assert.match(cli.out(), /Paired Adam's iPhone\. It can connect now and approve changes\./);

    // The stored device and its key, once.
    const devs = await deviceList(h.devicesFile);
    assert.equal(devs.length, 1);
    assert.equal(devs[0].id, paired.device);
    assert.equal(devs[0].scope, 'full');
    assert.equal(devs[0].sha256, sha256hex(paired.token));

    // The new token connects with no restart, and a change signed with the phone's key is accepted.
    const { status: ok, ws } = await connect(h.gw.url, auth(paired.token));
    assert.equal(ok, 101);
    const projects = await rpc(ws, '_acpcode/projects/list', {});
    assert.ok(projects.result?.projects, JSON.stringify(projects));
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const expires = Math.floor(Date.now() / 1000) + 120;
    const nonce = randomBytes(16).toString('hex');
    const msg = ['acpcode-step-sig-v1', check.gatewayId, 'mcp_server_put', sha256hex(entry), paired.device, nonce, String(expires)].join('\n');
    const sig = sign('sha256', Buffer.from(msg), { key: phone.privateKey, dsaEncoding: 'der' }).toString('base64');
    const put = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: { nonce, expires, sig } });
    assert.ok(put.result?.id, JSON.stringify(put));
    ws.close();

    // The token is never in the command's output or the audit log. The secret is printed once, in the
    // code the person scans (that is the terminal, not a log), so only the audit log is checked for it.
    const audit = JSON.stringify(h.gw.audit);
    assert.ok(!`${cli.out()}${cli.err()}${audit}`.includes(paired.token), 'the token appeared in an output or the audit log');
    assert.ok(!audit.includes(code.secret), 'the secret appeared in the audit log');
    assert.ok(!audit.includes(digits), 'the digits appeared in the audit log');
    const events = h.gw.audit.map((l) => l.event);
    assert.ok(events.includes('pair_opened') && events.includes('pair_offered'));
    assert.ok(h.gw.audit.find((l) => l.event === 'pair_done' && l.device === paired.device));
  } finally {
    await h.cleanup();
  }
});

test('the phone name is cleaned, and a new device id uses it', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone, '  \u200bLaptop\u202e  ');
    cli.answer('yes\n');
    const paired = await nextFrom(phone, 'paired');
    assert.match(paired.device, /^laptop-[0-9a-f]{4}$/);
    assert.equal((await cli.exited).code, 0);
  } finally {
    await h.cleanup();
  }
});

test('a decline stores nothing and tells the phone why', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    cli.answer('no\n');
    const refused = await nextFrom(phone, 'refused');
    assert.equal(refused.reason, 'declined');
    assert.equal((await waitClosed(phone)).code, 1008);
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.out(), /Not paired: the answer was not yes/);
    await assert.rejects(stat(h.devicesFile), 'a device list was written by a decline');
  } finally {
    await h.cleanup();
  }
});

test('an end of input is no: a copied code with no yes gives nothing', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    cli.answer('');
    assert.equal((await nextFrom(phone, 'refused')).reason, 'declined');
    assert.equal((await cli.exited).code, 1);
    await assert.rejects(stat(h.devicesFile));
  } finally {
    await h.cleanup();
  }
});

test('Ctrl-C ends the window: the offer is refused, nothing is stored, and the secret stops working', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    cli.child.kill('SIGINT');
    assert.equal((await nextFrom(phone, 'refused')).reason, 'declined');
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.err(), /Pairing was cancelled\. Nothing was saved\./);
    await assert.rejects(stat(h.devicesFile));
    const late = await openPair(h.gw.url, secret);
    assert.equal(late.status, 401);
  } finally {
    await h.cleanup();
  }
});

test('a killed command ends the window the same way', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    cli.child.kill('SIGKILL');
    assert.equal((await nextFrom(phone, 'refused')).reason, 'declined');
    await cli.exited;
    await assert.rejects(stat(h.devicesFile));
    assert.equal((await openPair(h.gw.url, secret)).status, 401);
  } finally {
    await h.cleanup();
  }
});

test('a second offer for a taken window is refused as used, and the first is still answered', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const first = await openPair(h.gw.url, secret);
    await offer(first.phone);
    await cli.waitFor('Type yes to connect it');
    const second = await openPair(h.gw.url, secret);
    assert.equal(second.status, 101);
    // A taken window answers an offer with "used" at once, and sends no check.
    second.phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name: 'Other', publicKey: second.phone.pem }));
    assert.equal((await nextFrom(second.phone, 'refused')).reason, 'used');
    assert.ok(!second.phone.inbox.some((m) => m.type === 'check'));
    cli.answer('yes\n');
    assert.ok(await nextFrom(first.phone, 'paired'));
    assert.equal((await cli.exited).code, 0);
  } finally {
    await h.cleanup();
  }
});

test('a second command replaces the first, and the first is told', async () => {
  const h = await boot();
  try {
    const first = runPair(h.configFile);
    await first.waitFor('acpcode-pair:2?');
    const oldSecret = codeFrom(first.out()).secret;
    const second = runPair(h.configFile);
    await second.waitFor('acpcode-pair:2?');
    assert.equal((await first.exited).code, 1);
    assert.match(first.out(), /Another pair took over/);
    assert.equal((await openPair(h.gw.url, oldSecret)).status, 401);
    second.child.kill('SIGINT');
    await second.exited;
  } finally {
    await h.cleanup();
  }
});

test('a wrong secret, a device token and the normal path with the secret are 401; no window is 401', async () => {
  const h = await boot();
  try {
    // No window yet.
    assert.equal((await openPair(h.gw.url, 'no-window-secret-abcdefghijklmnopqrstuvwxyz')).status, 401);
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    assert.equal((await openPair(h.gw.url, 'wrong-secret-abcdefghijklmnopqrstuvwxyz')).status, 401);
    // The normal path never takes the secret.
    assert.equal((await connect(h.gw.url, auth(secret))).status, 401);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('/pair refuses an Origin header with 403, and the wrong secret ten times locks the address out', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const res = await connect(`${h.gw.url}pair`, { Authorization: `Bearer ${secret}`, Origin: 'https://evil.example' });
    assert.equal(res.status, 403);
    for (let i = 0; i < 10; i += 1) {
      assert.equal((await connect(`${h.gw.url}pair`, { Authorization: `Bearer nope-${i}-abcdefghijklmnopqrstuvwx` })).status, 401);
    }
    assert.equal((await connect(`${h.gw.url}pair`, { Authorization: `Bearer ${secret}` })).status, 429);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('a /pair socket sends one offer of at most 8 KiB: a larger message closes it with 1009', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    phone.ws.send('x'.repeat(9 * 1024));
    assert.equal((await waitClosed(phone)).code, 1009);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('a gateway restart in the middle stores nothing, and the old secret is refused after it', async () => {
  const s = await v2Setup();
  let h = await boot(s);
  try {
    const cli = runPair(s.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    await h.gw.stop();
    assert.equal((await nextFrom(phone, 'refused')).reason, 'declined');
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.err(), /The gateway stopped before pairing finished\. Nothing was saved\./);
    await assert.rejects(stat(s.devicesFile));
    // A new gateway with the same state has no window: the old secret is refused.
    h = { ...h, gw: await spawnGateway(s.config, { configDir: s.dirs.base }) };
    assert.equal((await openPair(h.gw.url, secret)).status, 401);
  } finally {
    await h.gw.stop();
    await s.dirs.cleanup();
  }
});

/** Pair a phone and type yes. Resolves the paired message and the command's output. */
async function pairPhone(h, phone = newPhone(), name = 'Phone') {
  const cli = runPair(h.configFile);
  await cli.waitFor('acpcode-pair:2?');
  const { secret } = codeFrom(cli.out());
  await openPair(h.gw.url, secret, phone);
  await offer(phone, name);
  await cli.waitFor('Type yes to connect it');
  cli.answer('yes\n');
  const paired = await nextFrom(phone, 'paired');
  assert.equal((await cli.exited).code, 0, cli.err());
  return { paired, out: cli.out(), secret };
}

// A second gateway on one state folder starts, as it did before (the older lock tests rely on it). It
// has no pairing socket, and it must not take the first one's: not the socket, not the temp folder a
// long path moves it to.
for (const [where, stateName] of [['in the state folder', 'state'], ['in the temp folder', `state-${'x'.repeat(100)}`]]) {
  test(`a second gateway leaves the first one's pairing socket ${where} alone`, async () => {
    const s = await v2Setup();
    const state = join(s.dirs.base, stateName);
    await mkdir(state, { recursive: true, mode: 0o700 });
    s.config.advanced.stateDir = state;
    await writeFile(s.configFile, JSON.stringify(s.config), { mode: 0o600 });
    const first = await boot(s);
    let second;
    try {
      second = await spawnGateway(s.config, { configDir: s.dirs.base });
      await poll(() => second.audit.some((l) => l.event === 'control_unavailable'), 8000, 'the second gateway to say it has no pairing socket');
      assert.match(second.audit.find((l) => l.event === 'control_unavailable').reason, /already running/);
      await pairPhone(first, newPhone(), 'While both run');
      await second.stop();
      second = null;
      await pairPhone(first, newPhone(), 'After the second stopped');
    } finally {
      await second?.stop();
      await first.cleanup();
    }
  });
}

test('a gateway whose pairing socket cannot be made still runs, and pair says what is wrong', async () => {
  const s = await v2Setup();
  await writeFile(join(s.state, 'control.sock'), 'in the way', { mode: 0o600 });
  const h = await boot(s);
  try {
    await poll(() => h.gw.audit.some((l) => l.event === 'control_unavailable'), 8000, 'control_unavailable');
    const cli = runPair(h.configFile);
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.err(), /gateway is running, but its pairing socket is not open.*control_unavailable/s);
    assert.equal(cli.out(), '');
    assert.equal(await readFile(join(s.state, 'control.sock'), 'utf8'), 'in the way');
  } finally {
    await h.cleanup();
  }
});

test('a paired phone still connects, and signs, after a restart', async () => {
  const s = await v2Setup();
  let h = await boot(s);
  try {
    const phone = newPhone();
    const { paired } = await pairPhone(h, phone);
    await h.gw.stop();
    h = { ...h, gw: await spawnGateway(s.config, { configDir: s.dirs.base }) };
    const { status, ws } = await connect(h.gw.url, auth(paired.token));
    assert.equal(status, 101);
    const key = await rpc(ws, '_acpcode/device/key', {});
    assert.equal(key.result?.enrolled, true, JSON.stringify(key));
    ws.close();
  } finally {
    await h.gw.stop();
    await s.dirs.cleanup();
  }
});

test('a device token does not open /pair', async () => {
  const h = await boot();
  try {
    const { paired } = await pairPhone(h);
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    assert.equal((await openPair(h.gw.url, paired.token)).status, 401);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('a key that was paired before is refused as bad_key, and nothing new is stored', async () => {
  const h = await boot();
  try {
    const phone = newPhone();
    await pairPhone(h, phone);
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    phone.inbox.length = 0;
    await openPair(h.gw.url, secret, phone);
    await offer(phone, 'Again');
    await cli.waitFor('Type yes to connect it');
    cli.answer('yes\n');
    assert.equal((await nextFrom(phone, 'refused')).reason, 'bad_key');
    assert.equal((await cli.exited).code, 1);
    assert.equal((await deviceList(h.devicesFile)).length, 1);
  } finally {
    await h.cleanup();
  }
});

test('a phone that leaves before the answer gets nothing, and the command ends', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    await cli.waitFor('Type yes to connect it');
    phone.ws.terminate();
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.out(), /connect it: \nThe phone went away/);
    await assert.rejects(stat(h.devicesFile));
  } finally {
    await h.cleanup();
  }
});

test('an offer with a repeated or misspelt key, or binary, is bad_offer and takes nothing', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const good = { type: 'offer', version: 1, name: 'x', publicKey: newPhone().pem };
    const bad = [
      JSON.stringify(good).replace('{', '{"name":"y",'),
      JSON.stringify(good).replace('"name"', '"Name"'),
      Buffer.from(JSON.stringify(good)),
      'not json',
    ];
    for (const message of bad) {
      const { phone } = await openPair(h.gw.url, secret);
      phone.ws.send(message);
      assert.equal((await nextFrom(phone, 'refused')).reason, 'bad_offer', String(message));
      assert.equal((await waitClosed(phone)).code, 1008);
    }
    // The window is still free for a real phone.
    const { phone } = await openPair(h.gw.url, secret);
    await offer(phone);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('the command makes no code without an address, and says to run setup', async () => {
  const dirs = await makeDirs();
  try {
    const state = join(dirs.base, 'state');
    await mkdir(state, { recursive: true, mode: 0o700 });
    const config = {
      version: 2,
      projects: dirs.root,
      agents: { echo: { command: [process.execPath, FAKE_AGENT] } },
      advanced: { testHost: true, stateDir: state, ports: { listen: 0, proxy: await freePort() } },
    };
    const configFile = join(dirs.base, 'config.json');
    await writeFile(configFile, JSON.stringify(config), { mode: 0o600 });
    const cli = runPair(configFile);
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.err(), /no address for phones.*setup/s);
    assert.equal(cli.out(), '');
  } finally {
    await dirs.cleanup();
  }
});

test('with no gateway running, the command says so and makes no code', async () => {
  const s = await v2Setup();
  try {
    const cli = runPair(s.configFile);
    assert.equal((await cli.exited).code, 1);
    assert.match(cli.err(), /No gateway is running/);
    assert.ok(!cli.out().includes('acpcode-pair:2'));
  } finally {
    await s.dirs.cleanup();
  }
});

test('the default config file is read when no --config is given', async () => {
  const s = await v2Setup();
  const home = join(s.dirs.base, 'home');
  await mkdir(join(home, '.acpcode'), { recursive: true, mode: 0o700 });
  await writeFile(join(home, '.acpcode', 'config.json'), JSON.stringify(s.config), { mode: 0o600 });
  const gw = await spawnGateway(s.config, { configDir: s.dirs.base });
  try {
    const [cmd, ...pre] = gatewayCommand();
    const child = spawn(cmd, [...pre, 'pair', '--force'], { env: { ...process.env, HOME: home }, stdio: ['pipe', 'pipe', 'pipe'] });
    let out = '';
    child.stdout.on('data', (d) => { out += d; });
    await poll(() => out.includes('acpcode-pair:2?'), 8000, 'a code from the default file');
    child.kill('SIGINT');
    await new Promise((r) => child.once('exit', r));
  } finally {
    await gw.stop();
    await s.dirs.cleanup();
  }
});

test('a version 1 file has no address: pair says to run setup', async () => {
  const dirs = await makeDirs();
  try {
    const configFile = join(dirs.base, 'v1.json');
    await writeFile(configFile, JSON.stringify({
      listen: { host: '127.0.0.1', port: 0 }, trustProxy: false,
      tokens: [{ id: 'phone', identity: 'owner', sha256: createHash('sha256').update('test-token-abcdefghijklmnop').digest('hex') }],
      agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH'] },
      projects: { roots: [dirs.root] }, stateDir: join(dirs.base, 'state'),
      runner: { kind: 'host', allowHost: true },
    }), { mode: 0o600 });
    const v1 = runPair(configFile);
    assert.equal((await v1.exited).code, 1);
    assert.match(v1.err(), /no address for phones.*setup/s);
  } finally {
    await dirs.cleanup();
  }
});

test('a /pair socket sends at most four messages: the fifth closes it with 1008', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name: 'x', publicKey: phone.pem }));
    for (let i = 0; i < 4; i += 1) phone.ws.send('{}');
    const closed = await waitClosed(phone);
    assert.equal(closed.code, 1008);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

// The window's five minutes are covered by the Go tests on a fake clock: a real wait is too long here.

test('the Mac says hello with a commitment before any offer, and the check answers it', async () => {
  const h = await boot();
  try {
    const cli = runPair(h.configFile);
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    const { phone } = await openPair(h.gw.url, secret);
    const hello = await nextFrom(phone, 'hello');
    assert.deepEqual(Object.keys(hello).sort(), ['commit', 'type']);
    assert.match(hello.commit, /^[0-9a-f]{64}$/);
    assert.equal(phone.inbox[0], hello, 'hello is the first message');
    assert.ok(!phone.inbox.some((m) => m.type === 'check'), 'the check came before any offer');
    const check = await offer(phone);
    assert.equal(commitmentFor(check.gatewayId, check.nonce), hello.commit);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    await h.cleanup();
  }
});

test('a man in the middle who changes the nonce is refused by the phone, and nothing is stored', async () => {
  const h = await boot();
  const cli = runPair(h.configFile);
  let mitm = null;
  try {
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    mitm = await relay(h.gw.url, secret, (msg) => ({ ...msg, nonce: (msg.nonce[0] === '0' ? '1' : '0') + msg.nonce.slice(1) }));
    const { status, phone } = await openPair(mitm.url, secret);
    assert.equal(status, 101);
    const hello = await nextFrom(phone, 'hello');
    phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name: 'Mitm', publicKey: phone.pem }));
    const check = await nextFrom(phone, 'check');
    assert.equal(phoneDigits(hello, check, phone, secret), null, 'the phone accepted a changed nonce');
    assert.ok(await nothingStored(h.devicesFile));
  } finally {
    if (mitm) await mitm.close();
    cli.child.kill('SIGINT');
    await cli.exited;
    await h.cleanup();
  }
});

test('a man in the middle who changes the gateway id is refused by the phone, and nothing is stored', async () => {
  const h = await boot();
  const cli = runPair(h.configFile);
  let mitm = null;
  try {
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    mitm = await relay(h.gw.url, secret, (msg) => ({ ...msg, gatewayId: msg.gatewayId === 'f'.repeat(32) ? '0'.repeat(32) : 'f'.repeat(32) }));
    const { status, phone } = await openPair(mitm.url, secret);
    assert.equal(status, 101);
    const hello = await nextFrom(phone, 'hello');
    phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name: 'Mitm', publicKey: phone.pem }));
    const check = await nextFrom(phone, 'check');
    assert.equal(phoneDigits(hello, check, phone, secret), null, 'the phone accepted a changed gateway id');
    assert.ok(await nothingStored(h.devicesFile));
  } finally {
    if (mitm) await mitm.close();
    cli.child.kill('SIGINT');
    await cli.exited;
    await h.cleanup();
  }
});

test('through a relay that changes nothing, the phone computes the digits the Mac shows', async () => {
  const h = await boot();
  const cli = runPair(h.configFile);
  let mitm = null;
  try {
    await cli.waitFor('acpcode-pair:2?');
    const { secret } = codeFrom(cli.out());
    mitm = await relay(h.gw.url, secret);
    const { phone } = await openPair(mitm.url, secret);
    const hello = await nextFrom(phone, 'hello');
    phone.ws.send(JSON.stringify({ type: 'offer', version: 1, name: 'Relay', publicKey: phone.pem }));
    const check = await nextFrom(phone, 'check');
    const digits = phoneDigits(hello, check, phone, secret);
    assert.ok(digits, 'the phone refused an unchanged check');
    await cli.waitFor(`Does the phone show ${digits.slice(0, 3)} ${digits.slice(3)}?`);
    cli.child.kill('SIGINT');
    await cli.exited;
  } finally {
    if (mitm) await mitm.close();
    await h.cleanup();
  }
});
