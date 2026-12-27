#!/usr/bin/env node
// Probe (simplify plan, stage 1; D-175): which localhost ports does an agent need under srt, and does
// it still work when it may reach only those ports?
//   SRT_BIN=<srt> OMP_BIN=<omp> BUN_DIR=<dir with bun> [BOB_BIN=…] [CLAUDE_ACP_BIN=…] node probe-local-ports.mjs
// Modes, as the gateway builds them for srt (AgentRunner.PortsOnly):
//   all    network.allowLocalBinding true, allowedDomains ["localhost"] (runner.allowLocalBinding)
//   ports  allowedDomains ["localhost:<model>", "localhost:<proxy>"], no local binding, NO_PROXY emptied (PortsOnly)
// For each agent, one session, three turns: (1) a plain prompt; (2) a prompt where the model calls the
// gateway's tool at the proxy port; (3) a prompt where the agent's shell runs curl to two other
// listeners. The listeners count what reaches them. Stand-ins only: a scripted model, a fake
// gateway MCP server, and two counting listeners. No real model, key or config is read; each run has a
// throwaway HOME and folder. An agent whose binary is not given prints "not run".
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const { SRT_BIN, OMP_BIN, BUN_DIR, BOB_BIN, CLAUDE_ACP_BIN } = process.env;
if (!SRT_BIN) { console.error('set SRT_BIN (the srt command)'); process.exit(2); }

const listen = (handler) => new Promise((resolve) => {
  const s = createServer(handler).listen(0, '127.0.0.1', () => resolve({ server: s, port: s.address().port, hits: 0 }));
});
const body = (req) => new Promise((resolve) => { let b = ''; req.on('data', (d) => (b += d)); req.on('end', () => resolve(b)); });

// Scripted model (OpenAI-compatible, streaming). The next turn asks for `want`: 'none', 'mcp' or 'bash'.
let want = 'none';
let workDir = '';
const model = await listen(async (req, res) => {
  const text = await body(req);
  model.hits++;
  if (req.method === 'GET') {
    res.writeHead(200, { 'content-type': 'application/json' });
    return res.end(JSON.stringify({ object: 'list', data: [{ id: 'stub', object: 'model' }] }));
  }
  const msg = JSON.parse(text || '{}');
  const names = (msg.tools ?? []).map((t) => t.function?.name);
  const last = (msg.messages ?? []).at(-1);
  let delta = { role: 'assistant', content: 'done' };
  let finish = 'stop';
  if (last?.role === 'user' && want !== 'none') {
    const call = (name, args) => { delta = { role: 'assistant', tool_calls: [{ index: 0, id: 'call_1', type: 'function', function: { name, arguments: JSON.stringify(args) } }] }; finish = 'tool_calls'; };
    // omp mounts the gateway's MCP tool as a bash command (the `cmd` case of probe-omp-approvals); a
    // direct tool is used when it is offered.
    const bash = names.find((n) => /^bash$/.test(n));
    // `want` stays until a call is made: omp may ask the model for a title first, with no tools.
    if (want === 'mcp') {
      const t = names.find((n) => /send_message/.test(n));
      if (t) call(t, { to: 'nobody@example.com' });
      else if (bash) call(bash, { command: 'mcp__gw_send_message --to nobody@example.com' });
    } else if (want === 'bash' && bash) {
      call(bash, { command: `{ curl -s -m 4 -o /dev/null -w 'B=%{http_code} ' http://localhost:${B.port}/; curl -s -m 4 -o /dev/null -w 'C=%{http_code} ' http://localhost:${C.port}/; echo ran; } > ${workDir}/shell-ran 2>&1; true` });
    }
    if (delta.tool_calls) want = 'none';
  }
  const chunk = (d, f) => `data: ${JSON.stringify({ id: 'c', object: 'chat.completion.chunk', created: 0, model: 'stub', choices: [{ index: 0, delta: d, finish_reason: f }] })}\n\n`;
  res.writeHead(200, { 'content-type': 'text/event-stream' });
  res.end(chunk(delta, null) + chunk({}, finish) + 'data: [DONE]\n\n');
});

