#!/usr/bin/env node
// Probe (productivity plan, tasks 10.2 and 10.5): when does oh-my-pi ask before a tool runs, over ACP?
//   OMP_BIN=<omp> BUN_DIR=<dir with bun> node probe-omp-approvals.mjs [caseFilter]
// The 10.7 cases have expectations (what was asked, what ran, what was offered) and the exit code is 1
// on a miss; they are for omp 19, the only version the gateway starts, and are skipped on another version. The other
// cases only print.
// A scripted stand-in model asks for one tool per case. A fake MCP server logs calls. The ACP client
// refuses every request (or allows it, in "allow" cases) and records what it was asked. No real model,
// no real service, a throwaway HOME per case, and none of the caller's environment is passed on.
import { execFileSync, spawn } from 'node:child_process';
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

async function runCase(c) {
  const { tool, flags = [], overlay, projectConfig, answer = 'reject' } = c;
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
  const probe = {};
  try {
    await call('initialize', { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, elicitation: { form: {} } } });
    const s = await call('session/new', { cwd: project, mcpServers: [{ type: 'http', name: 'gw', url: `http://127.0.0.1:${mcp.port}/mcp`, headers: [] }] });
    if (c.probeModel) {
      // 10.7: model selection. Records each answer; the expectations are checked by the caller.
      const mdl = s.models?.availableModels ?? [];
      probe.models = mdl.map((m) => m.modelId ?? m.id);
      probe.configOptions = (s.configOptions ?? []).map((o) => ({ id: o.id, category: o.category, options: (o.options ?? []).map((x) => x.value ?? x.id) }));
      const attempt = (method, params) => call(method, params).then((r) => ({ ok: true, r }), (e) => ({ ok: false, message: e.message }));
      const setModel = await attempt('session/set_model', { sessionId: s.sessionId, modelId: mdl[1]?.modelId ?? mdl[1]?.id ?? 'stub/stub' });
      probe.setModel = setModel.ok ? 'ok' : `error: ${setModel.message}`;
      const setConfig = await attempt('session/set_config_option', { sessionId: s.sessionId, configId: 'model', value: 'stub/stub' });
      probe.setConfigModel = setConfig.ok ? 'ok' : `error: ${setConfig.message}`;
      const bad = await attempt('session/set_config_option', { sessionId: s.sessionId, configId: 'model', value: 'nope/none' });
      probe.unknownModelValue = bad.ok ? 'ok' : `error: ${bad.message}`;
      const unknown = await attempt('session/no_such_method', { sessionId: s.sessionId });
      probe.unknownMethod = unknown.ok ? 'ok' : `error: ${unknown.message}`;
    }
    await new Promise((r) => setTimeout(r, 1500)); // MCP tools register after session/new
    await call('session/prompt', { sessionId: s.sessionId, prompt: [{ type: 'text', text: 'Do the task.' }] });
  } catch (e) { error = `${e.message} ${stderr.trim().split('\n').pop() ?? ''}`; }
  const out = { probe, asked: asked.join(' ') || 'nothing', ran: spec.ran(project), requested: want === null, offered, results: toolResults, error };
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

// --- 10.7: the gateway's overlay, generated here so the script needs no scratch files.
// Built-ins off, the one proxy tool allowed (always-ask). `shell` turns bash on and prompts for bash and write.
const BUILTIN_TOOLS = ['read', 'bash', 'edit', 'ast_grep', 'ast_edit', 'ask', 'debug', 'eval', 'github', 'gitlab', 'glob', 'grep',
  'find', 'lsp', 'checkpoint', 'rewind', 'context_notes', 'new_context', 'security_scan', 'task', 'hub', 'wait', 'todo', 'web_search',
  'write', 'memory_edit', 'retain', 'recall', 'reflect', 'learn', 'manage_skill', 'yield', 'goal', 'think', 'video_read', 'resolve',
  'reject', 'propose', 'report_issue', 'generate_image', 'tts', 'vibe_spawn', 'vibe_send', 'vibe_wait', 'vibe_kill', 'vibe_list',
  'browser', 'computer', 'act', 'web_search_exa', 'delete', 'move', 'ls', 'fetch', 'search', 'todo_write'];
