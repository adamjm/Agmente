// T-139: scripts/testflight.mjs against a fake Apple API and a fake xcodebuild, in a throwaway repository.
import { test, before, after, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { spawn, spawnSync } from 'node:child_process';
import { generateKeyPairSync, verify } from 'node:crypto';
import { chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const SCRIPT = join(dirname(fileURLToPath(import.meta.url)), '..', 'testflight.mjs');
const ISSUER = '11111111-2222-3333-4444-555555555555';
const BUNDLE = 'com.adammakarucha.acpcode';
let dir, repo, home, calls, server, base, pair, api;

const git = (...a) => {
  const r = spawnSync('git', ['-c', 'core.hooksPath=/dev/null', '-c', 'user.name=t', '-c', 'user.email=t@example.com', ...a], { cwd: repo, encoding: 'utf8' });
  assert.equal(r.status, 0, r.stderr);
};

before(async () => {
  pair = generateKeyPairSync('ec', { namedCurve: 'P-256' });
  server = createServer((req, res) => {
    const url = new URL(req.url, 'http://x');
    api.requests.push({ method: req.method, url, auth: req.headers.authorization });
    const send = (code, body) => { res.writeHead(code, { 'content-type': 'application/json' }); res.end(JSON.stringify(body)); };
    if (api.status) return send(api.status, {});
    if (url.pathname === '/v1/apps') return send(200, { data: api.apps });
    if (url.pathname === '/v1/builds') return send(200, { data: api.builds().map((attributes) => ({ attributes })) });
    return send(404, {});
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  base = `http://127.0.0.1:${server.address().port}`;
});
after(() => server.close());

afterEach(() => rmSync(dir, { recursive: true, force: true }));
beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'testflight-'));
  repo = join(dir, 'repo'); home = join(dir, 'home'); calls = join(dir, 'calls.jsonl');
  mkdirSync(join(repo, 'scripts'), { recursive: true }); mkdirSync(join(repo, 'ACPCode.xcodeproj')); mkdirSync(join(repo, 'ACPCode')); mkdirSync(home);
  cpSync(SCRIPT, join(repo, 'scripts', 'testflight.mjs'));
  writeFileSync(join(repo, 'ACPCode.xcodeproj', 'project.pbxproj'), 'CURRENT_PROJECT_VERSION = 58;\nCURRENT_PROJECT_VERSION = 1;\n');
  writeFileSync(join(repo, 'ACPCode', 'A.swift'), 'one\n');
  git('init', '-q'); git('add', '.'); git('commit', '-qm', 'one');
  writeFileSync(join(dir, 'xcodebuild'), `#!${process.execPath}
const fs = require('fs'); const a = process.argv.slice(2);
const plist = a.includes('-exportOptionsPlist') ? fs.readFileSync(a[a.indexOf('-exportOptionsPlist') + 1], 'utf8') : '';
fs.appendFileSync(${JSON.stringify(calls)}, JSON.stringify({ a, plist }) + '\\n');
if (process.env.FAKE_FAIL) { console.log(process.env.FAKE_FAIL); process.exit(70); }
if (a.includes('archive')) fs.mkdirSync(a[a.indexOf('-archivePath') + 1], { recursive: true });
`, { mode: 0o755 });
  api = { status: 0, apps: [], builds: () => [], requests: [] };
});

