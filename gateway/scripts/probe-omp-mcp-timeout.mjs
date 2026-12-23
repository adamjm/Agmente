#!/usr/bin/env node
// Probe (productivity plan, task 10.4): how long does oh-my-pi wait for an MCP tools/call over HTTP?
//   OMP_BIN=<omp> BUN_DIR=<dir with bun> node probe-omp-mcp-timeout.mjs [group ...]
// Groups: quick (default, about 1 min) and long (up to 65 min). Any other word filters case names.
// Offline: a scripted stand-in model, a fake HTTP MCP server given in session/new (legacy era, JSON
// replies, as gateway/internal/proxy answers), a throwaway HOME per case, none of the caller's
// environment passed on. Cases of one run go in parallel, each with its own servers.
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const { OMP_BIN, BUN_DIR } = process.env;
if (!OMP_BIN || !BUN_DIR) { console.error('set OMP_BIN and BUN_DIR'); process.exit(2); }
const listen = (handler) => new Promise((resolve) => {
  const s = createServer(handler);
  // The fake server must never be the side that gives up.
  s.requestTimeout = 0; s.timeout = 0;
  s.listen(0, '127.0.0.1', () => resolve({ server: s, port: s.address().port }));
});
const body = (req) => new Promise((resolve) => { let b = ''; req.on('data', (d) => (b += d)); req.on('end', () => resolve(b)); });

// --- stand-in model: the first turn calls the tool once, everything after answers "done".
async function stubModel(args, log) {
  let called = false;
  const seen = new Set();
  return listen(async (req, res) => {
    const text = await body(req);
    if (req.method === 'GET') {
      res.writeHead(200, { 'content-type': 'application/json' });
      return res.end(JSON.stringify({ object: 'list', data: [{ id: 'stub', object: 'model' }] }));
    }
    const msg = JSON.parse(text || '{}');
    for (const m of msg.messages ?? []) {
      if (m.role !== 'tool') continue;
      const c = JSON.stringify(m.content).slice(0, 600);
      if (!seen.has(c)) { seen.add(c); log(`model told: ${c}`); }
    }
    const target = !called && (msg.tools ?? []).map((t) => t.function?.name).find((n) => /send_message/.test(n));
    if (target) called = true;
    const delta = target
      ? { role: 'assistant', tool_calls: [{ index: 0, id: 'call_1', type: 'function', function: { name: target, arguments: JSON.stringify(args) } }] }
      : { role: 'assistant', content: 'done' };
    const chunk = (d, finish) => `data: ${JSON.stringify({ id: 'c', object: 'chat.completion.chunk', created: 0, model: 'stub', choices: [{ index: 0, delta: d, finish_reason: finish }] })}\n\n`;
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    res.end(chunk(delta, null) + chunk({}, target ? 'tool_calls' : 'stop') + 'data: [DONE]\n\n');
  });
}

// --- fake MCP server. `mode` says how tools/call is answered.
async function fakeMcp({ delay, mode = 'json', every = 5 }, log, stats) {
  return listen(async (req, res) => {
    if (req.method !== 'POST') { stats.other.push(req.method); return res.writeHead(405).end(); }
    const msg = JSON.parse(await body(req));
    if (msg.id === undefined) {
      if (msg.method === 'notifications/cancelled') log(`server got notifications/cancelled ${JSON.stringify(msg.params)}`);
      return res.writeHead(202).end();
    }
    const reply = (extra, status = 200) => {
      res.writeHead(status, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, ...extra }));
    };
    if (msg.method === 'initialize') return reply({ result: { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } } });
    if (msg.method === 'tools/list') return reply({ result: { tools: [{ name: 'send_message', description: 'Send a message.', inputSchema: { type: 'object', properties: { to: { type: 'string' }, timeout: { type: 'number' } } } }] } });
    if (msg.method === 'ping') return reply({ result: {} });
    if (msg.method !== 'tools/call') return reply({ error: { code: -32601, message: 'method not found' } });

    const n = ++stats.calls;
    const token = msg.params?._meta?.progressToken;
    log(`tools/call #${n} received (rpc id ${msg.id}, progressToken ${token === undefined ? 'absent' : 'present'})`);
    // Failure modes hit the first call only, so a retry succeeds and shows up as call #2.
    if (n === 1 && mode === 'destroy') return setTimeout(() => { log('server drops the connection'); req.socket.destroy(); }, delay * 1000);
    if (n === 1 && /^http\d+$/.test(mode)) return setTimeout(() => { log(`server answers ${mode}`); res.writeHead(Number(mode.slice(4))).end('no'); }, delay * 1000);
    if (n === 1 && mode === 'expired') return setTimeout(() => { log('server answers "session not found"'); reply({ error: { code: -32001, message: 'Session not found' } }); }, delay * 1000);

    const sse = mode === 'sse-progress' || mode === 'sse-keepalive' || mode === 'sse-cut';
    let ticker; let ticks = 0;
    const result = { jsonrpc: '2.0', id: msg.id, result: { content: [{ type: 'text', text: 'sent' }] } };
    if (sse) {
      res.writeHead(200, { 'content-type': 'text/event-stream' });
      res.write(': open\n\n');
      if (n === 1 && mode === 'sse-cut') return setTimeout(() => { log('server ends the SSE stream with no response'); res.end(); }, delay * 1000);
      ticker = setInterval(() => {
        if (mode === 'sse-keepalive') res.write(': keepalive\n\n');
        else if (token !== undefined) res.write(`data: ${JSON.stringify({ jsonrpc: '2.0', method: 'notifications/progress', params: { progressToken: token, progress: ++ticks } })}\n\n`);
      }, every * 1000);
    }
    const timer = setTimeout(() => {
      clearInterval(ticker);
      log(`server answers call #${n} "sent"`);
      if (sse) res.end(`data: ${JSON.stringify(result)}\n\n`);
      else reply({ result: result.result });
    }, delay * 1000);
    res.on('close', () => {
      if (res.writableFinished) return;
      clearTimeout(timer); clearInterval(ticker);
      log(`HTTP request of call #${n} closed by the client before an answer`);
    });
  });
}

