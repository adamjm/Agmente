// The `_acpcode/productivity/changed {what}` notice (productivity-area-plan, section 6). A full-scope
// socket that read the rules is told once when a rule is saved, with no content in it. A socket that
// read nothing is told nothing. The notice is sent through the socket's queue, never waited for.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, sleep, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const CHANGED = '_acpcode/productivity/changed';

async function fakeMCP() {
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const msg = JSON.parse(body);
    if (msg.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let result;
    if (msg.method === 'initialize') {
      result = { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fake-mail', version: '1' } };
    } else if (msg.method === 'tools/list') {
      result = { tools: [{ name: 'read_mail', description: 'reads', inputSchema: { type: 'object', properties: {} } }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, close: () => new Promise((r) => srv.close(r)) };
}

function admin(gw, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (code) => (code !== 0 ? reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`)) : resolve(stdout)));
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

// Collects the notices a socket receives.
function collect(ws) {
  const notes = [];
  ws.on('message', (data) => {
    const msg = JSON.parse(data.toString());
    if (msg.method === CHANGED) notes.push(msg);
  });
  return notes;
}

async function waitFor(check, ms = 3000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (check()) return true;
    await sleep(20);
  }
  return false;
}

test('a full-scope socket that read the rules is told once when a rule is saved, with no content', async () => {
  const mcp = await fakeMCP();
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
    await admin(gw, ['mcp-server', 'sync', id]);
    const { ws: reader } = await connect(gw.url, auth());
    const { ws: idle } = await connect(gw.url, auth());
    const readerNotes = collect(reader);
    const idleNotes = collect(idle);

    // Reading the rules is what makes this socket one of those told.
    // The first read also wakes the health check, and the server's first state is a change too.
    const list = await rpc(reader, '_acpcode/mcp/rules/list', {});
    assert.equal(list.error, undefined, JSON.stringify(list));
    assert.equal(await waitFor(() => readerNotes.length >= 1, 10000), true, 'the reader is told the server state');
    assert.deepEqual(readerNotes[0].params, { what: 'rules' });
    // Reading again, as the app does on a notice, gives no further notice.
    await rpc(reader, '_acpcode/mcp/rules/list', {});
    await sleep(700);
    assert.equal(readerNotes.length, 1, 'a read after a notice must not give another');
    readerNotes.length = 0;
    const got = await rpc(reader, '_acpcode/mcp/rules/get', { serverId: id });
    const hash = got.result.tools.find((t) => t.name === 'read_mail').schemaHash;
    const set = await rpc(reader, '_acpcode/mcp/rules/set', {
      serverId: id, revision: 0, tools: [{ name: 'read_mail', choice: 'allow', because: 'reads', reviewedHash: hash }],
    });
    assert.equal(set.error, undefined, JSON.stringify(set));

    assert.equal(await waitFor(() => readerNotes.length >= 1), true, 'the reader is told of the change');
    assert.deepEqual(readerNotes[0].params, { what: 'rules' }, 'the notice holds the kind and nothing else');
    assert.equal(readerNotes.length, 1, 'one change gives one notice');
    await sleep(700);
    assert.equal(idleNotes.length, 0, 'a socket that read no productivity state is not told');
    reader.close();
    idle.close();
  } finally {
    await gw.stop();
    await mcp.close();
  }
});

test('without the productivity block nothing is sent on the notice method', async () => {
  const gw = await startGateway({});
  try {
    const { ws } = await connect(gw.url, auth());
    const notes = collect(ws);
    await rpc(ws, '_acpcode/mcp/rules/list', {});
    await sleep(100);
    assert.equal(notes.length, 0);
    ws.close();
  } finally {
    await gw.stop();
  }
});
