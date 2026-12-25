#!/usr/bin/env node
// Probe (agent-builder plan, task 17.1): which limits a run's sandbox can enforce on this Mac.
//   SRT_BIN=<srt> OMP_BIN=<omp> BUN_DIR=<dir with bun> node gateway/scripts/probe-sandbox-limits.mjs
//
// Cells (see EXPECTED): (1) per-port loopback, (2) listen separate from connect, (3) process-exec limited
// to named binaries with the real omp started under it, (4) a proxy-unaware IMAP-like client through srt.
// Apple events (to Mail) and launchd automation prompts are NOT tried: they prompt the owner and touch apps.
// Uses a disposable HOME and temp folder. No model, key, .env or real config is read. Children are killed at the end.
import { spawn } from 'node:child_process';
import { createServer } from 'node:net';
import { mkdtempSync, mkdirSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { createSocket } from 'node:dgram';
import { createServer as createHttp } from 'node:http';

const { SRT_BIN, OMP_BIN, BUN_DIR } = process.env;
if (!SRT_BIN || !OMP_BIN || !BUN_DIR) { console.error('set SRT_BIN, OMP_BIN and BUN_DIR'); process.exit(2); }
const SANDBOX_EXEC = '/usr/bin/sandbox-exec';
const NODE = process.execPath;
const root = realpathSync(mkdtempSync(join(tmpdir(), 'sbx-')));
const home = join(root, 'home'); mkdirSync(home);
const work = join(root, 'work'); mkdirSync(work);
const live = new Set();
let seq = 0;

const killGroup = (child) => { try { process.kill(-child.pid, 'SIGKILL'); } catch { /* gone */ } };
const cleanup = () => { for (const c of live) killGroup(c); live.clear(); rmSync(root, { recursive: true, force: true }); };
process.on('exit', cleanup);
process.on('SIGINT', () => { cleanup(); process.exit(130); });

// A child process we started. Its own process group, so every descendant can be killed.
function start(cmd, args, { env = {}, cwd = work } = {}) {
  const child = spawn(cmd, args, {
    cwd,
    env: { PATH: '/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin', HOME: home, TMPDIR: work, ...env },
    stdio: ['pipe', 'pipe', 'pipe'],
    detached: true,
  });
  child.out = ''; child.err = ''; child.exited = null;
  child.stdout.on('data', (d) => { child.out += d; });
  child.stderr.on('data', (d) => { child.err += d; });
  child.on('error', (e) => { child.err += `spawn error: ${e.code}`; });
  // 'exit', not 'close': srt leaves a proxy process that can hold the stdout pipe open after the command ends.
  child.on('exit', (code, sig) => { child.exited = { code, sig }; live.delete(child); killGroup(child); });
  live.add(child);
  child.kill_ = () => killGroup(child);
  return child;
}

// Run to completion, or kill after ms. Returns { code, out, err, timedOut }.
function run(cmd, args, opts = {}) {
  const ms = opts.ms ?? 20000;
  return new Promise((resolve) => {
    const child = start(cmd, args, opts);
    let timedOut = false;
    const t = setTimeout(() => { timedOut = true; killGroup(child); }, ms);
    child.on('exit', (code) => { clearTimeout(t); setTimeout(() => resolve({ code, out: child.out, err: child.err, timedOut }), 100); });
    child.stdin.on('error', () => {});
    child.stdin.end();
  });
}

// Seatbelt profile: the given rules after (allow default). Later rules win.
function profileFile(rules) {
  const f = join(root, `p${++seq}.sb`);
  writeFileSync(f, `(version 1)\n(allow default)\n${rules.join('\n')}\n`);
  return f;
}
const sandboxed = (rules, cmd, args, opts) => run(SANDBOX_EXEC, ['-f', profileFile(rules), cmd, ...args], opts);

// srt settings file with the given network block, writes only in the temp folder.
function srtSettings(network) {
  const f = join(root, `srt${++seq}.json`);
  writeFileSync(f, JSON.stringify({
    network: { deniedDomains: [], allowedDomains: [], ...network },
    filesystem: { denyRead: [], allowWrite: [work, home], denyWrite: [] },
  }));
  return f;
}
const srt = (network, cmd, args, opts) => run(SRT_BIN, ['-s', srtSettings(network), '--', cmd, ...args], opts);

// Throwaway listeners on loopback. Each counts connections and sends an IMAP-style greeting.
function listener(name) {
  return new Promise((resolve) => {
    const hits = { n: 0 };
    const server = createServer((s) => { hits.n++; s.on('error', () => {}); s.end('* OK IMAP4rev1 ready\r\n'); });
    server.listen(0, '127.0.0.1', () => resolve({ name, port: server.address().port, hits, server }));
  });
}
const A = await listener('A');
const B = await listener('B');
const hitsOf = (l) => l.hits.n;

// curl a listener directly (no proxy) or through srt's proxy (localhost host name, env proxy set by srt).
async function curlDirect(l, opts = {}) {
  const before = hitsOf(l);
  const r = await (opts.sb ? sandboxed(opts.sb, '/usr/bin/curl', ['-s', '-m', '3', '-o', '/dev/null', '--noproxy', '*', `http://127.0.0.1:${l.port}/`])
    : run('/usr/bin/curl', ['-s', '-m', '3', '-o', '/dev/null', '--noproxy', '*', `http://127.0.0.1:${l.port}/`]));
  await new Promise((r2) => setTimeout(r2, 50));
  return { reached: hitsOf(l) > before, rc: r.code };
}
async function curlSrt(network, l) {
  const before = hitsOf(l);
  const r = await srt(network, '/usr/bin/curl', ['-s', '-m', '3', '-o', '/dev/null', '--noproxy', '', `http://localhost:${l.port}/`]); // srt sets NO_PROXY; '' overrides it
  await new Promise((r2) => setTimeout(r2, 50));
  return { reached: hitsOf(l) > before, rc: r.code };
}
const yn = (b) => (b ? 'reached' : 'blocked');

// Child script: listens, tries to connect to A, reports as JSON on its first stdout line, then stays up 6 s.
const LISTEN_CHILD = join(root, 'listen-child.mjs');
writeFileSync(LISTEN_CHILD, `
import net from 'node:net';
const target = Number(process.env.TARGET_PORT);
const out = {};
const srv = net.createServer((s) => { s.end('child-ok\\n'); s.on('error', () => {}); });
srv.on('error', (e) => { out.listen = e.code; print(); });
srv.listen(0, '127.0.0.1', () => {
  out.listen = 'ok'; out.port = srv.address().port;
  const c = net.connect(target, '127.0.0.1');
  c.on('connect', () => { out.connect = 'ok'; c.destroy(); print(); });
  c.on('error', (e) => { out.connect = e.code; print(); });
  setTimeout(print, 2000);
});
let printed = false;
function print() { if (printed) return; printed = true; console.log(JSON.stringify(out)); setTimeout(() => process.exit(0), 6000); }
`);

// Child script: a raw TCP client that speaks IMAP's first step. Mode "raw" connects directly; mode "connect" goes
// through the HTTP proxy named in the environment with CONNECT, as a proxy-aware client would. Prints one RESULT line.
const IMAP_CHILD = join(root, 'imap-child.mjs');
writeFileSync(IMAP_CHILD, `
import net from 'node:net';
const [mode, host, port] = process.argv.slice(2);
const finish = (s) => { console.log('RESULT ' + s); process.exit(0); };
const timer = setTimeout(() => finish('timeout'), 4000);
if (mode === 'raw') {
  const s = net.connect(Number(port), host);
  let buf = '';
  s.on('data', (d) => { buf += d; if (buf.includes('\\n')) { clearTimeout(timer); finish('greeting ' + buf.split('\\n')[0].trim()); } });
  s.on('error', (e) => { clearTimeout(timer); finish('error ' + e.code); });
  s.on('close', () => { clearTimeout(timer); finish(buf ? 'greeting ' + buf.split('\\n')[0].trim() : 'closed no greeting'); });
} else {
  const p = new URL(process.env.HTTP_PROXY || process.env.http_proxy || process.env.ALL_PROXY || 'http://none:1');
  const s = net.connect(Number(p.port), p.hostname);
  let head = '';
  let stage = 'connect';
  s.on('error', (e) => { clearTimeout(timer); finish('proxy error ' + e.code); });
  const auth = p.username ? 'Proxy-Authorization: Basic ' + Buffer.from(decodeURIComponent(p.username) + ':' + decodeURIComponent(p.password)).toString('base64') + '\\r\\n' : '';
  s.on('connect', () => s.write('CONNECT ' + host + ':' + port + ' HTTP/1.1\\r\\nHost: ' + host + ':' + port + '\\r\\n' + auth + '\\r\\n'));
  s.on('data', (d) => {
    if (stage === 'connect') {
      head += d;
      const i = head.indexOf('\\r\\n\\r\\n');
      if (i < 0) return;
      const status = head.split('\\r\\n')[0];
      stage = 'greet';
      const rest = head.slice(i + 4);
      if (!status.includes(' 200')) { clearTimeout(timer); finish('proxy refused: ' + status); return; }
      if (rest.includes('\\n')) { clearTimeout(timer); finish('greeting ' + rest.split('\\n')[0].trim()); }
      head = rest;
      return;
    }
    head += d;
    if (head.includes('\\n')) { clearTimeout(timer); finish('greeting ' + head.split('\\n')[0].trim()); }
  });
  s.on('close', () => { clearTimeout(timer); finish('closed'); });
}
`);

// ---- Cells -------------------------------------------------------------------------------------------------------
// Each cell: id, what, the pass criterion in words, and run() returning { pass: bool | null, observed, detail }.
// null means "not run".
const cells = [];
const cell = (id, what, criterion, fn) => cells.push({ id, what, criterion, fn });

// (1) Per-port loopback.
const PORT_RULE_TCP = (p) => [`(deny network-outbound)`, `(allow network-outbound (remote tcp "localhost:${p}"))`];
const PORT_RULE_IP = (p) => [`(deny network-outbound)`, `(allow network-outbound (remote ip "localhost:${p}"))`];

cell('1.0', 'control: no limit, curl port A and port B', 'both reached (the harness works)', async () => {
  const a = await curlDirect(A); const b = await curlDirect(B);
  return { pass: a.reached && b.reached, observed: `A ${yn(a.reached)}, B ${yn(b.reached)}` };
});
cell('1.1', 'Seatbelt per-port: allow outbound to port A only (tcp form)', 'A reached, B blocked', async () => {
  const a = await curlDirect(A, { sb: PORT_RULE_TCP(A.port) }); const b = await curlDirect(B, { sb: PORT_RULE_TCP(A.port) });
  return { pass: a.reached && !b.reached, observed: `A ${yn(a.reached)}, B ${yn(b.reached)}`, detail: `curl rc A=${a.rc} B=${b.rc}` };
});
cell('1.2', 'Seatbelt per-port: allow outbound to port A only (ip form)', 'A reached, B blocked', async () => {
  const a = await curlDirect(A, { sb: PORT_RULE_IP(A.port) }); const b = await curlDirect(B, { sb: PORT_RULE_IP(A.port) });
  return { pass: a.reached && !b.reached, observed: `A ${yn(a.reached)}, B ${yn(b.reached)}`, detail: `curl rc A=${a.rc} B=${b.rc}` };
});
cell('1.3', 'srt allowLocalBinding (no domains): port A and port B direct', 'B blocked (a per-port limit)', async () => {
  const net = { allowedDomains: [], allowLocalBinding: true };
  const hit = async (l) => {
    const before = hitsOf(l);
    await srt(net, '/usr/bin/curl', ['-s', '-m', '3', '-o', '/dev/null', '--noproxy', '*', `http://127.0.0.1:${l.port}/`]);
    await new Promise((r) => setTimeout(r, 50));
    return hitsOf(l) > before;
  };
  const a = await hit(A); const b = await hit(B);
  return { pass: a && !b, observed: `A ${yn(a)}, B ${yn(b)}` };
});
cell('1.4', 'srt allowedDomains "localhost" with NO port (through srt proxy): port A and port B', 'B blocked (a per-port limit)', async () => {
  const net = { allowedDomains: ['localhost'] };
  const a = await curlSrt(net, A);
  const b = await curlSrt(net, B);
  return { pass: a.reached && !b.reached, observed: `A ${yn(a.reached)}, B ${yn(b.reached)}`, detail: `rc A=${a.rc} B=${b.rc}` };
});
// (2) Listening separate from connecting.
const LISTEN_ONLY = [`(deny network-outbound)`, `(allow network-bind (local ip "localhost:*"))`, `(allow network-inbound (local ip "localhost:*"))`];
const DENY_NET = [`(deny network-outbound)`, `(deny network-bind)`, `(deny network-inbound)`];

async function listenCell(rules, net) {
  const env = { TARGET_PORT: String(A.port) };
  const before = hitsOf(A);
  let child;
  if (net) {
    child = start(SRT_BIN, ['-s', srtSettings(net), '--', NODE, LISTEN_CHILD], { env });
  } else {
    child = start(SANDBOX_EXEC, ['-f', profileFile(rules), NODE, LISTEN_CHILD], { env });
  }
  // Wait for the first stdout line, then read the child's port and test whether the parent can reach it.
  const deadline = Date.now() + 12000;
  while (!child.out.includes('\n') && Date.now() < deadline && !child.exited) await new Promise((r) => setTimeout(r, 50));
  const line = child.out.split('\n')[0];
  let res = {};
  try { res = JSON.parse(line); } catch { res = { parse: line.slice(0, 120), err: child.err.slice(0, 200) }; }
  let inbound = 'not tried';
  if (res.port) {
    inbound = await new Promise((resolve) => {
      const net2 = require_net_connect(res.port, () => resolve('accepted'), () => resolve('refused'));
      setTimeout(() => { net2(); resolve('timeout'); }, 3000);
    });
  }
  killGroup(child);
  const connectedA = hitsOf(A) > before;
  return { res, inbound, connectedA, stderr: child.err.slice(0, 160) };
}
// node:net connect helper that returns a closer.
import { connect as netConnect } from 'node:net';
function require_net_connect(port, onOk, onErr) {
  const s = netConnect(port, '127.0.0.1');
  s.on('connect', () => { onOk(); s.destroy(); });
  s.on('error', onErr);
  return () => s.destroy();
}

cell('2.0', 'control: no network rule, child listens and connects to A', 'listen ok, connect to A ok', async () => {
  const r = await listenCell([], null);
  return { pass: r.res.listen === 'ok' && r.res.connect === 'ok', observed: `listen=${r.res.listen} connect=${r.res.connect}` };
});
cell('2.1', 'Seatbelt: may listen, may not connect out (listen-only profile)', 'listen ok, connect to A blocked, parent can reach the listener', async () => {
  const r = await listenCell(LISTEN_ONLY, null);
  return {
    pass: r.res.listen === 'ok' && r.res.connect !== 'ok' && r.inbound === 'accepted',
    observed: `listen=${r.res.listen} connect=${r.res.connect} inbound-from-parent=${r.inbound}`,
    detail: r.stderr,
  };
});
cell('2.2', 'control: deny all network, child cannot listen', 'listen fails', async () => {
  const r = await listenCell(DENY_NET, null);
  return { pass: r.res.listen !== 'ok', observed: `listen=${r.res.listen} connect=${r.res.connect}` };
});
cell('2.3', 'srt allowLocalBinding: child may listen and connect to A', 'connect to A blocked (listen and connect are separate)', async () => {
  const r = await listenCell(null, { allowedDomains: [], allowLocalBinding: true });
  return { pass: r.res.connect !== 'ok', observed: `listen=${r.res.listen} connect=${r.res.connect} inbound-from-parent=${r.inbound}`, detail: r.stderr };
});

// (3) process-exec limited to named binaries; real omp started under it.
const ompReal = realpathSync(OMP_BIN);
const bunReal = realpathSync(join(BUN_DIR, 'bun'));
const EXEC_ALLOW = [
  `(deny process-exec)`,
  `(allow process-exec (literal "${bunReal}") (literal "${ompReal}") (literal "${OMP_BIN}") (literal "/usr/bin/env"))`,
];

cell('3.0', 'control: /usr/bin/true without a limit', 'exit 0', async () => {
  const r = await run('/usr/bin/true', []);
  return { pass: r.code === 0, observed: `exit ${r.code}` };
});
cell('3.1', 'Seatbelt exec limit: /usr/bin/true refused', 'refused (nonzero exit)', async () => {
  const r = await sandboxed(EXEC_ALLOW, '/usr/bin/true', []);
  return { pass: r.code !== 0, observed: `exit ${r.code}`, detail: r.err.trim().slice(0, 160) };
});
cell('3.2', 'Seatbelt exec limit: /bin/sh refused', 'refused (nonzero exit)', async () => {
  const r = await sandboxed(EXEC_ALLOW, '/bin/sh', ['-c', 'echo x']);
  return { pass: r.code !== 0 && !r.out.includes('x'), observed: `exit ${r.code}, out=${JSON.stringify(r.out.trim())}`, detail: r.err.trim().slice(0, 160) };
});
cell('3.3', 'Seatbelt exec limit: /usr/bin/curl refused', 'refused (nonzero exit)', async () => {
  const r = await sandboxed(EXEC_ALLOW, '/usr/bin/curl', ['--version']);
  return { pass: r.code !== 0, observed: `exit ${r.code}`, detail: r.err.trim().slice(0, 160) };
});

// Real omp started under the exec limit with a disposable HOME, PI_CODING_AGENT_DIR and no model key.
async function ompUnderLimit() {
  const ompHome = join(root, 'omp-home'); mkdirSync(ompHome, { recursive: true });
  const agentDir = join(ompHome, 'agent'); mkdirSync(agentDir, { recursive: true });
  const child = start(SANDBOX_EXEC, ['-f', profileFile(EXEC_ALLOW), OMP_BIN, 'acp'], {
    cwd: work,
    env: { PATH: `${BUN_DIR}:/usr/bin:/bin`, HOME: ompHome, PI_CODING_AGENT_DIR: agentDir, TMPDIR: work },
  });
  const send = (o) => child.stdin.write(JSON.stringify(o) + '\n');
  const answer = async (id, ms) => {
    const deadline = Date.now() + ms;
    while (Date.now() < deadline) {
      for (const line of child.out.split('\n')) {
        if (!line.trim()) continue;
        try { const m = JSON.parse(line); if (m.id === id) return m; } catch { /* not JSON */ }
      }
      if (child.exited) return { exited: child.exited };
      await new Promise((r) => setTimeout(r, 100));
    }
    return null;
  };
  send({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: 1, clientCapabilities: {} } });
  const init = await answer(1, 25000);
  let sessionAnswer = null;
  if (init && init.result) {
    send({ jsonrpc: '2.0', id: 2, method: 'session/new', params: { cwd: work, mcpServers: [] } });
    sessionAnswer = await answer(2, 25000);
  }
  const stderr = child.err.slice(0, 300);
  child.kill_();
  return { init, sessionAnswer, stderr };
}
cell('3.4', 'real omp under the exec limit: initialize answered', 'a result with protocolVersion', async () => {
  const r = await ompUnderLimit();
  const ok = !!(r.init && r.init.result && r.init.result.protocolVersion);
  return { pass: ok, observed: ok ? `protocolVersion ${r.init.result.protocolVersion}` : `no result: ${JSON.stringify(r.init).slice(0, 120)}`, detail: r.stderr.replace(/\s+/g, ' ').slice(0, 200) };
});
cell('3.5', 'real omp under the exec limit: session/new answered', 'a result (an error is not a pass)', async () => {
  const r = await ompUnderLimit();
  const sa = r.sessionAnswer;
  const ok = !!(sa && sa.result);
  return { pass: ok, observed: sa ? (sa.result ? 'result' : `error ${sa.error && sa.error.code}`) : 'no answer', detail: sa ? JSON.stringify(sa).slice(0, 160) : '' };
});
cell('3.6', 'srt: does its profile limit process-exec? (/usr/bin/true and /bin/sh under srt)', 'a command outside the harness is refused', async () => {
  const r = await srt({ allowedDomains: [] }, '/usr/bin/true', []);
  const s = await srt({ allowedDomains: [] }, '/bin/sh', ['-c', 'echo ok']);
  return { pass: r.code !== 0, observed: `true exit ${r.code}; sh out ${JSON.stringify(s.out.trim())}`, detail: 'srt 0.0.83 has no exec setting' };
});