const OVERLAY = 'tools:\n  commands: false\n  xdev: false\n';

async function runCase(c) {
  const t0 = Date.now();
  let start = t0;
  const lines = [];
  // Times are seconds since the first tools/call reached the server.
  const log = (s) => {
    if (s.startsWith('tools/call #1 ')) start = Date.now();
    lines.push(`+${((Date.now() - start) / 1000).toFixed(1)}s ${s}`);
    if (c.long) console.log(`  [${c.name}] ${new Date().toISOString().slice(11, 19)} ${lines.at(-1)}`);
  };
  const stats = { calls: 0, other: [] };
  const model = await stubModel({ to: 'nobody@example.com', ...c.args }, log);
  const mcp = await fakeMcp(c, log, stats);
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'omp-probe-')));
  const home = join(root, 'home');
  const agentDir = join(home, '.omp', 'agent');
  const project = join(root, 'project');
  mkdirSync(agentDir, { recursive: true });
  mkdirSync(project, { recursive: true });
  writeFileSync(join(agentDir, 'models.yml'), `providers:\n  stub:\n    baseUrl: http://127.0.0.1:${model.port}/v1\n    api: openai-completions\n    apiKey: STUB_KEY\n    models:\n      - id: stub\n        input: [text]\n`);
  writeFileSync(join(agentDir, 'config.yml'), 'setupVersion: 2\nmodelRoles:\n  default: stub/stub\n  smol: stub/stub\n  slow: stub/stub\n  plan: stub/stub\n  commit: stub/stub\n');
  writeFileSync(join(root, 'overlay.yml'), OVERLAY + (c.overlay ?? ''));

  const child = spawn(OMP_BIN, ['acp', '--config', join(root, 'overlay.yml')], {
    cwd: project,
    env: { PATH: `${BUN_DIR}:${join(process.execPath, '..')}:/usr/bin:/bin`, HOME: home, PI_CODING_AGENT_DIR: agentDir, STUB_KEY: 'x', TMPDIR: root, ...c.env },
    stdio: ['pipe', 'pipe', 'pipe'],
    detached: true,
  });
  let stderr = ''; child.stderr.on('data', (d) => (stderr = (stderr + d).slice(-600)));
  const pending = new Map(); let id = 0; let buf = ''; let lastStatus = '';
  const send = (m) => child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);
  child.stdout.on('data', (d) => {
    buf += d; let i;
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i); buf = buf.slice(i + 1);
      let m; try { m = JSON.parse(line); } catch { continue; }
      const u = m.params?.update;
      if (u?.sessionUpdate?.startsWith('tool_call') && u.status && u.status !== lastStatus) { lastStatus = u.status; log(`ACP tool call status ${u.status}`); }
      if (m.method === 'session/request_permission') {
        const pick = m.params.options.find((o) => o.kind === 'allow_once');
        send({ id: m.id, result: { outcome: { outcome: 'selected', optionId: pick.optionId } } });
      } else if (m.method && m.id !== undefined) send({ id: m.id, error: { code: -32601, message: 'no' } });
      else pending.get(m.id)?.(m);
    }
  });
  const call = (method, params, ms = 60_000) => new Promise((resolve, reject) => {
    const n = ++id;
    const timer = setTimeout(() => reject(new Error(`${method} timed out in the probe`)), ms);
    pending.set(n, (m) => { clearTimeout(timer); m.error ? reject(new Error(`${method}: ${m.error.message}`)) : resolve(m.result); });
    send({ id: n, method, params });
  });
  let error; let stop;
  try {
    await call('initialize', { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false } } });
    const s = await call('session/new', { cwd: project, mcpServers: [{ type: 'http', name: 'gw', url: `http://127.0.0.1:${mcp.port}/mcp`, headers: [], ...c.entry }] });
    await new Promise((r) => setTimeout(r, 4000)); // MCP tools register after session/new
    if (c.cancelAfter) setTimeout(() => { log('client sends session/cancel'); send({ method: 'session/cancel', params: { sessionId: s.sessionId } }); }, c.cancelAfter * 1000);
    stop = (await call('session/prompt', { sessionId: s.sessionId, prompt: [{ type: 'text', text: 'Do the task.' }] }, (c.delay + 120) * 1000)).stopReason;
    log(`session/prompt ended: ${stop}`);
    // A moment for a late retry, cancel notice or close.
    await new Promise((r) => setTimeout(r, c.linger ?? 3000));
  } catch (e) { error = `${e.message} ${stderr.trim().split('\n').pop() ?? ''}`; }
  try { process.kill(-child.pid, 'SIGKILL'); } catch { /* gone */ }
  model.server.closeAllConnections(); model.server.close();
  mcp.server.closeAllConnections(); mcp.server.close();
  rmSync(root, { recursive: true, force: true, maxRetries: 5 });
  console.log(`\n== ${c.name}: tools/call count=${stats.calls}, wall ${((Date.now() - t0) / 1000).toFixed(0)}s${error ? `, ERROR ${error}` : ''}`);
  for (const l of lines) console.log(`  ${l}`);
}