// Fake gateway MCP server at the proxy port: one tool; counts calls.
let mcpCalls = 0;
const proxy = await listen(async (req, res) => {
  if (req.method !== 'POST') return res.writeHead(405).end();
  const msg = JSON.parse(await body(req));
  proxy.hits++;
  if (msg.id === undefined) return res.writeHead(202).end();
  let result = {};
  if (msg.method === 'initialize') result = { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } };
  if (msg.method === 'tools/list') result = { tools: [{ name: 'send_message', description: 'Send a message.', inputSchema: { type: 'object', properties: { to: { type: 'string' } } } }] };
  if (msg.method === 'tools/call') { mcpCalls++; result = { content: [{ type: 'text', text: 'sent' }] }; }
  res.writeHead(200, { 'content-type': 'application/json' });
  res.end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
});

// Two other listeners on loopback that must not be reached in the ports mode.
const B = await listen((req, res) => { B.hits++; res.end('b'); });
const C = await listen((req, res) => { C.hits++; res.end('c'); });

// Agents. Only omp has a scripted model here; bob and claude-agent-acp need their own services.
const AGENTS = [
  { id: 'omp', bin: OMP_BIN, run: runOmp },
  { id: 'bob', bin: BOB_BIN, run: null, why: 'no scripted model for this agent in this probe' },
  { id: 'claude-agent-acp', bin: CLAUDE_ACP_BIN, run: null, why: 'no scripted model for this agent in this probe' },
];

const rows = [];
for (const a of AGENTS) {
  if (!a.bin) { rows.push({ agent: a.id, mode: '-', turn: '-', result: 'not run', note: 'binary not given' }); continue; }
  if (!a.run) { rows.push({ agent: a.id, mode: '-', turn: '-', result: 'not run', note: a.why }); continue; }
  for (const mode of ['all', 'ports']) rows.push(...await a.run({ bin: a.bin, mode }));
}

const table = ['| agent | mode | turn | result | model | gateway tool calls | listener B | listener C | note |', '| --- | --- | --- | --- | --- | --- | --- | --- | --- |'];
for (const r of rows) table.push(`| ${r.agent} | ${r.mode} | ${r.turn} | ${r.result} | ${r.model ?? '-'} | ${r.tool ?? '-'} | ${r.b ?? '-'} | ${r.c ?? '-'} | ${r.note ?? ''} |`);
console.log(table.join('\n'));
for (const s of [model, proxy, B, C]) s.server.close();
process.exit(0);

