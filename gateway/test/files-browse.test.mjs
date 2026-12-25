// Browse a project's files over the socket (goals plan 22.1, D-166, FR-86, NFR-24, T-112):
// _acpcode/files/list and _acpcode/files/read.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync, renameSync, symlinkSync, truncateSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, hashToken, rpc, startGateway, useProject } from './helpers.mjs';

const INTENT_TOKEN = 'intent-token-abcdefghijklmnop';
const CHUNK = 262144;

async function setup(overrides = {}) {
  const gw = await startGateway({
    tokens: [
      { id: 'phone', identity: 'owner', sha256: hashToken('test-token-abcdefghijklmnop') },
      { id: 'intent', identity: 'owner', scope: 'intent', sha256: hashToken(INTENT_TOKEN) },
    ],
    ...overrides,
  });
  const { ws } = await connect(gw.url, auth());
  const { project } = await useProject(gw, ws);
  return { gw, ws, project, dir: gw.dirs.project, close: async () => { ws.close(); await gw.stop(); } };
}

test('a folder lists folders first, hides .git, and gives secrets with no size', async () => {
  const s = await setup();
  try {
    mkdirSync(join(s.dir, 'src'));
    mkdirSync(join(s.dir, '.git'));
    mkdirSync(join(s.dir, 'secrets'));
    writeFileSync(join(s.dir, 'notes.txt'), 'hello');
    writeFileSync(join(s.dir, '.env'), 'TOKEN=abc');
    const res = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id });
    assert.equal(res.error, undefined, JSON.stringify(res.error));
    const names = res.result.entries.map((e) => e.name);
    assert.deepEqual(names, ['secrets', 'src', '.env', 'notes.txt']);
    const secret = res.result.entries.find((e) => e.name === '.env');
    assert.deepEqual({ kind: secret.kind, hidden: secret.hidden, size: secret.size }, { kind: 'file', hidden: true, size: null });
    const file = res.result.entries.find((e) => e.name === 'notes.txt');
    assert.equal(file.size, 5);
    assert.match(file.modified, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/);
    assert.equal(res.result.entries.find((e) => e.name === 'src').size, null);
  } finally {
    await s.close();
  }
});

test('list refuses ../, absolute, .git at any depth, a secret folder, a missing path and a file', async () => {
  const s = await setup();
  try {
    mkdirSync(join(s.dir, 'secrets'));
    mkdirSync(join(s.dir, 'src', '.git'), { recursive: true });
    writeFileSync(join(s.dir, 'a.txt'), 'a');
    const cases = [
      ['../x', 'path'],
      ['/etc', 'path'],
      ['src/.git', 'the .git folder is never listed or read'],
      ['SRC/.Git', 'the .git folder is never listed or read'],
      ['secrets', 'this is on the secret deny-list'],
      ['Secrets', 'this is on the secret deny-list'],
      ['missing', 'file does not exist'],
      ['a.txt', 'path is not a folder'],
    ];
    for (const [path, text] of cases) {
      const res = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id, path });
      assert.equal(res.error?.code, -32602, `${path}: ${JSON.stringify(res)}`);
      assert.equal(typeof res.error.message, 'string', path);
      if (text === 'path') assert.match(res.error.message, /^path must be relative/, path);
      else assert.ok(res.error.message.length > 0, path);
    }
    const line = await s.gw.waitForAudit((l) => l.event === 'file_refused' && l.path === 'secrets');
    assert.equal(line.reason, 'secret');
  } finally {
    await s.close();
  }
});

test('a link is followed only into the project and only to a non-secret target', async () => {
  const s = await setup();
  try {
    writeFileSync(join(s.dir, 'real.txt'), 'real');
    writeFileSync(join(s.gw.dirs.outside, 'out.txt'), 'out');
    symlinkSync(join(s.gw.dirs.outside, 'out.txt'), join(s.dir, 'out-link.txt'));
    symlinkSync(join(s.dir, 'real.txt'), join(s.dir, 'in-link.txt'));
    symlinkSync(join(s.dir, '.env'), join(s.dir, 'env-link.txt'));
    writeFileSync(join(s.dir, '.env'), 'x');
    const res = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id });
    const names = res.result.entries.map((e) => e.name);
    assert.ok(names.includes('in-link.txt'));
    assert.ok(names.includes('real.txt'));
    assert.ok(!names.includes('out-link.txt'), 'a link out of the project is left out');
    assert.ok(!names.includes('env-link.txt'), 'a link to a secret is left out');
    const read = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'out-link.txt' });
    assert.equal(read.error?.code, -32602);
  } finally {
    await s.close();
  }
});

test('a folder longer than one page is paged with an opaque cursor', async () => {
  const s = await setup();
  try {
    for (let i = 0; i < 501; i += 1) writeFileSync(join(s.dir, `f${String(i).padStart(3, '0')}.txt`), '');
    const first = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id });
    assert.equal(first.result.entries.length, 500);
    assert.ok(first.result.nextCursor);
    const second = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id, cursor: first.result.nextCursor });
    assert.equal(second.result.entries.length, 1);
    assert.equal(second.result.nextCursor, undefined);
    const all = [...first.result.entries, ...second.result.entries].map((e) => e.name);
    assert.equal(new Set(all).size, 501);
    const bad = await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id, cursor: 'not a cursor!' });
    assert.equal(bad.error?.code, -32602);
  } finally {
    await s.close();
  }
});