const run = (args, env = {}) => new Promise((done) => {
  const p = spawn(process.execPath, [join(repo, 'scripts', 'testflight.mjs'), ...args], {
    env: { PATH: process.env.PATH, HOME: home, ACPCODE_TESTFLIGHT_HOME: home, ACPCODE_ASC_URL: base, ACPCODE_XCODEBUILD: join(dir, 'xcodebuild'), ACPCODE_TESTFLIGHT_WAIT_MS: '5', ...env },
  });
  let out = '';
  p.stdout.on('data', (d) => { out += d; }); p.stderr.on('data', (d) => { out += d; });
  p.on('close', (code) => {
    const secret = pair.privateKey.export({ type: 'pkcs8', format: 'pem' }).split('\n')[1];
    assert.ok(!out.includes(secret), 'the key is printed');
    if (existsSync(calls)) assert.ok(!readFileSync(calls, 'utf8').includes(secret), 'the key is in an argument');
    done({ code, out });
  });
});
const keyFile = (name = 'AuthKey_ABCDE12345.p8', key = pair.privateKey) => {
  const p = join(dir, name);
  writeFileSync(p, key.export({ type: 'pkcs8', format: 'pem' }), { mode: 0o644 });
  return p;
};
const stored = () => join(home, '.appstoreconnect', 'private_keys', 'AuthKey_ABCDE12345.p8');
const install = async () => assert.equal((await run(['install-key', keyFile(), '--issuer', ISSUER])).code, 0);
const xcode = () => (existsSync(calls) ? readFileSync(calls, 'utf8').trim().split('\n').map((l) => JSON.parse(l)) : []);
const anApp = { id: '7', attributes: { bundleId: BUNDLE, name: 'My app' } };
const at = (version, processingState = 'VALID') => ({ version: String(version), processingState, uploadedDate: '2026-12-27' });

test('install-key moves the key, closes it to others and stores no secret beside it', async () => {
  const source = keyFile();
  const r = await run(['install-key', source, '--issuer', ISSUER]);
  assert.equal(r.code, 0, r.out);
  assert.ok(!existsSync(source));
  assert.equal(statSync(stored()).mode & 0o777, 0o600);
  assert.deepEqual(JSON.parse(readFileSync(join(home, '.appstoreconnect', 'acpcode.json'))), { keyId: 'ABCDE12345', issuerId: ISSUER });
});

test('install-key refuses a wrong name, issuer, link, kind of key, and a different key with the same id', async () => {
  const rsa = generateKeyPairSync('rsa', { modulusLength: 2048 }).privateKey;
  symlinkSync(keyFile('real.p8'), join(dir, 'AuthKey_LINK123456.p8'));
  for (const args of [
    [keyFile('key.p8'), '--issuer', ISSUER], [keyFile(), '--issuer', 'nope'], [keyFile()],
    [join(dir, 'AuthKey_LINK123456.p8'), '--issuer', ISSUER], [keyFile('AuthKey_RSA1234567.p8', rsa), '--issuer', ISSUER],
  ]) {
    assert.equal((await run(['install-key', ...args])).code, 1);
    assert.ok(existsSync(args[0]), 'a refused key file must stay');
  }
  await install();
  const other = keyFile('AuthKey_ABCDE12345.p8', generateKeyPairSync('ec', { namedCurve: 'P-256' }).privateKey);
  const before = readFileSync(stored(), 'utf8');
  assert.equal((await run(['install-key', other, '--issuer', ISSUER])).code, 1);
  assert.equal(readFileSync(stored(), 'utf8'), before);
  assert.ok(existsSync(other));
});

test('requests are reads with a valid short-lived signature', async () => {
  await install();
  api.apps = [anApp]; api.builds = () => [at(58)];
  const r = await run(['status']);
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /My app/); assert.match(r.out, /58 {2}VALID/);
  for (const q of api.requests) {
    assert.equal(q.method, 'GET');
    const [h, p, s] = q.auth.replace('Bearer ', '').split('.');
    assert.ok(verify('sha256', Buffer.from(`${h}.${p}`), { key: pair.publicKey, dsaEncoding: 'ieee-p1363' }, Buffer.from(s, 'base64url')));
    assert.deepEqual(JSON.parse(Buffer.from(h, 'base64url')), { alg: 'ES256', kid: 'ABCDE12345', typ: 'JWT' });
    const claims = JSON.parse(Buffer.from(p, 'base64url'));
    assert.equal(claims.iss, ISSUER); assert.equal(claims.aud, 'appstoreconnect-v1'); assert.ok(claims.exp - claims.iat <= 1200);
  }
});

