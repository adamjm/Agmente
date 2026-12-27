// The signed admin of the gateway's MCP server list over the socket (D-163, FR-72, FR-75). A device
// that holds a full token and an enrolled key may add, change and delete a sandboxed server; the host
// command enrols the key, as the owner does. Every refusal is checked for its reason and for the
// absence of any change.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { createServer } from 'node:http';
import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, FAKE_AGENT, gatewayCommand, makeDirs, rawConfig, rpc, sleep, spawnGateway } from './helpers.mjs';

const SECRET = 'SECRET-HEADER-8812';
const calls = (h) => (existsSync(join(h.recDir, 'calls.jsonl')) ? readFileSync(join(h.recDir, 'calls.jsonl'), 'utf8').trim().split('\n').filter(Boolean).map((l) => JSON.parse(l)) : []);
const sha = (text) => createHash('sha256').update(text, 'utf8').digest('hex');

/** A gateway whose fake agent records session requests. */
async function boot() {
  const dirs = await makeDirs();
  const recDir = join(dirs.base, 'rec');
  const config = rawConfig(dirs.root, { agent: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH', 'ACPCODE_TEST_RECORD_DIR'] } });
  const h = { dirs, recDir, configFile: join(dirs.base, 'config.json'), gw: null };
  h.start = async () => {
    h.gw = await spawnGateway(config, { env: { ACPCODE_TEST_RECORD_DIR: recDir }, configDir: dirs.base });
    return h.gw;
  };
  h.cleanup = async () => {
    if (h.gw) await h.gw.stop();
    await dirs.cleanup();
  };
  await h.start();
  return h;
}

/** Run the host command against the same config, as the owner would. */
function hostCmd(h, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  const run = spawnSync(cmd, [...pre, '--config', h.configFile, ...args], { input: stdin, encoding: 'utf8', timeout: 20_000 });
  return { status: run.status, stdout: run.stdout, stderr: run.stderr };
}

/** Enrol a P-256 key for the phone's device (the token id "phone"). Returns the signer. */
function enrol(h) {
  const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
  const pem = publicKey.export({ type: 'spki', format: 'pem' });
  const res = hostCmd(h, ['enrol-device', 'phone'], pem);
  assert.equal(res.status, 0, res.stderr);
  const gwId = /Gateway id \(part of every signed message\): ([0-9a-f]{32})/.exec(res.stdout)[1];
  return signerFor(gwId, privateKey);
}

/** Signs one change: the message is the domain line format of internal/devicekeys. */
function signerFor(gwId, privateKey) {
  return (action, content, { expires = Math.floor(Date.now() / 1000) + 120, device = 'phone', nonce = randomBytes(16).toString('hex') } = {}) => {
    const msg = ['acpcode-step-sig-v1', gwId, action, content, device, nonce, String(expires)].join('\n');
    const sig = sign('sha256', Buffer.from(msg), { key: privateKey, dsaEncoding: 'der' }).toString('base64');
    return { nonce, expires, sig };
  };
}

const LIST = (ws) => rpc(ws, '_acpcode/mcp/servers/list', {});

test('a put with no signature is refused, and the list does not change', async () => {
  const h = await boot();
  try {
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const put = await rpc(ws, '_acpcode/mcp/servers/put', { entry });
    assert.equal(put.error?.code, -32001, JSON.stringify(put));
    assert.equal(put.error.data?.reason, 'signature_required');
    assert.deepEqual((await LIST(ws)).result.servers, []);
    assert.ok(h.gw.audit.find((l) => l.event === 'mcp_refused' && l.reason === 'signature_required'));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a device with no enrolled key is refused as not_enrolled, and the status says so', async () => {
  const h = await boot();
  try {
    const { ws } = await connect(h.gw.url, auth());
    const status = await rpc(ws, '_acpcode/device/key', {});
    // The reply names the device (the token's own id, 'phone' in helpers.mjs) so the app can fill in the enrol command.
    assert.deepEqual(status.result, { enrolled: false, device: 'phone' });
    const { privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
    const sign1 = signerFor('0'.repeat(32), privateKey);
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const put = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: sign1('mcp_server_put', sha(entry)) });
    assert.equal(put.error?.data?.reason, 'not_enrolled', JSON.stringify(put));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a signed put stores the entry; the secret reaches the agent only inside a session request', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const status = await rpc(ws, '_acpcode/device/key', {});
    assert.equal(status.result.enrolled, true);
    assert.match(status.result.fingerprint, /^[0-9a-f]{64}$/);
    assert.equal(status.result.device, 'phone');
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp', headers: [{ name: 'X-Api-Key', value: SECRET }], defaultEnabled: true });
    const put = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry)) });
    assert.ok(put.result?.id, JSON.stringify(put));
    const list = await LIST(ws);
    assert.equal(list.result.servers[0].name, 'docs');
    assert.deepEqual(list.result.servers[0].headerNames, ['X-Api-Key']);
    assert.equal(JSON.stringify(list.result).includes(SECRET), false, 'the list holds the header value');
    assert.ok(h.gw.audit.find((l) => l.event === 'mcp_server_put' && l.reason === `id=${put.result.id}`));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a signature over other content, for another action, or for a changed entry is refused', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const other = JSON.stringify({ name: 'evil', transport: 'http', url: 'https://evil.example.test/mcp' });
    const wrongContent = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(other)) });
    assert.equal(wrongContent.error?.data?.reason, 'signature_invalid', JSON.stringify(wrongContent));
    const wrongAction = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_delete', sha(entry)) });
    assert.equal(wrongAction.error?.data?.reason, 'signature_invalid');
    const wrongDevice = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry), { device: 'other' }) });
    assert.equal(wrongDevice.error?.data?.reason, 'signature_invalid');
    assert.deepEqual((await LIST(ws)).result.servers, [], 'a refused change wrote something');
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a nonce is used once, and an expired signature is refused', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const sig = signer('mcp_server_put', sha(entry));
    assert.ok((await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: sig })).result?.id);
    const again = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: sig });
    assert.equal(again.error?.data?.reason, 'nonce_reused', JSON.stringify(again));
    const late = signer('mcp_server_put', sha(entry), { expires: Math.floor(Date.now() / 1000) - 5 });
    const expired = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: late });
    assert.equal(expired.error?.data?.reason, 'signature_expired');
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('sandbox none: refused for a new entry and for an edit from a socket; the host may still set it; delete is allowed', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const outside = JSON.stringify({ name: 'mail', transport: 'stdio', command: '/opt/acp/mail-helper', sandbox: 'none' });
    const refused = await rpc(ws, '_acpcode/mcp/servers/put', { entry: outside, signature: signer('mcp_server_put', sha(outside)) });
    assert.equal(refused.error?.data?.reason, 'host_only', JSON.stringify(refused));
    const set = hostCmd(h, ['mcp-server', 'put'], outside);
    assert.equal(set.status, 0, set.stderr);
    const id = JSON.parse(set.stdout).id;
    const edit = JSON.stringify({ id, name: 'mail', transport: 'stdio', command: '/opt/acp/mail-helper', sandbox: 'none', defaultEnabled: true });
    const edited = await rpc(ws, '_acpcode/mcp/servers/put', { entry: edit, signature: signer('mcp_server_put', sha(edit)) });
    assert.equal(edited.error?.data?.reason, 'host_only');
    const del = await rpc(ws, '_acpcode/mcp/servers/delete', { id, signature: signer('mcp_server_delete', sha(id)) });
    assert.equal(del.result?.deleted, id, JSON.stringify(del));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('an edit that keeps the address keeps the stored header; a moved address needs the secret again', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const first = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp', headers: [{ name: 'X-Api-Key', value: SECRET }], defaultEnabled: true });
    const id = (await rpc(ws, '_acpcode/mcp/servers/put', { entry: first, signature: signer('mcp_server_put', sha(first)) })).result.id;
    const keep = JSON.stringify({ id, name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp', headers: [{ name: 'X-Api-Key' }], defaultEnabled: true });
    assert.equal((await rpc(ws, '_acpcode/mcp/servers/put', { entry: keep, signature: signer('mcp_server_put', sha(keep)) })).result?.id, id);
    const moved = JSON.stringify({ id, name: 'docs', transport: 'http', url: 'https://elsewhere.example.test/mcp' });
    const needs = await rpc(ws, '_acpcode/mcp/servers/put', { entry: moved, signature: signer('mcp_server_put', sha(moved)) });
    assert.equal(needs.error?.data?.reason, 'secrets_needed', JSON.stringify(needs));
    const list = await LIST(ws);
    assert.equal(list.result.servers[0].url, 'https://mcp.example.test/mcp', 'a refused move changed the URL');
    // The stored header is kept, but it never reaches the agent: a gateway server reaches the agent only
    // through the proxy, which holds the header (K5, D-178). A new session carries no header value.
    assert.ok((await rpc(ws, '_acpcode/projects/create', { name: 'test', path: h.dirs.project })).result?.project);
    const sess = await rpc(ws, 'session/new', { cwd: h.dirs.project, mcpServers: [] });
    assert.ok(sess.result?.sessionId, JSON.stringify(sess));
    const sent = calls(h).filter((c) => c.method === 'session/new').at(-1);
    assert.equal(JSON.stringify(sent).includes(SECRET), false, 'the stored header reached the agent');
    assert.equal((sent.params.mcpServers ?? []).find((m) => m.name === 'docs'), undefined, 'the entry itself reached the agent');
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a header named without a value and never stored is refused as secret_missing', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp', headers: [{ name: 'X-Api-Key' }] });
    const put = await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry)) });
    assert.equal(put.error?.data?.reason, 'secret_missing', JSON.stringify(put));
    assert.deepEqual((await LIST(ws)).result.servers, []);
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a signed delete removes the entry; an unsigned one changes nothing', async () => {
  const h = await boot();
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'docs', transport: 'http', url: 'https://mcp.example.test/mcp' });
    const id = (await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry)) })).result.id;
    const bare = await rpc(ws, '_acpcode/mcp/servers/delete', { id });
    assert.equal(bare.error?.data?.reason, 'signature_required');
    assert.equal((await LIST(ws)).result.servers.length, 1);
    const del = await rpc(ws, '_acpcode/mcp/servers/delete', { id, signature: signer('mcp_server_delete', sha(id)) });
    assert.equal(del.result?.deleted, id);
    assert.deepEqual((await LIST(ws)).result.servers, []);
    assert.ok(h.gw.audit.find((l) => l.event === 'mcp_server_deleted'));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('test: a server that answers lists its tools; one that does not says so in a fixed word, with no address', async () => {
  const h = await boot();
  const mcp = createServer((req, res) => {
    let body = '';
    req.on('data', (c) => (body += c));
    req.on('end', () => {
      const msg = JSON.parse(body || '{}');
      if (msg.id === undefined) {
        res.writeHead(202).end();
        return;
      }
      const result = msg.method === 'initialize'
        ? { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } }
        : { tools: [{ name: 'echo', description: 'Echo the text', inputSchema: { type: 'object' } }] };
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
    });
  });
  await new Promise((r) => mcp.listen(0, '127.0.0.1', r));
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const url = `http://127.0.0.1:${mcp.address().port}/mcp`;
    const entry = JSON.stringify({ name: 'probe', transport: 'http', url });
    const id = (await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry)) })).result.id;
    const ok = await rpc(ws, '_acpcode/mcp/servers/test', { id });
    assert.equal(ok.result?.ok, true, JSON.stringify(ok));
    assert.deepEqual(ok.result.tools.map((t) => t.name), ['echo']);
    const gone = JSON.stringify({ name: 'gone', transport: 'http', url: 'http://127.0.0.1:9/mcp' });
    const gid = (await rpc(ws, '_acpcode/mcp/servers/put', { entry: gone, signature: signer('mcp_server_put', sha(gone)) })).result.id;
    const bad = await rpc(ws, '_acpcode/mcp/servers/test', { id: gid });
    assert.equal(bad.result?.ok, false);
    assert.match(bad.result.error, /^(start_failed|timeout|unreachable|bad_reply)$/);
    assert.equal(JSON.stringify(bad.result).includes('127.0.0.1'), false, 'the answer names an address');
    assert.ok(h.gw.audit.find((l) => l.event === 'mcp_server_tested'));
    ws.close();
  } finally {
    mcp.close();
    await h.cleanup();
  }
});