test('read returns a chunk with its etag, mime and eof, and audits the first chunk only', async () => {
  const s = await setup();
  try {
    writeFileSync(join(s.dir, 'hello.md'), 'hello world');
    const first = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'hello.md', length: 5 });
    assert.equal(first.error, undefined, JSON.stringify(first.error));
    const r = first.result;
    assert.equal(Buffer.from(r.contentBase64, 'base64').toString(), 'hello');
    assert.equal(r.offset, 0);
    assert.equal(r.size, 11);
    assert.equal(r.eof, false);
    assert.equal(r.mime, 'text/markdown');
    assert.match(r.etag, /^[0-9a-f]{64}$/);
    const rest = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'hello.md', offset: 5, etag: r.etag });
    assert.equal(Buffer.from(rest.result.contentBase64, 'base64').toString(), ' world');
    assert.equal(rest.result.eof, true);
    await s.gw.waitForAudit((l) => l.event === 'file_read' && l.path === 'hello.md');
    const reads = s.gw.audit.filter((l) => l.event === 'file_read' && l.path === 'hello.md');
    assert.equal(reads.length, 1, 'only the chunk at offset 0 is audited');
  } finally {
    await s.close();
  }
});

test('a chunk is at most 256 KiB; a length past it is refused; offset past the end is empty with eof', async () => {
  const s = await setup();
  try {
    const body = Buffer.alloc(CHUNK + 1024, 0x61);
    writeFileSync(join(s.dir, 'big.txt'), body);
    const over = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'big.txt', length: CHUNK + 1 });
    assert.equal(over.error?.code, -32602);
    const one = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'big.txt' });
    assert.equal(one.result.contentBase64 && Buffer.from(one.result.contentBase64, 'base64').length, CHUNK);
    assert.equal(one.result.eof, false);
    const past = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'big.txt', offset: 10 * CHUNK });
    assert.equal(past.result.contentBase64, '');
    assert.equal(past.result.eof, true);
  } finally {
    await s.close();
  }
});

test('a file replaced by one of the same size between chunks is refused as changed', async () => {
  const s = await setup();
  try {
    writeFileSync(join(s.dir, 'same.txt'), 'aaaa');
    const first = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'same.txt', length: 2 });
    writeFileSync(join(s.dir, 'same.tmp'), 'bbbb');
    renameSync(join(s.dir, 'same.tmp'), join(s.dir, 'same.txt'));
    const again = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'same.txt', offset: 2, etag: first.result.etag });
    assert.equal(again.error?.code, -32001, JSON.stringify(again));
    assert.deepEqual(again.error.data, { reason: 'changed' });
  } finally {
    await s.close();
  }
});

test('a named pipe is refused at once and never blocks the read', async () => {
  const s = await setup();
  try {
    execFileSync('mkfifo', [join(s.dir, 'pipe')]);
    const started = Date.now();
    const res = await Promise.race([
      rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'pipe' }),
      new Promise((resolve) => setTimeout(() => resolve({ timedOut: true }), 3000)),
    ]);
    assert.equal(res.timedOut, undefined, 'the read blocked on a FIFO');
    assert.equal(res.error?.code, -32602);
    assert.ok(Date.now() - started < 3000);
  } finally {
    await s.close();
  }
});

test('read refuses .git, secrets and their case variants, and a file over 100 MiB without reading it', async () => {
  const s = await setup();
  try {
    mkdirSync(join(s.dir, '.git'));
    writeFileSync(join(s.dir, '.git', 'config'), 'x');
    mkdirSync(join(s.dir, 'secrets'));
    writeFileSync(join(s.dir, 'secrets', 'k.txt'), 'k');
    writeFileSync(join(s.dir, 'api.key'), 'k');
    writeFileSync(join(s.dir, 'huge.txt'), '');
    truncateSync(join(s.dir, 'huge.txt'), 101 * 1024 * 1024);
    for (const path of ['.git/config', 'SECRETS/K.TXT', 'secrets/k.txt', 'API.KEY']) {
      const res = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path });
      assert.equal(res.error?.code, -32602, path);
    }
    const huge = await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'huge.txt' });
    assert.equal(huge.error?.code, -32602);
    assert.match(huge.error.message, /larger than 100 MiB/);
  } finally {
    await s.close();
  }
});

test('an intent token may not browse files', async () => {
  const s = await setup();
  try {
    const { ws } = await connect(s.gw.url, auth(INTENT_TOKEN));
    try {
      const res = await rpc(ws, '_acpcode/files/list', { projectId: s.project.id });
      assert.equal(res.error?.code, -32003);
      const read = await rpc(ws, '_acpcode/files/read', { projectId: s.project.id, path: 'a.txt' });
      assert.equal(read.error?.code, -32003);
    } finally {
      ws.close();
    }
  } finally {
    await s.close();
  }
});

test('browsing starts no agent and reads no project content into the audit log', async () => {
  const s = await setup();
  try {
    writeFileSync(join(s.dir, 'secret-words.txt'), 'SENTINEL-CONTENT-123');
    const before = s.gw.spawned();
    await rpc(s.ws, '_acpcode/files/list', { projectId: s.project.id });
    await rpc(s.ws, '_acpcode/files/read', { projectId: s.project.id, path: 'secret-words.txt' });
    await s.gw.settle();
    assert.equal(s.gw.spawned(), before, 'browsing starts no agent');
    const logged = JSON.stringify(s.gw.audit);
    assert.equal(logged.includes('SENTINEL-CONTENT-123'), false, 'no file content in the audit log');
    assert.equal(logged.includes(s.dir), false, 'no absolute path in the audit log');
    assert.equal(readFileSync(join(s.dir, 'secret-words.txt'), 'utf8'), 'SENTINEL-CONTENT-123');
  } finally {
    await s.close();
  }
});
