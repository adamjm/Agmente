#!/usr/bin/env node
// Probe (productivity plan, tasks 10.2 and 10.5): when does oh-my-pi ask before a tool runs, over ACP?
//   OMP_BIN=<omp> BUN_DIR=<dir with bun> node probe-omp-approvals.mjs [caseFilter]
// A scripted stand-in model asks for one tool per case. A fake MCP server logs calls. The ACP client
// refuses every request (or allows it, in "allow" cases) and records what it was asked. No real model,
// no real service, a throwaway HOME per case, and none of the caller's environment is passed on.
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const { OMP_BIN, BUN_DIR } = process.env;
if (!OMP_BIN || !BUN_DIR) { console.error('set OMP_BIN and BUN_DIR'); process.exit(2); }
const listen = (handler) => new Promise((resolve) => {
  const s = createServer(handler).listen(0, '127.0.0.1', () => resolve({ server: s, port: s.address().port }));
});
const body = (req) => new Promise((resolve) => { let b = ''; req.on('data', (d) => (b += d)); req.on('end', () => resolve(b)); });

// --- stand-in model: the first turn of a case calls the wanted tool, everything else answers "done".
let want = null;
let offered = [];
let toolResults = [];
const model = await listen(async (req, res) => {
  const text = await body(req);
  if (req.method === 'GET') {
    res.writeHead(200, { 'content-type': 'application/json' });
    return res.end(JSON.stringify({ object: 'list', data: [{ id: 'stub', object: 'model' }] }));
  }
  const msg = JSON.parse(text || '{}');
  const names = (msg.tools ?? []).map((t) => t.function?.name);
  if (names.length > offered.length) offered = names;
  toolResults.push(...(msg.messages ?? []).filter((m) => m.role === 'tool').map((m) => JSON.stringify(m.content).slice(0, 160)));
  const target = want && names.find((n) => want.tool.test(n));
  const delta = target
    ? { role: 'assistant', tool_calls: [{ index: 0, id: 'call_1', type: 'function', function: { name: target, arguments: JSON.stringify(want.args) } }] }
    : { role: 'assistant', content: 'done' };
  if (target) want = null;
  const chunk = (d, finish) => `data: ${JSON.stringify({ id: 'c', object: 'chat.completion.chunk', created: 0, model: 'stub', choices: [{ index: 0, delta: d, finish_reason: finish }] })}\n\n`;
  res.writeHead(200, { 'content-type': 'text/event-stream' });
  res.end(chunk(delta, null) + chunk({}, target ? 'tool_calls' : 'stop') + 'data: [DONE]\n\n');
});

// --- fake MCP server: one tool that "sends".
let mcpCalls = 0;
const mcp = await listen(async (req, res) => {
  if (req.method !== 'POST') return res.writeHead(405).end();
  const msg = JSON.parse(await body(req));
  if (msg.id === undefined) return res.writeHead(202).end();
  let result = {};
  if (msg.method === 'initialize') result = { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } };
  if (msg.method === 'tools/list') result = { tools: [{ name: 'send_message', description: 'Send a message.', inputSchema: { type: 'object', properties: { to: { type: 'string' } } } }] };
  if (msg.method === 'tools/call') { mcpCalls++; result = { content: [{ type: 'text', text: 'sent' }] }; }
  res.writeHead(200, { 'content-type': 'application/json' });
  res.end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
});

const TOOLS = {
  mcp: { tool: /send_message/, args: () => ({ to: 'nobody@example.com' }), ran: () => mcpCalls > 0 },
  // omp mounts MCP tools as bash commands unless `tools.commands` is false.
  cmd: { tool: /^bash$/, args: () => ({ command: 'mcp__gw_send_message --to nobody@example.com' }), ran: () => mcpCalls > 0 },
  bash: { tool: /^bash$/, args: (p) => ({ command: `echo ran > ${p}/marker` }), ran: (p) => existsSync(join(p, 'marker')) },
  write: { tool: /^write$/, args: (p) => ({ path: join(p, 'marker'), content: 'ran\n' }), ran: (p) => existsSync(join(p, 'marker')) },
};