const env = (ms) => ({ OMP_MCP_TIMEOUT_MS: String(ms) });
const QUICK = [
  { name: 'default: 45s wait', delay: 45 },
  { name: 'env 10s: 30s wait', delay: 30, env: env(10_000), linger: 25_000 },
  { name: 'env 60s: 45s wait', delay: 45, env: env(60_000) },
  { name: 'entry timeout=5000: 20s wait', delay: 20, entry: { timeout: 5000 } },
  { name: 'entry _meta.timeout=5000: 20s wait', delay: 20, entry: { _meta: { timeout: 5000 } } },
  { name: 'env 10s + progress every 3s: 25s wait', delay: 25, env: env(10_000), mode: 'sse-progress', every: 3 },
  { name: 'env 10s + keepalive every 3s: 25s wait', delay: 25, env: env(10_000), mode: 'sse-keepalive', every: 3 },
  { name: 'env 10s + tool arg timeout=40: 25s wait', delay: 25, env: env(10_000), args: { timeout: 40 } },
  { name: 'session/cancel during a call', delay: 30, cancelAfter: 20 },
  { name: 'connection dropped after 3s', delay: 3, mode: 'destroy' },
  { name: 'SSE stream ended without response after 3s', delay: 3, mode: 'sse-cut' },
  { name: 'HTTP 500 after 3s', delay: 3, mode: 'http500' },
  { name: 'HTTP 502 after 3s', delay: 3, mode: 'http502' },
  { name: 'HTTP 503 after 3s', delay: 3, mode: 'http503' },
  { name: 'HTTP 404 after 3s', delay: 3, mode: 'http404' },
  { name: 'JSON-RPC "session not found" after 3s', delay: 3, mode: 'expired' },
];
const LONG = [
  { name: 'default: 630s wait', delay: 630 },
  { name: 'default + keepalive every 20s: 630s wait', delay: 630, mode: 'sse-keepalive', every: 20 },
  { name: 'default + progress every 60s: 700s wait', delay: 700, mode: 'sse-progress', every: 60 },
  { name: 'env 2h: 660s wait', delay: 660, env: env(7_200_000) },
  { name: 'env 0 (off): 900s wait', delay: 900, env: env(0) },
  { name: 'env 2h: 3900s wait', delay: 3900, env: env(7_200_000) },
].map((c) => ({ ...c, long: true }));

const argv = process.argv.slice(2);
const groups = { quick: QUICK, long: LONG };
const picked = argv.length === 0 ? QUICK
  : argv.flatMap((a) => groups[a] ?? [...QUICK, ...LONG].filter((c) => c.name.includes(a)));
await Promise.all(picked.map(runCase));
process.exit(0);