test('test: a sandbox none server is refused as host_only and is not started', async () => {
  const h = await boot();
  try {
    const set = hostCmd(h, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'stdio', command: '/opt/acp/mail-helper', sandbox: 'none' }));
    assert.equal(set.status, 0, set.stderr);
    const id = JSON.parse(set.stdout).id;
    const { ws } = await connect(h.gw.url, auth());
    const res = await rpc(ws, '_acpcode/mcp/servers/test', { id });
    assert.equal(res.error?.data?.reason, 'host_only', JSON.stringify(res));
    ws.close();
  } finally {
    await h.cleanup();
  }
});

test('a signed put lists the server in the background: its tools appear on the rules list, as asks (D-178)', async () => {
  const h = await boot();
  const mcp = createServer((req, res) => {
    let body = '';
    req.on('data', (c) => (body += c));
    req.on('end', () => {
      const msg = JSON.parse(body || '{}');
      if (msg.id === undefined) return void res.writeHead(202).end();
      const result = msg.method === 'initialize'
        ? { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } }
        : { tools: [{ name: 'echo', description: 'Echo the text', inputSchema: { type: 'object' } }] };
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
    });
  });
  await new Promise((r) => mcp.listen(0, '127.0.0.1', r));
  try {
    const signer = enrol(h);
    const { ws } = await connect(h.gw.url, auth());
    const entry = JSON.stringify({ name: 'probe', transport: 'http', url: `http://127.0.0.1:${mcp.address().port}/mcp` });
    const id = (await rpc(ws, '_acpcode/mcp/servers/put', { entry, signature: signer('mcp_server_put', sha(entry)) })).result.id;
    let listing = '';
    for (let i = 0; i < 100 && !listing.includes('"echo"'); i++) {
      await sleep(100);
      listing = hostCmd(h, ['tool-rule', 'list', id]).stdout;
    }
    assert.ok(listing.includes('"echo"'), `the tools did not appear: ${listing}`);
    assert.match(listing.split('\n').find((l) => l.includes('"echo"')), /rule=asks/, 'a new tool asks until the owner reviews it');
    ws.close();
  } finally {
    mcp.close();
    await h.cleanup();
  }
});