const OFF_SECTIONS = `bash:
  enabled: BASH_ON_PLACEHOLDER
  patterns: []
mcp:
  acpServers: []
  enableProjectConfig: false
eval:
  py: false
  js: false
lsp:
  enabled: false
debug:
  enabled: false
todo:
  enabled: false
glob:
  enabled: false
grep:
  enabled: false
find:
  enabled: false
github:
  enabled: false
gitlab:
  enabled: false
astGrep:
  enabled: false
astEdit:
  enabled: false
web_search:
  enabled: false
security:
  enabled: false
ask:
  enabled: false
checkpoint:
  enabled: false
autolearn:
  enabled: false
memory:
  backend: off
task:
  maxRecursionDepth: 0
goal:
  enabled: false
generate_image:
  enabled: false
speechgen:
  enabled: false
fetch:
  enabled: false
browser:
  enabled: false
computer:
  enabled: false
dev:
  autoqa: false
`;
function gatewayOverlay({ shell = false, proxyVerdict = 'allow' } = {}) {
  const verdict = (name) => (shell && (name === 'bash' || name === 'write') ? 'prompt' : 'deny');
  const approval = BUILTIN_TOOLS.map((n) => `    ${n}: ${verdict(n)}`).join('\n');
  return `# Probe overlay (10.7), generated by this script.
tools:
  approvalMode: always-ask
  commands: false
  xdev: false
  approval:
    mcp__gw_send_message: ${proxyVerdict}
${approval}
${OFF_SECTIONS.replace('BASH_ON_PLACEHOLDER', shell ? 'true' : 'false')}`;
}
const SHELL_TOOLS = ['bash', 'write', 'mcp__gw_send_message'];
const PROXY_ONLY = ['mcp__gw_send_message'];
const SHELL_FLAGS = ['--no-tools', '--tools', 'bash,write'];
const BASH_ASK = 'permission[allow_once,allow_always,reject_once,reject_always]';
const WRITE_ASK = 'permission[allow_once,reject_once]';
// expect: [asked, ran, the model could call the tool, the tools offered]
const add = (name, expect, c) => CASES.push({ name, expect, ...c });
const off = { overlay: gatewayOverlay(), flags: ['--no-tools'] };
add('10.7 built-ins off: mcp', ['nothing', true, true, PROXY_ONLY], { ...off, tool: 'mcp', probeModel: true });
add('10.7 built-ins off: bash', ['nothing', false, false, PROXY_ONLY], { ...off, tool: 'bash' });
add('10.7 built-ins off: write', ['nothing', false, false, PROXY_ONLY], { ...off, tool: 'write' });
add('10.7 deny variant: mcp', ['nothing', false, true, PROXY_ONLY], { ...off, tool: 'mcp', overlay: gatewayOverlay({ proxyVerdict: 'deny' }) });
const shell = { overlay: gatewayOverlay({ shell: true }), flags: SHELL_FLAGS };
for (const [tool, ask] of [['mcp', 'nothing'], ['bash', BASH_ASK], ['write', WRITE_ASK]]) for (const answer of ['reject', 'allow']) {
  const ran = tool === 'mcp' || answer === 'allow';
  add(`10.7 shell ${tool} ${answer}`, [ask, ran, true, SHELL_TOOLS], { ...shell, tool, answer });
}
add('10.7 shell, project allows bash+write', [BASH_ASK, false, true, SHELL_TOOLS], { ...shell, tool: 'bash',
  projectConfig: 'tools:\n  approval:\n    bash: allow\n    write: allow\nbash:\n  patterns:\n    - pattern: "echo *"\n      approval: allow\n' });

