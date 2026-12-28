// Server health for the productivity area (productivity-area-plan, D-145). The gateway checks each
// server of its list with initialize and tools/list only: a live server is "ok", a server whose port
// is closed is "offline" with a fixed word, and no answer carries a URL. The fake server records every
// method it receives, and no tools/call ever reaches it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, sleep, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

function fakeMCP(methods) {
  return new Promise((resolveFake) => {
    const srv = createServer(async (req, res) => {
      let body = '';
      for await (const chunk of req) body += chunk;
      const msg = JSON.parse(body);
      if (msg.id === undefined) {
        res.writeHead(202).end();
        return;
      }
      methods.push(msg.method);
      let result;
      if (msg.method === 'initialize') {
        result = { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fake', version: '1' } };
      } else if (msg.method === 'tools/list') {
        result = { tools: [{ name: 'read_mail', description: 'reads', inputSchema: { type: 'object', properties: {} } }] };
      } else {
        res.writeHead(404).end();
        return;
      }
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
    });
    srv.listen(0, '127.0.0.1', () => resolveFake({ url: `http://127.0.0.1:${srv.address().port}/mcp`, close: () => new Promise((r) => srv.close(r)) }));
  });
}

// A URL on a port nothing listens on.
async function deadURL() {
  const srv = await fakeMCP([]);
  const url = srv.url;
  await srv.close();
  return url;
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

test('the health check marks a live server ok and a closed one offline, calls no tool, and leaks no URL', async () => {
  const methods = [];
  const live = await fakeMCP(methods);
  const deadUrl = await deadURL();
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const liveID = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: live.url, defaultEnabled: true }))).id;
    const deadID = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'calendar', transport: 'http', url: deadUrl, defaultEnabled: true }))).id;
    const { ws } = await connect(gw.url, auth());

    // The first read wakes the checks; poll until both servers have an answer.
    let list;
    const end = Date.now() + 10000;
    for (;;) {
      list = await rpc(ws, '_acpcode/mcp/rules/list', {});
      const states = Object.fromEntries(list.result.servers.map((s) => [s.id, s.state]));
      if (states[liveID] !== 'unknown' && states[deadID] !== 'unknown') break;
      assert.ok(Date.now() < end, `no health answer in time: ${JSON.stringify(list)}`);
      await sleep(100);
    }
    const byID = Object.fromEntries(list.result.servers.map((s) => [s.id, s]));
    assert.equal(byID[liveID].state, 'ok', JSON.stringify(byID[liveID]));
    assert.equal(byID[deadID].state, 'offline', JSON.stringify(byID[deadID]));
    assert.ok(byID[deadID].since, 'an offline server says since when');
    assert.equal(JSON.stringify(list).includes('127.0.0.1'), false, 'no URL in the answer');
    assert.equal(methods.includes('tools/call'), false, 'the check never calls a tool');
    assert.ok(methods.includes('initialize') && methods.includes('tools/list'), `methods seen: ${methods}`);
    ws.close();
  } finally {
    await gw.stop();
    await live.close();
  }
});
