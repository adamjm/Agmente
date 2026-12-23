#!/usr/bin/env node
// Probe (productivity plan, task 10.3): what can a process under srt reach on this Mac?
//   SRT_BIN=<srt> node probe-proxy-reach.mjs
// Starts two throwaway HTTP servers on 127.0.0.1 (the "proxy" and "another local program") and one on a
// Unix socket, then tries each from inside the sandbox with the settings named. Uses /usr/bin/curl.
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const { SRT_BIN } = process.env;
if (!SRT_BIN) { console.error('set SRT_BIN'); process.exit(2); }
const root = realpathSync(mkdtempSync('/tmp/reach-')); // short: a Unix socket path must be under 104 bytes
const hit = [];
const serve = (name, where) => new Promise((resolve) => {
  const s = createServer((_q, res) => { hit.push(name); res.end('ok'); });
  s.listen(where, () => resolve(s));
});
const proxy = await serve('proxy', 0);
const other = await serve('other', 0);
const sock = join(root, 's');
const unix = await serve('unix', sock);

const targets = {
  'proxy, direct': ['--noproxy', '*', `http://127.0.0.1:${proxy.address().port}/`],
  'proxy, via srt': ['--noproxy', '', `http://localhost:${proxy.address().port}/`],
  'other local program, direct': ['--noproxy', '*', `http://127.0.0.1:${other.address().port}/`],
  'other local program, via srt': ['--noproxy', '', `http://localhost:${other.address().port}/`],
  'unix socket': ['--unix-socket', sock, 'http://localhost/'],
};
const settings = {
  'no local binding': { allowedDomains: [] },
  'allowLocalBinding': { allowedDomains: [], allowLocalBinding: true },
  'allow localhost domain': { allowedDomains: ['localhost'] },
  'allowUnixSockets': { allowedDomains: [], allowUnixSockets: [sock] },
};

const curl = (file, args) => new Promise((resolve) => {
  const c = spawn(SRT_BIN, ['-s', file, '--', '/usr/bin/curl', '-s', '-m', '5', '-o', '/dev/null', '-w', '%{http_code}', ...args], { cwd: root });
  let out = ''; let err = '';
  c.stdout.on('data', (d) => (out += d)); c.stderr.on('data', (d) => (err += d));
  c.on('close', (code) => resolve({ code, out, err }));
});

for (const [sname, network] of Object.entries(settings)) {
  const file = join(root, 'settings.json');
  writeFileSync(file, JSON.stringify({ network: { deniedDomains: [], ...network }, filesystem: { denyRead: [], allowWrite: [root], denyWrite: [] } }));
  for (const [tname, args] of Object.entries(targets)) {
    hit.length = 0;
    const r = await curl(file, args);
    console.log(`${sname.padEnd(24)} ${tname.padEnd(30)} ${hit.length ? 'REACHED' : 'blocked'}  http=${r.out} exit=${r.code}`);
  }
}
proxy.close(); other.close(); unix.close();
rmSync(root, { recursive: true, force: true });