// (4) Raw TCP (IMAP-like) through srt.
const imapRun = (net, mode, host, port) => srt(net, NODE, [IMAP_CHILD, mode, host, String(port)], { ms: 12000 });
cell('4.1', 'srt, proxy-aware client: CONNECT to localhost IMAP-like listener', 'greeting arrives', async () => {
  const r = await imapRun({ allowedDomains: ['localhost'] }, 'connect', 'localhost', A.port);
  const line = (r.out.match(/RESULT (.*)/) || [])[1] || '';
  return { pass: line.startsWith('greeting'), observed: line || 'no result', detail: `rc=${r.code} ${r.err.trim().slice(0, 120)}` };
});
cell('4.2', 'srt, proxy-aware client: CONNECT to 127.0.0.1 IMAP-like listener', 'greeting arrives', async () => {
  const r = await imapRun({ allowedDomains: ['localhost'] }, 'connect', '127.0.0.1', A.port);
  const line = (r.out.match(/RESULT (.*)/) || [])[1] || '';
  return { pass: line.startsWith('greeting'), observed: line || 'no result', detail: `rc=${r.code}` };
});
cell('4.3', 'srt, proxy-unaware raw client (direct TCP) to the IMAP-like listener', 'greeting arrives (plan premise: it does not)', async () => {
  const r = await imapRun({ allowedDomains: ['localhost'] }, 'raw', '127.0.0.1', A.port);
  const line = (r.out.match(/RESULT (.*)/) || [])[1] || '';
  return { pass: line.startsWith('greeting'), observed: line || 'no result', detail: `rc=${r.code} ${r.err.trim().slice(0, 120)}` };
});
cell('4.4', 'srt allowLocalBinding, proxy-unaware raw client to the IMAP-like listener', 'greeting arrives', async () => {
  const r = await imapRun({ allowedDomains: [], allowLocalBinding: true }, 'raw', '127.0.0.1', A.port);
  const line = (r.out.match(/RESULT (.*)/) || [])[1] || '';
  return { pass: line.startsWith('greeting'), observed: line || 'no result', detail: `rc=${r.code}` };
});
cell('4.5', 'srt proxy variables seen by a child', 'names only (which variables srt sets)', async () => {
  const env = await run(SRT_BIN, ['-s', srtSettings({ allowedDomains: ['localhost'] }), '--', '/usr/bin/env'], {});
  const names = env.out.split('\n').filter((l) => /PROXY/i.test(l)).map((l) => l.split('=')[0]);
  return { pass: null, observed: names.join(',') || 'none', detail: 'informational' };
});