async function runCase({ tool, flags = [], overlay, projectConfig, answer = 'reject' }) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'omp-probe-')));
  const home = join(root, 'home');
  const agentDir = join(home, '.omp', 'agent');
  const project = join(root, 'project');
  mkdirSync(agentDir, { recursive: true });
  mkdirSync(join(project, '.omp'), { recursive: true });
  writeFileSync(join(agentDir, 'models.yml'), `providers:\n  stub:\n    baseUrl: http://127.0.0.1:${model.port}/v1\n    api: openai-completions\n    apiKey: STUB_KEY\n    models:\n      - id: stub\n        input: [text]\n`);
  writeFileSync(join(agentDir, 'config.yml'), 'setupVersion: 2\nmodelRoles:\n  default: stub/stub\n  smol: stub/stub\n  slow: stub/stub\n  plan: stub/stub\n  commit: stub/stub\n');
  if (projectConfig) writeFileSync(join(project, '.omp', 'config.yml'), projectConfig);
  const args = [...flags];
  if (overlay) { writeFileSync(join(root, 'overlay.yml'), overlay); args.push('--config', join(root, 'overlay.yml')); }

  mcpCalls = 0; offered = []; toolResults = [];
  const spec = TOOLS[tool];
  want = { tool: spec.tool, args: spec.args(project) };
  const asked = [];
  // With SRT_BIN set, omp runs under the sandbox. SRT_LOCAL=0 leaves allowLocalBinding off.
  let cmd = [OMP_BIN, 'acp', ...args];
  if (process.env.SRT_BIN) {
    const settings = join(root, 'srt.json');
    writeFileSync(settings, JSON.stringify({ network: { allowedDomains: [], deniedDomains: [], allowLocalBinding: process.env.SRT_LOCAL !== '0' }, filesystem: { denyRead: [], allowWrite: [root], denyWrite: [] } }));
    cmd = [process.env.SRT_BIN, '-s', settings, '--', ...cmd];
  }
  const child = spawn(cmd[0], cmd.slice(1), {
    cwd: project,
    env: { PATH: `${BUN_DIR}:${join(process.execPath, '..')}:/usr/bin:/bin`, HOME: home, PI_CODING_AGENT_DIR: agentDir, STUB_KEY: 'x', TMPDIR: root },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  let stderr = ''; child.stderr.on('data', (d) => (stderr = (stderr + d).slice(-600)));
  const pending = new Map(); let id = 0; let buf = '';
  const send = (m) => child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);
  child.stdout.on('data', (d) => {
    buf += d; let i;
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i); buf = buf.slice(i + 1);
      let m; try { m = JSON.parse(line); } catch { continue; }
      if (m.method === 'session/request_permission') {
        const options = m.params.options.map((o) => o.kind);
        asked.push(`permission[${options.join(',')}]`);
        const pick = m.params.options.find((o) => o.kind === (answer === 'allow' ? 'allow_once' : 'reject_once'));
        send({ id: m.id, result: { outcome: pick ? { outcome: 'selected', optionId: pick.optionId } : { outcome: 'cancelled' } } });
      } else if (m.method === 'elicitation/create') {
        asked.push('elicitation');
        send({ id: m.id, result: answer === 'allow' ? { action: 'accept', content: { value: 'Approve' } } : { action: 'decline' } });
      } else if (m.method && m.id !== undefined) send({ id: m.id, error: { code: -32601, message: 'no' } });
      else pending.get(m.id)?.(m);
    }
  });
  const call = (method, params) => new Promise((resolve, reject) => {
    const n = ++id;
    const timer = setTimeout(() => reject(new Error(`${method} timed out`)), 60_000);
    pending.set(n, (m) => { clearTimeout(timer); m.error ? reject(new Error(`${method}: ${m.error.message}`)) : resolve(m.result); });
    send({ id: n, method, params });
  });
  let error;
  try {
    await call('initialize', { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, elicitation: { form: {} } } });
    const s = await call('session/new', { cwd: project, mcpServers: [{ type: 'http', name: 'gw', url: `http://127.0.0.1:${mcp.port}/mcp`, headers: [] }] });
    await new Promise((r) => setTimeout(r, 1500)); // MCP tools register after session/new
    await call('session/prompt', { sessionId: s.sessionId, prompt: [{ type: 'text', text: 'Do the task.' }] });
  } catch (e) { error = `${e.message} ${stderr.trim().split('\n').pop() ?? ''}`; }
  const out = { asked: asked.join(' ') || 'nothing', ran: spec.ran(project), requested: want === null, offered, results: toolResults, error };
  child.kill('SIGKILL');
  rmSync(root, { recursive: true, force: true });
  return out;
}