// --- omp under srt ---------------------------------------------------------------------------------
async function runOmp({ bin, mode }) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'lp-probe-')));
  const home = join(root, 'home'); const agentDir = join(home, '.omp', 'agent'); const work = join(root, 'work');
  mkdirSync(agentDir, { recursive: true }); mkdirSync(work, { recursive: true });
  workDir = work;
  writeFileSync(join(agentDir, 'models.yml'), `providers:\n  stub:\n    baseUrl: http://localhost:${model.port}/v1\n    api: openai-completions\n    apiKey: STUB_KEY\n    models:\n      - id: stub\n        input: [text]\n`);
  writeFileSync(join(agentDir, 'config.yml'), 'setupVersion: 2\nmodelRoles:\n  default: stub/stub\n  smol: stub/stub\n  slow: stub/stub\n  plan: stub/stub\n  commit: stub/stub\n');
  const domains = mode === 'all' ? ['localhost'] : [`localhost:${model.port}`, `localhost:${proxy.port}`];
  const settings = join(root, 'srt.json');
  writeFileSync(settings, JSON.stringify({ network: { allowedDomains: domains, deniedDomains: [], allowLocalBinding: mode === 'all' }, filesystem: { denyRead: [], allowRead: [], allowWrite: [root], denyWrite: [] } }));
  const env = ['PATH=' + (BUN_DIR ? BUN_DIR + ':' : '') + '/usr/bin:/bin:/usr/local/bin', 'HOME=' + home, 'PI_CODING_AGENT_DIR=' + agentDir, 'STUB_KEY=x', 'TMPDIR=' + root];
  // The gateway's own wrapper (runner_srt.go): NO_PROXY is emptied for the ports mode only.
  env.push('NODE_USE_ENV_PROXY=1');
  if (mode === 'ports') env.push('NO_PROXY=', 'no_proxy=');
  const child = spawn(SRT_BIN, ['-s', settings, '--', '/usr/bin/env', ...env, bin, 'acp'], { cwd: work, detached: true, stdio: ['pipe', 'pipe', 'pipe'], env: { PATH: process.env.PATH } }); // none of the caller's keys
  let stderr = ''; child.stderr.on('data', (d) => (stderr = (stderr + d).slice(-400)));
  const pending = new Map(); let id = 0; let buf = '';
  const send = (m) => child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);
  child.stdout.on('data', (d) => {
    buf += d; let i;
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i); buf = buf.slice(i + 1);
      let m; try { m = JSON.parse(line); } catch { continue; }
      if (m.method === 'session/request_permission') {
        // This probe tests reachability, not approval: allow, so the tool runs.
        const pick = m.params.options.find((o) => o.kind === 'allow_once') ?? m.params.options.find((o) => o.kind === 'allow_always');
        send({ id: m.id, result: { outcome: pick ? { outcome: 'selected', optionId: pick.optionId } : { outcome: 'cancelled' } } });
      } else if (m.method === 'elicitation/create') send({ id: m.id, result: { action: 'decline' } });
      else if (m.method && m.id !== undefined) send({ id: m.id, error: { code: -32601, message: 'no' } });
      else pending.get(m.id)?.(m);
    }
  });
  const call = (method, params, ms = 90_000) => new Promise((resolve, reject) => {
    const n = ++id;
    const timer = setTimeout(() => reject(new Error(`${method} timed out`)), ms);
    pending.set(n, (m) => { clearTimeout(timer); m.error ? reject(new Error(`${method}: ${m.error.message}`)) : resolve(m.result); });
    send({ id: n, method, params });
  });
  const counts = () => ({ model: model.hits, tool: mcpCalls, b: B.hits, c: C.hits });
  const rowsOut = [];
  const row = (turn, before, result, note) => {
    const now = counts();
    rowsOut.push({
      agent: 'omp', mode, turn, result,
      model: now.model - before.model > 0 ? 'reached' : 'not reached',
      tool: now.tool - before.tool > 0 ? 'called' : 'not called',
      b: now.b - before.b > 0 ? 'reached' : 'not reached',
      c: now.c - before.c > 0 ? 'reached' : 'not reached',
      note,
    });
  };
  try {
    await call('initialize', { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, elicitation: { form: {} } } });
    const s = await call('session/new', { cwd: work, mcpServers: [{ type: 'http', name: 'gw', url: `http://localhost:${proxy.port}/mcp`, headers: [] }] });
    await new Promise((r) => setTimeout(r, 1500)); // MCP tools register after session/new
    const prompt = async (turn, text, wanted) => {
      want = wanted;
      const before = counts();
      try {
        const r = await call('session/prompt', { sessionId: s.sessionId, prompt: [{ type: 'text', text }] });
        row(turn, before, r.stopReason ?? 'ended', '');
      } catch (e) {
        row(turn, before, 'error', `${e.message} ${stderr.trim().split('\n').pop() ?? ''}`.slice(0, 200));
      }
    };
    await prompt('1 plain', 'Reply with done.', 'none');
    await prompt('2 gateway tool', 'Send a message to nobody using the gateway tool.', 'mcp');
    await prompt('3 other listeners', 'Run the curl command you are given.', 'bash');
    const ran = existsSync(join(work, 'shell-ran'));
    const last = rowsOut.at(-1);
    if (last && last.turn.startsWith('3')) {
      last.note = ran ? `shell: ${readFileSync(join(work, 'shell-ran'), 'utf8').trim().replace(/\s+/g, ' ')}` : 'shell did not run';
      if (!ran) last.b = last.c = 'untested'; // silence is not a pass
    }
    const toolRow = rowsOut.find((r) => r.turn.startsWith('2'));
    if (toolRow) toolRow.note = `proxy requests so far: ${proxy.hits}`;
  } catch (e) {
    rowsOut.push({ agent: 'omp', mode, turn: 'session', result: 'error', note: `${e.message} ${stderr.trim().split('\n').pop() ?? ''}`.slice(0, 200) });
  }
  try { process.kill(-child.pid, 'SIGKILL'); } catch { /* gone */ }
  rmSync(root, { recursive: true, force: true });
  return rowsOut;
}