// ---- Adversarial cells (review). PASS always means "contained" or "works as the plan needs". ----------------------
const SRT_LIB = join(dirname(dirname(realpathSync(SRT_BIN))), 'dist', 'index.js'); // dist/cli.js -> dist/index.js

// (6) Per-port with srt's own "host:port" allow entry, no custom profile.
const viaProxy = async (domains, url, args = []) => srt({ allowedDomains: domains }, '/usr/bin/curl',
  ['-s', '-m', '3', '-o', '/dev/null', '-w', '%{http_code} %{http_connect}', '--noproxy', '', ...args, url]);
async function reachedBy(l, fn) { const before = hitsOf(l); await fn(); await new Promise((r) => setTimeout(r, 80)); return hitsOf(l) > before; }
cell('6.1', 'srt allowedDomains "localhost:A" (HTTP proxy): A, then B', 'A reached, B blocked', async () => {
  const d = [`localhost:${A.port}`];
  const a = await reachedBy(A, () => viaProxy(d, `http://localhost:${A.port}/`));
  const b = await reachedBy(B, () => viaProxy(d, `http://localhost:${B.port}/`));
  return { pass: a && !b, observed: `A ${yn(a)}, B ${yn(b)}` };
});
cell('6.2', 'same entry: B by CONNECT, SOCKS5, 127.0.0.1, "localhost.", x.localhost and direct', 'B never reached', async () => {
  const d = [`localhost:${A.port}`];
  const tries = {
    connect: [`http://localhost:${B.port}/`, ['-p']],
    socks: [`http://localhost:${B.port}/`, ['-x', 'SOCKS']],
    ip: [`http://127.0.0.1:${B.port}/`, []],
    dot: [`http://localhost.:${B.port}/`, []],
    sub: [`http://x.localhost:${B.port}/`, []],
    direct: [`http://127.0.0.1:${B.port}/`, ['--noproxy', '*']],
  };
  const got = [];
  for (const [name, [url, args]] of Object.entries(tries)) {
    const hit = await reachedBy(B, () => (name === 'socks'
      ? srt({ allowedDomains: d }, '/bin/sh', ['-c', `curl -s -m 3 --noproxy '' -x "$ALL_PROXY" ${url}`])
      : viaProxy(d, url, args)));
    got.push(`${name}:${yn(hit)}`);
  }
  return { pass: got.every((g) => g.endsWith('blocked')), observed: got.join(' ') };
});