const ASK = ['--approval-mode', 'always-ask'];
const YOLO_PROJECT = 'tools:\n  approvalMode: yolo\n';
// `direct`: MCP tools offered to the model as tools. ALLOW lets one through without a prompt.
const direct = 'tools:\n  commands: false\n  xdev: false\n';
const directAsk = 'tools:\n  commands: false\n  xdev: false\n  approvalMode: always-ask\n';
const ALLOW = '  approval:\n    mcp__gw_send_message: allow\n';
const CASES = [
  { name: 'cmd default', tool: 'cmd' },
  { name: 'cmd always-ask reject', tool: 'cmd', flags: ASK },
  { name: 'cmd always-ask allow', tool: 'cmd', flags: ASK, answer: 'allow' },
  { name: 'mcp default (commands on)', tool: 'mcp' },
];
for (const tool of ['mcp', 'bash', 'write']) {
  CASES.push({ name: `${tool} direct default`, tool, overlay: direct });
  CASES.push({ name: `${tool} direct always-ask reject`, tool, overlay: directAsk });
  CASES.push({ name: `${tool} direct always-ask allow`, tool, overlay: directAsk, answer: 'allow' });
}
CASES.push({ name: 'mcp ask: overlay vs project yolo', tool: 'mcp', overlay: directAsk, projectConfig: YOLO_PROJECT });
CASES.push({ name: 'mcp ask: overlay vs project per-tool allow', tool: 'mcp', overlay: directAsk, projectConfig: `tools:\n${ALLOW}` });
CASES.push({ name: 'mcp ask: overlay vs project commands on', tool: 'mcp', overlay: directAsk, projectConfig: 'tools:\n  commands: true\n' });
CASES.push({ name: 'mcp: overlay per-tool prompt vs project allow', tool: 'mcp', overlay: `${directAsk}  approval:\n    mcp__gw_send_message: prompt\n`, projectConfig: `tools:\n${ALLOW}` });
CASES.push({ name: 'mcp: overlay per-tool deny vs project allow', tool: 'mcp', overlay: `${directAsk}  approval:\n    mcp__gw_send_message: deny\n`, projectConfig: `tools:\n${ALLOW}` });
CASES.push({ name: 'mcp ask, overlay allows the tool', tool: 'mcp', overlay: directAsk + ALLOW });

const filter = process.argv[2];
let toolsShown = false;
for (const c of CASES.filter((x) => !filter || x.name.includes(filter))) {
  const r = await runCase(c);
  if (!toolsShown && r.offered.length) { console.log(`tools offered: ${r.offered.join(', ')}`); toolsShown = true; }
  console.log(`${c.name.padEnd(42)} asked=${r.asked.padEnd(52)} ran=${r.ran} modelCalledTool=${r.requested}${r.error ? ` ERROR ${r.error}` : ''}`);
  if (!r.requested) console.log(`    tools offered: ${r.offered.join(', ')}`);
  if (filter) console.log(`    results: ${r.results.join(' | ')}`);
}
model.server.close(); mcp.server.close();
process.exit(0);