test('build signs with the key and uploads nothing', async () => {
  await install();
  const r = await run(['build']);
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /Nothing was uploaded/); assert.match(r.out, /make the app entry/);
  const [archive, exported] = xcode();
  assert.equal(xcode().length, 2);
  for (const c of [archive, exported]) {
    assert.equal(c.a[c.a.indexOf('-authenticationKeyPath') + 1], stored());
    assert.ok(c.a.includes('-allowProvisioningUpdates'));
  }
  assert.ok(archive.a.includes('CURRENT_PROJECT_VERSION=58'));
  assert.match(exported.plist, /<string>export<\/string>/);
  assert.match(exported.plist, /testFlightInternalTestingOnly<\/key><true\/>/);
});

test('a build takes the next number Apple has not seen', async () => {
  await install();
  api.apps = [anApp]; api.builds = () => [at(61, 'INVALID'), at(60)];
  assert.equal((await run(['build'])).code, 0);
  assert.ok(xcode()[0].a.includes('CURRENT_PROJECT_VERSION=62'));
});

test('uncommitted app files stop a build, documents do not', async () => {
  await install();
  mkdirSync(join(repo, 'docs')); writeFileSync(join(repo, 'docs', 'x.md'), 'x');
  assert.equal((await run(['build'])).code, 0);
  writeFileSync(join(repo, 'ACPCode', 'New.swift'), 'new');
  const n = xcode().length;
  const r = await run(['build']);
  assert.equal(r.code, 1); assert.match(r.out, /New\.swift/); assert.equal(xcode().length, n);
  assert.match((await run(['build', '--allow-dirty'])).out, /uncommitted changes/);
});

test('upload needs --yes, a build and an app entry', async () => {
  await install();
  assert.match((await run(['upload'])).out, /--yes/);
  assert.match((await run(['release'])).out, /--yes/);
  assert.match((await run(['upload', '--yes'])).out, /Run build first/);
  assert.match((await run(['release', '--yes'])).out, /no app entry/);
  assert.equal(xcode().length, 0);
  await run(['build']);
  assert.match((await run(['upload', '--yes'])).out, /no app entry/);
  assert.equal(xcode().length, 2);
});

test('release builds, uploads once and waits for Apple', async () => {
  await install();
  api.apps = [anApp];
  let polls = 0;
  api.builds = () => (xcode().length < 3 ? [] : [at(58, ++polls < 3 ? 'PROCESSING' : 'VALID')]);
  const r = await run(['release', '--yes']);
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /ready in TestFlight/);
  assert.equal(xcode().filter((c) => c.plist.includes('<string>upload</string>')).length, 1);
  assert.match((await run(['upload', '--yes'])).out, /already at Apple/);
  assert.equal(xcode().length, 3);
});

test('a build that Apple refuses is an error', async () => {
  await install();
  api.apps = [anApp];
  api.builds = () => (xcode().length < 3 ? [] : [at(58, 'INVALID')]);
  const r = await run(['release', '--yes']);
  assert.equal(r.code, 1); assert.match(r.out, /refused build 58/);
});

test('a failed archive leaves no build to upload, and says why', async () => {
  await install();
  assert.equal((await run(['build'])).code, 0);
  const r = await run(['build'], { FAKE_FAIL: 'error: Cloud signing permission error' });
  assert.equal(r.code, 1); assert.match(r.out, /Cloud signing permission error/); assert.match(r.out, /Admin access/);
  api.apps = [anApp];
  assert.match((await run(['upload', '--yes'])).out, /Run build first/);
});

test('a refused key, a key open to others, and another API address', async () => {
  await install();
  api.status = 401; assert.match((await run(['status'])).out, /refused the key/);
  api.status = 403; assert.match((await run(['build'])).out, /too little access/);
  assert.equal(xcode().length, 0);
  assert.equal((await run(['status'], { ACPCODE_ASC_URL: 'https://example.com' })).code, 1);
  chmodSync(stored(), 0o644);
  const n = api.requests.length;
  assert.match((await run(['status'])).out, /chmod 600/);
  assert.equal(api.requests.length, n);
});

test('the app states why it uses the APIs Apple asks about', () => {
  const manifest = readFileSync(join(dirname(SCRIPT), '..', 'ACPCode', 'PrivacyInfo.xcprivacy'), 'utf8');
  for (const s of ['CategoryUserDefaults', 'CA92.1', 'CategoryFileTimestamp', 'C617.1']) assert.ok(manifest.includes(s));
});