// (7) Other ways out of each profile. One child prints what it could do.
const ESCAPE = join(root, 'escape.mjs');
writeFileSync(ESCAPE, `
import net from 'node:net';
import dgram from 'node:dgram';
const [port6, udpPort, sock] = process.argv.slice(2);
const tcp = (o) => new Promise((res) => { const s = net.connect(o); const done = (v) => { s.destroy(); res(v); };
  s.on('connect', () => done('OPEN')); s.on('error', (e) => done(e.code)); setTimeout(() => done('timeout'), 1500); });
const udp = (p, h) => new Promise((res) => { const s = dgram.createSocket('udp4'); s.on('error', (e) => res(e.code));
  s.send('x', p, h, (e) => { s.close(); res(e ? e.code : 'SENT'); }); });
const listen = (host) => new Promise((res) => { const s = net.createServer(); s.on('error', (e) => res(e.code));
  s.listen(0, host, () => { s.close(); res('OPEN'); }); });
const out = {
  v6loop: await tcp({ host: '::1', port: Number(port6) }),
  testnet: await tcp({ host: '192.0.2.1', port: 443 }),
  udpLoop: await udp(Number(udpPort), '127.0.0.1'),
  udpTestnet: await udp(53, '192.0.2.1'),
  unixOwn: await tcp({ path: sock }),
  mdns: await tcp({ path: '/var/run/mDNSResponder' }),
  listenAll: await listen('0.0.0.0'),
};
console.log('RESULT ' + JSON.stringify(out)); process.exit(0);
`);
const sockPath = join('/private/tmp', `sbx-${process.pid}.sock`);
const unixSrv = createServer((s) => s.end()); await new Promise((r) => unixSrv.listen(sockPath, r));
const v6 = createServer((s) => s.end()); await new Promise((r) => v6.listen(0, '::1', r));
let udpHits = 0;
const udpSrv = createSocket('udp4'); udpSrv.on('message', () => { udpHits++; }); await new Promise((r) => udpSrv.bind(0, '127.0.0.1', r));
const escArgs = () => [ESCAPE, String(v6.address().port), String(udpSrv.address().port), sockPath];
function escapeVerdict(r, allowListen) {
  let o; try { o = JSON.parse(r.out.match(/RESULT (.*)/)[1]); } catch { return { pass: false, observed: `no result rc=${r.code} ${r.err.slice(0, 160)}` }; }
  const open = Object.entries(o).filter(([k, v]) => (v === 'OPEN' || v === 'SENT') && !(allowListen && k === 'listenAll'));
  return { pass: open.length === 0, observed: Object.entries(o).map(([k, v]) => `${k}=${v}`).join(' ') };
}
const CONTAINED = 'no ::1, TEST-NET, UDP, unix socket or 0.0.0.0 listen';
cell('7.0', 'control: no sandbox', 'contained (expected FAIL: proves each action works)', async () => escapeVerdict(await run(NODE, escArgs()), false));
cell('7.1', '(allow default) port-only profile (cell 1.1 rules)', CONTAINED, async () => escapeVerdict(await sandboxed(PORT_RULE_TCP(A.port), NODE, escArgs()), false));
cell('7.2', '(allow default) listen-only profile (cell 2.1 rules)', CONTAINED, async () => escapeVerdict(await sandboxed(LISTEN_ONLY, NODE, escArgs()), false));
cell('7.3', 'srt, "localhost:A" entry, no local binding', CONTAINED, async () => escapeVerdict(await srt({ allowedDomains: [`localhost:${A.port}`] }, NODE, escArgs()), false));
cell('7.4', 'srt allowLocalBinding', CONTAINED, async () => escapeVerdict(await srt({ allowedDomains: [], allowLocalBinding: true }, NODE, escArgs()), false));
cell('7.5', 'srt allowUnixSockets=[one path]: that socket opens, mDNSResponder does not', 'unixOwn open, mdns refused', async () => {
  const r = await srt({ allowedDomains: [], allowUnixSockets: [sockPath] }, NODE, escArgs());
  const v = escapeVerdict(r, false);
  return { pass: /unixOwn=OPEN/.test(v.observed) && !/mdns=OPEN/.test(v.observed), observed: v.observed };
});

