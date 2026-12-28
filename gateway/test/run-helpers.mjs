// Shared set-up for the routine run wire tests of the productivity workspace (queue, plan). A fake
// mail server answers read_mail with one task; the routine's agent.md holds the fake agent's [slow]
// directive, so the run's turn stays open while the test calls the proxy with the token the agent got.
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, sleep, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

export const SLOW = '[chunks:40][slow:100]';

export async function fakeMCP() {
  const calls = [];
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
      const tool = (name) => ({ name, description: `${name} does a thing`, inputSchema: { type: 'object', properties: {} } });
      result = { tools: ['read_mail', 'send_mail', 'archive_mail', 'label_mail'].map(tool) };
    } else if (msg.method === 'tools/call') {
      calls.push(msg.params?.name);
      result =
        msg.params?.name === 'read_mail'
          ? { content: [], structuredContent: { tasks: [{ id: 'm-1', title: 'Reply to Priya' }] } }
          : { content: [{ type: 'text', text: 'ok' }] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, calls, close: () => new Promise((r) => srv.close(r)) };
}

export function admin(gw, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (code) => (code ? reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`)) : resolve(stdout)));
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

export const proxyCall = (url, token, method, params) =>
  fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', accept: 'application/json, text/event-stream', authorization: `Bearer ${token}` },
    body: JSON.stringify({ jsonrpc: '2.0', id: Math.floor(Math.random() * 1e9), method, params }),
  });

/** Starts a gateway with the workspace, a fake mail server and its rules and mapping. */
export async function setupRun() {
  const mcp = await fakeMCP();
  const record = await mkdtemp(join(tmpdir(), 'acpcode-queue-rec-'));
  const gw = await startGateway({}, { configFn: productivityConfig, env: { ACPCODE_TEST_RECORD_DIR: record } });
  const server = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true }))).id;
  await admin(gw, ['mcp-server', 'sync', server]);
  const listing = await admin(gw, ['tool-rule', 'list', server]);
  const rule = (tool, value, cls) => {
    const hash = listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
    return admin(gw, ['tool-rule', 'set', server, tool, '--rule', value, '--class', cls, ...(value === 'runs' ? ['--reversible', 'yes'] : []), '--reviewed', hash]);
  };
  await rule('read_mail', 'runs', 'read');
  await rule('send_mail', 'asks', 'send');
  await rule('archive_mail', 'runs', 'change');
  await admin(gw, ['mcp-server', 'mapping', 'put', server],
    JSON.stringify({ tasks: { tool: 'read_mail', list: 'tasks', fields: { id: 'id', title: 'title' } } }));
  const { ws } = await connect(gw.url, auth());
  ws.setMaxListeners(50); // every call adds one close listener
  const stop = async () => {
    ws.close();
    await gw.stop();
    await mcp.close();
    await rm(record, { recursive: true, force: true });
  };
  return { gw, mcp, ws, record, server, stop };
}

/** The session/new params the agent received last, for a test that started a session. */
export async function lastSessionNew(record) {
  for (let i = 0; i < 100; i++) {
    try {
      return JSON.parse(await readFile(join(record, 'new.json'), 'utf8'));
    } catch (err) {
      if (err.code !== 'ENOENT' && !(err instanceof SyntaxError)) throw err;
      await sleep(50);
    }
  }
  throw new Error('no session was made');
}