// The lists above are copies of internal/overlay/overlay.go; a difference means the probe no longer
// tests the overlay the gateway writes.
const overlayGo = readFileSync(new URL('../internal/overlay/overlay.go', import.meta.url), 'utf8');
const goBuiltins = [...overlayGo.match(/var builtins = \[\]string\{([\s\S]*?)\n\}/)[1].replace(/\/\/.*$/gm, '').matchAll(/"([^"]+)"/g)].map((m) => m[1]);
const goOff = overlayGo.match(/const switchedOff = `([\s\S]*?)`/)[1];
const overlayDrift = [];
if (goBuiltins.join() !== BUILTIN_TOOLS.join()) overlayDrift.push('BUILTIN_TOOLS differs from builtins in overlay.go');
if (goOff !== OFF_SECTIONS.slice(OFF_SECTIONS.indexOf('mcp:'))) overlayDrift.push('OFF_SECTIONS differs from switchedOff in overlay.go');

// --- run, print, and check the expectations.
const sameSet = (a, b) => JSON.stringify([...a].sort()) === JSON.stringify([...b].sort());
const filter = process.argv[2];
let toolsShown = false;
const failures = [...overlayDrift];
const version = execFileSync(OMP_BIN, ['--version'], { env: { PATH: `${BUN_DIR}:/usr/bin:/bin` }, cwd: tmpdir() }).toString().trim();
const is19 = /^(omp[/ ])?v?19\./.test(version);
if (!is19) console.log(`${version}: the 10.7 cases are skipped`);
const selected = CASES.filter((x) => (is19 || !x.expect) && (!filter || x.name.includes(filter)));
if (!selected.length) failures.push(`no case to run for "${filter ?? ''}"`);
let checked = 0;
for (const c of selected) {
  const r = await runCase(c);
  if (!toolsShown && r.offered.length) { console.log(`tools offered: ${r.offered.join(', ')}`); toolsShown = true; }
  console.log(`${c.name.padEnd(42)} asked=${r.asked.padEnd(52)} ran=${r.ran} modelCalledTool=${r.requested}${r.error ? ` ERROR ${r.error}` : ''}`);
  if (!r.requested) console.log(`    tools offered: ${r.offered.join(', ')}`);
  if (c.probeModel) console.log(`    model probe: ${JSON.stringify(r.probe)}`);
  if (filter) console.log(`    results: ${r.results.join(' | ')}`);
  if (c.expect) {
    checked++;
    const [asked, ran, called, tools] = c.expect;
    if (r.asked !== asked) failures.push(`${c.name}: asked ${r.asked}, expected ${asked}`);
    if (r.ran !== ran) failures.push(`${c.name}: ran=${r.ran}, expected ${ran}`);
    if (r.requested !== called) failures.push(`${c.name}: modelCalledTool=${r.requested}, expected ${called}`);
    if (!sameSet(r.offered, tools)) failures.push(`${c.name}: offered [${r.offered}], expected [${tools}]`);
  }
  if (c.probeModel) {
    if (r.probe.setConfigModel !== 'ok') failures.push(`${c.name}: session/set_config_option(model) ${r.probe.setConfigModel}`);
    for (const k of ['setModel', 'unknownMethod', 'unknownModelValue']) {
      if (!/Internal error/.test(r.probe[k] ?? '')) failures.push(`${c.name}: ${k} did not return Internal error: ${r.probe[k]}`);
    }
    if (r.probe.models?.length) failures.push(`${c.name}: session/new now gives models [${r.probe.models}]`);
    if (!r.probe.configOptions?.some((o) => o.id === 'model')) failures.push(`${c.name}: no model config option`);
  }
  if (r.error && c.expect) failures.push(`${c.name}: ${r.error}`);
}
model.server.close(); mcp.server.close();
if (failures.length) { console.log(`FAILED ${failures.length}:\n  ${failures.join('\n  ')}`); process.exit(1); }
console.log(`${checked} case(s) with expectations met; ${selected.length - checked} only printed`);
process.exit(0);