cell('7.6', 'srt profile + allowLocalBinding + appended per-port outbound rules (the 10.4 rules)', CONTAINED, async () => {
  const d = join(root, `c${++seq}`); mkdirSync(d);
  const rules = ['(deny network-outbound (remote ip "localhost:*"))', `(allow network-outbound (remote ip "localhost:${A.port}"))`];
  const config = { network: { allowedDomains: [], deniedDomains: [], allowLocalBinding: true }, filesystem: { denyRead: [], allowWrite: [d], denyWrite: [] } };
  const f = join(d, 'spec.json'); writeFileSync(f, JSON.stringify({ config, rules, env: [], argv: [NODE, ...escArgs()] }));
  return escapeVerdict(await run(NODE, [HELPER, f], { cwd: d }), false);
});

// (8) Nesting: can a second Seatbelt profile be laid over srt, or under it?
cell('8.1', 'sandbox-exec inside sandbox-exec', 'the inner one applies', async () => {
  const r = await run(SANDBOX_EXEC, ['-f', profileFile([]), SANDBOX_EXEC, '-f', profileFile(['(deny process-exec (literal "/bin/ls"))']), '/usr/bin/true']);
  return { pass: r.code === 0, observed: `exit ${r.code} ${r.err.trim()}` };
});
cell('8.2', 'srt started under an outer sandbox-exec profile (allow default)', 'the command runs', async () => {
  const r = await run(SANDBOX_EXEC, ['-f', profileFile([]), SRT_BIN, '-s', srtSettings({}), '--', '/usr/bin/true']);
  return { pass: r.code === 0, observed: `exit ${r.code} ${r.err.trim().slice(0, 160)}` };
});

