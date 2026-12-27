#!/usr/bin/env node
// Build the iOS app and send it to TestFlight with an App Store Connect API key (docs/TESTFLIGHT.md, D-174).
// It needs no Apple ID sign-in in Xcode, so it also works while the Mac's screen is locked.
//
//   node scripts/testflight.mjs install-key <AuthKey_ID.p8> --issuer <issuer id>
//   node scripts/testflight.mjs status
//   node scripts/testflight.mjs build    [--allow-dirty]   registers the app ID and signs; uploads nothing
//   node scripts/testflight.mjs upload   --yes             sends the last build to Apple and waits for it
//   node scripts/testflight.mjs release  --yes [--allow-dirty]   build, then upload
//
// The key is read in this process to sign short requests, and by xcodebuild through its path.
// It is never printed, never in an argument, and never inside the repository.
import { createPrivateKey, sign } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import {
  chmodSync, closeSync, existsSync, fstatSync, lstatSync, mkdirSync, openSync, readFileSync, realpathSync,
  rmSync, unlinkSync, writeFileSync, constants,
} from 'node:fs';
import { homedir } from 'node:os';
import { basename, dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = realpathSync(join(dirname(fileURLToPath(import.meta.url)), '..'));
const BUNDLE_ID = 'com.adammakarucha.acpcode';
const TEAM_ID = 'JNPGD7477Q';
const HOME = process.env.ACPCODE_TESTFLIGHT_HOME ?? homedir(); // tests only
const KEY_DIR = join(HOME, '.appstoreconnect', 'private_keys'); // where Apple's own tools look
const SETTINGS = join(HOME, '.appstoreconnect', 'acpcode.json'); // key id and issuer id, no secret
const WORK = join(HOME, 'Library', 'Caches', 'acpcode-testflight');
const ARCHIVE = join(WORK, 'ACPCode.xcarchive');
const RECORD = join(WORK, 'build.json');
const XCODEBUILD = process.env.ACPCODE_XCODEBUILD ?? '/usr/bin/xcodebuild'; // tests only
const API = apiBase(process.env.ACPCODE_ASC_URL);

class Problem extends Error {}
const fail = (text) => { throw new Problem(text); };

/** Apple's API, or a loopback address for the tests. Anything else would receive signed tokens. */
function apiBase(override) {
  if (!override) return 'https://api.appstoreconnect.apple.com';
  const url = new URL(override);
  if (url.hostname !== '127.0.0.1') throw new Error('ACPCODE_ASC_URL is for tests and must be 127.0.0.1');
  return url.origin;
}

// --- key -------------------------------------------------------------------------------------

/** Reads a private key file that only its owner can read. Never follows a link. */
function readKey(path, { anyMode = false } = {}) {
  let fd;
  try {
    fd = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
  } catch (e) {
    fail(e.code === 'ENOENT' ? `there is no key file at ${path}` : `the key file cannot be opened (${e.code})`);
  }
  try {
    const st = fstatSync(fd);
    if (!st.isFile() || st.size > 4096) fail('the key file is not a key');
    if (!anyMode && (st.mode & 0o077) !== 0) fail(`the key file can be read by others. Run: chmod 600 ${path}`);
    const text = readFileSync(fd, 'utf8');
    let key;
    try { key = createPrivateKey(text); } catch { fail('the key file is not a private key'); }
    if (key.asymmetricKeyType !== 'ec' || key.asymmetricKeyDetails?.namedCurve !== 'prime256v1') {
      fail('the key file is not an App Store Connect key (EC P-256)');
    }
    return { text, key };
  } finally {
    closeSync(fd);
  }
}

function installKey(args) {
  const issuer = option(args, '--issuer');
  const source = args.shift();
  if (!source || args.length) fail('usage: install-key <AuthKey_ID.p8> --issuer <issuer id>');
  if (!/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(issuer ?? '')) fail('--issuer needs the Issuer ID shown above the list of keys');
  const id = basename(source).match(/^AuthKey_([A-Z0-9]{8,14})\.p8$/)?.[1];
  if (!id) fail('the file must keep the name Apple gave it, AuthKey_<key id>.p8');
  const { text } = readKey(resolve(source), { anyMode: true });
  mkdirSync(KEY_DIR, { recursive: true, mode: 0o700 });
  chmodSync(dirname(KEY_DIR), 0o700);
  chmodSync(KEY_DIR, 0o700);
  const target = join(KEY_DIR, `AuthKey_${id}.p8`);
  if (resolve(source) === target) {
    chmodSync(target, 0o600);
  } else {
    if (existsSync(target)) {
      if (readKey(target, { anyMode: true }).text !== text) fail(`another key is already at ${target}`);
      chmodSync(target, 0o600);
    } else {
      writeFileSync(target, text, { mode: 0o600, flag: 'wx' });
    }
    readKey(target);
    unlinkSync(resolve(source));
  }
  writeFileSync(SETTINGS, `${JSON.stringify({ keyId: id, issuerId: issuer.toLowerCase() }, null, 2)}\n`, { mode: 0o600 });
  console.log(`Key ${id} is in place and the file you gave was removed.`);
  if (source.includes('Mobile Documents')) console.log('Also delete it on the phone: Files > Browse > Recently Deleted.');
}

function credentials() {
  if (!existsSync(SETTINGS)) fail('no key yet. Follow docs/TESTFLIGHT.md, step 1');
  const { keyId, issuerId } = JSON.parse(readFileSync(SETTINGS, 'utf8'));
  if (!/^[A-Z0-9]{8,14}$/.test(keyId ?? '') || !issuerId) fail(`${SETTINGS} is damaged. Run install-key again`);
  const path = join(KEY_DIR, `AuthKey_${keyId}.p8`);
  return { keyId, issuerId, path, key: readKey(path).key };
}

// --- App Store Connect API (read only) ---------------------------------------------------------

const b64 = (v) => Buffer.from(typeof v === 'string' ? v : JSON.stringify(v)).toString('base64url');

/** A token that lasts five minutes. Apple allows 20 (generating-tokens-for-api-requests). */
function token({ keyId, issuerId, key }) {
  const now = Math.floor(Date.now() / 1000);
  const body = `${b64({ alg: 'ES256', kid: keyId, typ: 'JWT' })}.${b64({
    iss: issuerId, iat: now, exp: now + 300, aud: 'appstoreconnect-v1',
  })}`;
  return `${body}.${sign('sha256', Buffer.from(body), { key, dsaEncoding: 'ieee-p1363' }).toString('base64url')}`;
}

async function get(cred, pathAndQuery) {
  let res;
  try {
    res = await fetch(API + pathAndQuery, {
      headers: { authorization: `Bearer ${token(cred)}` }, redirect: 'error', signal: AbortSignal.timeout(30_000),
    });
  } catch (e) {
    fail(`Apple could not be reached (${e.cause?.code ?? e.name})`);
  }
  if (res.status === 401) fail('Apple refused the key. It may be revoked, or the key id and issuer id do not belong together');
  if (res.status === 403) fail('the key has too little access. Make one with Admin access (docs/TESTFLIGHT.md, step 1)');
  if (!res.ok) fail(`Apple answered ${res.status} to GET ${pathAndQuery.split('?')[0]}`);
  return res.json();
}

const query = (o) => Object.entries(o).map(([k, v]) => `${k}=${encodeURIComponent(v)}`).join('&');

/** The app entry, or null while the owner has not made it. The API cannot make one. */
async function findApp(cred) {
  const { data } = await get(cred, `/v1/apps?${query({ 'filter[bundleId]': BUNDLE_ID, 'fields[apps]': 'name,bundleId', limit: 10 })}`);
  return data.find((a) => a.attributes.bundleId === BUNDLE_ID) ?? null;
}

async function builds(cred, app) {
  const { data } = await get(cred, `/v1/builds?${query({
    'filter[app]': app.id, sort: '-uploadedDate', 'fields[builds]': 'version,processingState,uploadedDate,expired', limit: 200,
  })}`);
  return data.map((b) => b.attributes);
}

// --- xcodebuild ----------------------------------------------------------------------------------

function xcodebuild(name, args) {
  const log = join(WORK, `${name}.log`);
  const fd = openSync(log, 'w', 0o600);
  console.log(`${name}: running, log in ${log}`);
  const r = spawnSync(XCODEBUILD, args, { cwd: ROOT, stdio: ['ignore', fd, fd] });
  closeSync(fd);
  if (r.status === 0) return;
  const text = readFileSync(log, 'utf8');
  const errors = [...new Set(text.split('\n').filter((l) => /error:/i.test(l)).map((l) => l.trim().slice(0, 300)))].slice(0, 6);
  if (/cloud.?signing permission|cloud-managed distribution/i.test(text)) errors.push('The key needs Admin access to sign (docs/TESTFLIGHT.md, step 1).');
  fail(`${name} failed (${r.error?.code ?? `exit ${r.status}`})\n${errors.join('\n')}`);
}

const auth = (c) => [
  '-allowProvisioningUpdates', '-authenticationKeyPath', c.path, '-authenticationKeyID', c.keyId, '-authenticationKeyIssuerID', c.issuerId,
];

function exportOptions(destination) {
  const path = join(WORK, `${destination}.plist`);
  writeFileSync(path, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>method</key><string>app-store-connect</string>
<key>destination</key><string>${destination}</string>
<key>teamID</key><string>${TEAM_ID}</string>
<key>signingStyle</key><string>automatic</string>
<key>testFlightInternalTestingOnly</key><true/>
<key>manageAppVersionAndBuildNumber</key><false/>
</dict></plist>
`);
  return path;
}

const git = (...args) => {
  const r = spawnSync('git', args, { cwd: ROOT, encoding: 'utf8' });
  if (r.status !== 0) fail(`git ${args[0]} failed`);
  return r.stdout.trimEnd();
};

/** Changes that end up in the app. Documents and the gateway do not. */
const dirtyAppFiles = () => git('status', '--porcelain', '--untracked-files=all').split('\n').filter(Boolean)
  .filter((l) => !/^.. "?(docs|gateway|deploy|scripts|\.claude)\//.test(l) && !/^.. "?[^/]+\.md"?$/.test(l));

function projectNumber() {
  const text = readFileSync(join(ROOT, 'ACPCode.xcodeproj', 'project.pbxproj'), 'utf8');
  return Math.max(...[...text.matchAll(/CURRENT_PROJECT_VERSION = (\d+);/g)].map((m) => Number(m[1])));
}

// --- commands --------------------------------------------------------------------------------------

async function build(cred, allowDirty) {
  const dirty = dirtyAppFiles();
  if (dirty.length && !allowDirty) fail(`these app files are not committed:\n${dirty.slice(0, 10).join('\n')}\nCommit them, or add --allow-dirty`);
  const app = await findApp(cred);
  const used = app ? (await builds(cred, app)).map((b) => Number.parseInt(b.version, 10)).filter(Number.isFinite) : [];
  // Apple takes each build number once, so a new build always gets a higher one. The project file is not changed.
  const number = Math.max(projectNumber(), ...used.map((n) => n + 1));
  mkdirSync(WORK, { recursive: true, mode: 0o700 });
  for (const old of [RECORD, ARCHIVE, join(WORK, 'export')]) rmSync(old, { recursive: true, force: true });
  console.log(`Build ${number} from ${git('rev-parse', '--short', 'HEAD')}${dirty.length ? ' with uncommitted changes' : ''}`);
  xcodebuild('archive', [
    '-project', 'ACPCode.xcodeproj', '-scheme', 'ACPCode', '-configuration', 'Release', '-destination', 'generic/platform=iOS',
    '-derivedDataPath', join(WORK, 'DerivedData'), '-archivePath', ARCHIVE, '-jobs', '6', ...auth(cred),
    `DEVELOPMENT_TEAM=${TEAM_ID}`, `CURRENT_PROJECT_VERSION=${number}`, 'archive',
  ]);
  xcodebuild('export', ['-exportArchive', '-archivePath', ARCHIVE, '-exportPath', join(WORK, 'export'), '-exportOptionsPlist', exportOptions('export'), ...auth(cred)]);
  writeFileSync(RECORD, `${JSON.stringify({ number, commit: git('rev-parse', 'HEAD'), dirty: dirty.length > 0, built: new Date().toISOString() }, null, 2)}\n`);
  console.log(`Build ${number} is signed and ready. Nothing was uploaded.`);
  if (!app) console.log('Next: make the app entry on the phone (docs/TESTFLIGHT.md, step 3), then run upload.');
}

async function upload(cred, yes) {
  if (!yes) fail('upload sends the app to Apple. Add --yes to do it');
  if (!existsSync(RECORD) || !existsSync(ARCHIVE)) fail('there is no finished build. Run build first');
  const { number, commit } = JSON.parse(readFileSync(RECORD, 'utf8'));
  const app = await findApp(cred);
  if (!app) fail('there is no app entry yet. Make it on the phone (docs/TESTFLIGHT.md, step 3)');
  const state = async () => (await builds(cred, app)).find((b) => b.version === String(number))?.processingState;
  if (await state()) fail(`build ${number} is already at Apple. Run build again for a new number`);
  xcodebuild('upload', ['-exportArchive', '-archivePath', ARCHIVE, '-exportOptionsPlist', exportOptions('upload'), ...auth(cred)]);
  console.log(`Build ${number} (${commit.slice(0, 7)}) is uploaded. Waiting for Apple to process it.`);
  const wait = Number(process.env.ACPCODE_TESTFLIGHT_WAIT_MS ?? 30_000); // tests only
  for (let i = 0; i < 60; i++) {
    const s = await state();
    if (s === 'VALID') { console.log(`Build ${number} is ready in TestFlight.`); return; }
    if (s === 'INVALID' || s === 'FAILED') fail(`Apple refused build ${number} (${s}). Apple sends the reason by email`);
    await new Promise((r) => setTimeout(r, wait));
  }
  console.log('Apple is still processing it. Run status later.');
}

async function status(cred) {
  const app = await findApp(cred);
  console.log(`key    ${cred.keyId}, accepted by Apple`);
  console.log(`app    ${app ? app.attributes.name : 'no app entry yet (docs/TESTFLIGHT.md, step 3)'}`);
  if (app) {
    const list = await builds(cred, app);
    for (const b of list.slice(0, 5)) console.log(`build  ${b.version}  ${b.expired ? 'EXPIRED' : b.processingState}  ${b.uploadedDate}`);
    if (!list.length) console.log('build  none uploaded');
  }
  if (existsSync(RECORD)) {
    const r = JSON.parse(readFileSync(RECORD, 'utf8'));
    console.log(`here   build ${r.number} from ${r.commit.slice(0, 7)}${r.dirty ? ' with uncommitted changes' : ''}, ${r.built}`);
  }
}

function option(args, name) {
  const i = args.indexOf(name);
  return i === -1 ? undefined : args.splice(i, 2)[1];
}
function flag(args, name) {
  const i = args.indexOf(name);
  if (i !== -1) args.splice(i, 1);
  return i !== -1;
}

async function main([command, ...args]) {
  if (command === 'install-key') return installKey(args);
  const yes = flag(args, '--yes');
  const allowDirty = flag(args, '--allow-dirty');
  if (!['status', 'build', 'upload', 'release'].includes(command) || args.length) {
    fail('usage: testflight.mjs install-key | status | build | upload | release (docs/TESTFLIGHT.md)');
  }
  if (command === 'release' && !yes) fail('release sends the app to Apple. Add --yes to do it');
  const cred = credentials();
  if (!relative(ROOT, cred.path).startsWith('..')) fail('the key must be outside the repository');
  if (command === 'status') return status(cred);
  if (command === 'release' && !(await findApp(cred))) fail('there is no app entry yet. Run build, then make it (docs/TESTFLIGHT.md, step 3)');
  if (command !== 'upload') await build(cred, allowDirty);
  if (command !== 'build') await upload(cred, yes);
}

main(process.argv.slice(2)).catch((e) => {
  console.error(e instanceof Problem ? e.message : `unexpected error: ${e.name}: ${e.message}`);
  process.exit(1);
});