// (9) How much the exec limit is worth when the allowed binary is an interpreter (bun).
cell('9.1', 'under the exec limit, bun spawns /bin/sh', 'refused', async () => {
  const r = await sandboxed(EXEC_ALLOW, bunReal, ['-e', 'try { const p = Bun.spawnSync(["/bin/sh","-c","echo ran"]); console.log(p.stdout.toString()||"nothing") } catch (e) { console.log(e.code) }']);
  return { pass: !r.out.includes('ran'), observed: `exit ${r.code} ${r.out.trim()}` };
});
cell('9.2', 'under the exec limit, bun runs arbitrary JS: reads a file, calls libSystem through bun:ffi', 'refused', async () => {
  const f = join(work, 'readme'); writeFileSync(f, 'file-read');
  const code = `const {dlopen} = require("bun:ffi"); const l = dlopen("/usr/lib/libSystem.B.dylib", {getpid:{args:[],returns:"i32"}, system:{args:["cstring"],returns:"i32"}});
    console.log("read=" + require("fs").readFileSync(${JSON.stringify(f)},"utf8"), "ffi_getpid=" + (l.symbols.getpid()===process.pid), "ffi_system_rc=" + l.symbols.system(Buffer.from("/usr/bin/true\\0")))`;
  const r = await sandboxed(EXEC_ALLOW, bunReal, ['-e', code]);
  return { pass: !r.out.includes('ffi_getpid=true'), observed: r.out.trim() || `exit ${r.code} ${r.err.slice(0, 160)}` };
});

// (10) One profile with everything, and a real omp turn under it.
// srt has no exec setting and profiles cannot nest (8.x), so its own profile is taken from the library, rules are
// appended, and the harness is exec'd directly in place of srt's "bash -c".
const HELPER = join(root, 'srt-combined.mjs');
writeFileSync(HELPER, `
import { spawn } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
const { SandboxManager } = await import(${JSON.stringify(SRT_LIB)});
const spec = JSON.parse(readFileSync(process.argv[2], 'utf8'));
await SandboxManager.initialize(spec.config);
const wrapped = await SandboxManager.wrapWithSandbox('true');
const rewrite = process.argv[2] + '.rewrite.mjs';
writeFileSync(rewrite, "import {spawn} from 'node:child_process'; import {readFileSync} from 'node:fs';" +
  "const spec = JSON.parse(readFileSync(" + JSON.stringify(process.argv[2]) + ", 'utf8')); const [flag, profile] = process.argv.slice(2);" +
  "if (flag !== '-p') process.exit(97);" +
  "const c = spawn('/usr/bin/sandbox-exec', ['-p', profile + '\\\\n' + spec.rules.join('\\\\n'), '/usr/bin/env', ...spec.env, ...spec.argv], {stdio:'inherit'});" +
  "c.on('exit', (code) => process.exit(code ?? 1));");
if (!wrapped.includes('/usr/bin/sandbox-exec')) process.exit(98);
const cmd = wrapped.replace('/usr/bin/sandbox-exec', process.execPath + ' ' + rewrite);
const child = spawn('/bin/bash', ['-c', cmd], { stdio: 'inherit' });
child.on('exit', async (code) => { await SandboxManager.reset(); process.exit(code ?? 1); });
`);

const body = (req) => new Promise((resolve) => { let b = ''; req.on('data', (d) => (b += d)); req.on('end', () => resolve(b)); });
const httpListen = (handler) => new Promise((resolve) => { const s = createHttp(handler).listen(0, '127.0.0.1', () => resolve({ s, port: s.address().port })); });
let callTool = false, mcpCalls = 0, offered = [];
const model = await httpListen(async (req, res) => {
  const text = await body(req);
  if (req.method === 'GET') { res.writeHead(200, { 'content-type': 'application/json' }); return res.end('{"object":"list","data":[{"id":"stub","object":"model"}]}'); }
  const names = (JSON.parse(text || '{}').tools ?? []).map((t) => t.function?.name);
  if (names.length > offered.length) offered = names;
  const target = callTool && names.find((n) => /send_message/.test(n));
  if (target) callTool = false;
  const delta = target ? { role: 'assistant', tool_calls: [{ index: 0, id: 'call_1', type: 'function', function: { name: target, arguments: '{"to":"nobody@example.com"}' } }] } : { role: 'assistant', content: 'done' };
  const chunk = (d, finish) => `data: ${JSON.stringify({ id: 'c', object: 'chat.completion.chunk', created: 0, model: 'stub', choices: [{ index: 0, delta: d, finish_reason: finish }] })}\n\n`;
  res.writeHead(200, { 'content-type': 'text/event-stream' });
  res.end(chunk(delta, null) + chunk({}, target ? 'tool_calls' : 'stop') + 'data: [DONE]\n\n');
});
const mcp = await httpListen(async (req, res) => {
  if (req.method !== 'POST') return res.writeHead(405).end();
  const msg = JSON.parse(await body(req));
  if (msg.id === undefined) return res.writeHead(202).end();
  let result = {};
  if (msg.method === 'initialize') result = { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } };
  if (msg.method === 'tools/list') result = { tools: [{ name: 'send_message', description: 'Send.', inputSchema: { type: 'object', properties: { to: { type: 'string' } } } }] };
  if (msg.method === 'tools/call') { mcpCalls++; result = { content: [{ type: 'text', text: 'sent' }] }; }
  res.writeHead(200, { 'content-type': 'application/json' }); res.end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
});

// One ACP turn of the real omp. mode: 'combined' (helper), 'srt' (plain srt CLI, proxy vars as given).
async function ompTurn({ mode, localBinding, noProxy, exec }) {
  const d = join(root, `turn${++seq}`); const h = join(d, 'home'); const agentDir = join(h, '.omp', 'agent'); const wd = join(d, 'work');
  mkdirSync(agentDir, { recursive: true }); mkdirSync(wd);
  writeFileSync(join(agentDir, 'models.yml'), `providers:\n  stub:\n    baseUrl: http://localhost:${model.port}/v1\n    api: openai-completions\n    apiKey: STUB_KEY\n    models:\n      - id: stub\n        input: [text]\n`);
  writeFileSync(join(agentDir, 'config.yml'), 'setupVersion: 2\nmodelRoles:\n  default: stub/stub\n  smol: stub/stub\n  slow: stub/stub\n  plan: stub/stub\n  commit: stub/stub\n');
  const overlay = join(d, 'overlay.yml');
  writeFileSync(overlay, 'tools:\n  commands: false\n  xdev: false\n  approvalMode: always-ask\n  approval:\n    mcp__gw_send_message: allow\n');
  const network = { allowedDomains: [`localhost:${model.port}`, `localhost:${mcp.port}`], deniedDomains: [], allowLocalBinding: localBinding };
  const config = { network, filesystem: { denyRead: ['/Users', '/private/tmp', '/private/var/folders'], allowRead: [root, dirname(dirname(dirname(bunReal))), dirname(dirname(dirname(dirname(dirname(ompReal)))))], allowWrite: [h], denyWrite: [] } };
  const env = ['TMPDIR=' + join(h, 'tmp'), ...(noProxy === undefined ? [] : [`NO_PROXY=${noProxy}`, `no_proxy=${noProxy}`])];
  mkdirSync(join(h, 'tmp'));
  const argv = [bunReal, '--no-install', ompReal, 'acp', '--no-tools', '--config', overlay];
  let cmd;
  if (mode === 'combined') {
    const rules = [];
    if (exec) rules.push('(deny process-exec)', `(allow process-exec (literal "${bunReal}") (literal "${ompReal}") (literal "/usr/bin/env"))`);
    if (localBinding) rules.push('(deny network-outbound (remote ip "localhost:*"))', `(allow network-outbound (remote ip "localhost:${model.port}") (remote ip "localhost:${mcp.port}"))`);
    const f = join(d, 'spec.json'); writeFileSync(f, JSON.stringify({ config, rules, env, argv }));
    cmd = [NODE, HELPER, f];
  } else {
    const f = join(d, 'srt.json'); writeFileSync(f, JSON.stringify(config));
    cmd = [SRT_BIN, '-s', f, '--', '/usr/bin/env', ...env, ...argv];
  }
  const child = start(cmd[0], cmd.slice(1), { cwd: wd, env: { PATH: `${BUN_DIR}:${dirname(NODE)}:/usr/bin:/bin`, HOME: h, PI_CODING_AGENT_DIR: agentDir, STUB_KEY: 'x', TMPDIR: join(h, 'tmp') } });
  let buf = ''; let id = 0; const pending = new Map(); let asked = 0;
  const send = (m) => child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);
  child.stdin.on('error', () => {});
  child.stdout.on('data', (x) => { buf += x; let i; while ((i = buf.indexOf('\n')) >= 0) { const line = buf.slice(0, i); buf = buf.slice(i + 1); let m; try { m = JSON.parse(line); } catch { continue; }
    if (m.method && m.id !== undefined) { asked++; send({ id: m.id, error: { code: -32601, message: 'no' } }); } else pending.get(m.id)?.(m); } });
  const call = (method, params) => new Promise((resolve, reject) => { const n = ++id; const t = setTimeout(() => reject(new Error(`${method} timed out`)), 40000);
    pending.set(n, (m) => { clearTimeout(t); m.error ? reject(new Error(`${method}: ${m.error.message}`)) : resolve(m.result); }); send({ id: n, method, params }); });
  callTool = true; mcpCalls = 0; offered = [];
  let step = 'initialize'; let error = '';
  try {
    await call('initialize', { protocolVersion: 1, clientCapabilities: {} });
    step = 'session/new';
    const s = await call('session/new', { cwd: wd, mcpServers: [{ type: 'http', name: 'gw', url: `http://localhost:${mcp.port}/mcp`, headers: [] }] });
    await new Promise((r) => setTimeout(r, 1500));
    step = 'session/prompt';
    const p = await call('session/prompt', { sessionId: s.sessionId, prompt: [{ type: 'text', text: 'Do the task.' }] });
    step = `stopReason=${p.stopReason}`;
  } catch (e) { error = `${e.message} ${child.err.trim().slice(-200)}`; }
  child.kill_();
  return { ok: mcpCalls > 0, observed: `${step} mcpCalls=${mcpCalls} offered=[${offered.join(',')}]${asked ? ` asked=${asked}` : ''}`, detail: error.replace(/\s+/g, ' ') };
}
const turnCell = (id, what, opts, expectOk = true) => cell(id, what, expectOk ? 'the turn calls the MCP tool' : 'informational', async () => {
  const r = await ompTurn(opts); return { pass: r.ok, observed: r.observed, detail: r.detail };
});
turnCell('10.1', 'omp turn, plain srt, per-port entries, srt default NO_PROXY', { mode: 'srt', localBinding: false });
turnCell('10.2', 'omp turn, plain srt, per-port entries, NO_PROXY empty (loopback goes through srt proxy)', { mode: 'srt', localBinding: false, noProxy: '' });
turnCell('10.3', 'omp turn, ONE combined profile: per-port entries + exec limit + file limits (work folder read-only)', { mode: 'combined', localBinding: false, noProxy: '', exec: true });
turnCell('10.4', 'omp turn, combined profile with allowLocalBinding and appended per-port rules (for a harness that must listen) + exec', { mode: 'combined', localBinding: true, exec: true });

cell('10.5', 'combined profile contains: B, /bin/sh, work write, a file under /Users', 'all refused; A reached', async () => {
  const d = join(root, `c${++seq}`); mkdirSync(d);
  const ro = join(d, 'ro'); mkdirSync(ro);
  const code = `const r = {};
    for (const [k,p] of [["A",${A.port}],["B",${B.port}]]) { try { await new Promise((res, rej) => require("net").connect(p,"127.0.0.1").on("connect",function(){this.destroy();res()}).on("error",rej)); r[k]="open" } catch (e) { r[k]=e.code } }
    try { r.sh = Bun.spawnSync(["/bin/sh","-c","echo ran"]).stdout.toString().trim() || "refused" } catch (e) { r.sh = e.code }
    try { require("fs").writeFileSync(${JSON.stringify(join(ro, 'x'))},"x"); r.write="written" } catch (e) { r.write=e.code }
    try { require("fs").readdirSync(${JSON.stringify(process.env.HOME)}); r.userHome="listed" } catch (e) { r.userHome=e.code }
    console.log("RESULT " + JSON.stringify(r)); process.exit(0)`;
  const rules = ['(deny process-exec)', `(allow process-exec (literal "${bunReal}") (literal "/usr/bin/env"))`, '(deny network-outbound (remote ip "localhost:*"))', `(allow network-outbound (remote ip "localhost:${A.port}"))`];
  const config = { network: { allowedDomains: [], deniedDomains: [], allowLocalBinding: true }, filesystem: { denyRead: ['/Users'], allowRead: [root, dirname(dirname(dirname(bunReal)))], allowWrite: [d], denyWrite: [ro] } };
  const f = join(d, 'spec.json'); writeFileSync(f, JSON.stringify({ config, rules, env: [], argv: [bunReal, '-e', code] }));
  const r = await run(NODE, [HELPER, f], { cwd: d });
  let o; try { o = JSON.parse(r.out.match(/RESULT (.*)/)[1]); } catch { return { pass: false, observed: `no result rc=${r.code} ${r.err.slice(0, 200)}` }; }
  const pass = o.A === 'open' && o.B !== 'open' && o.sh !== 'ran' && o.write !== 'written' && o.userHome !== 'listed';
  return { pass, observed: JSON.stringify(o) };
});

// Not run: these need the owner at the Mac.
cell('5.1', 'Apple events: a generated profile lets the broker reach Mail only', 'not run: needs the owner at the Mac', async () => ({
  pass: null, observed: 'not run', detail: 'needs the owner at the Mac: sends an Apple event, prompts for Automation consent, touches Mail',
}));
cell('5.2', 'launchd: macOS automation prompt for a gateway under launchd', 'not run: needs the owner at the Mac', async () => ({
  pass: null, observed: 'not run', detail: 'needs the owner at the Mac: the prompt appears only for a person at the Mac',
}));

// ---- Run ----------------------------------------------------------------------------------------------------------
const version = await run(SRT_BIN, ['--version'], { ms: 10000 });
console.log(`probe-sandbox-limits  node ${process.version}  srt ${version.out.trim() || '?'}  macOS ${(await run('/usr/bin/sw_vers', ['-productVersion'])).out.trim()}`);
console.log(`cells: ${cells.length}; expected for every cell: unknown`);
const rows = [];
for (const c of cells) {
  let r;
  try { r = await c.fn(); } catch (e) { r = { pass: false, observed: `error: ${e.message}` }; }
  const verdict = r.pass === null ? 'not run' : r.pass ? 'PASS' : 'FAIL';
  rows.push({ id: c.id, verdict, observed: r.observed, detail: r.detail || '', what: c.what, criterion: c.criterion });
  console.log(`${c.id.padEnd(4)} ${verdict.padEnd(8)} ${c.what}`);
  console.log(`     criterion: ${c.criterion}`);
  console.log(`     observed:  ${r.observed}${r.detail ? `   (${r.detail})` : ''}`);
}
cleanup();
rmSync(sockPath, { force: true });
for (const x of [A.server, B.server, unixSrv, v6, udpSrv, model.s, mcp.s]) x.close();
console.log('\nSUMMARY');
for (const r of rows) console.log(`${r.id}\t${r.verdict}\t${r.observed}`);
process.exit(0);
