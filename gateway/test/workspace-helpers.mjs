// The config of a gateway with a productivity block, for the workspace wire tests. The productivity
// area needs runner.kind "srt" and runners whose command is exactly [omp, "acp"]. Both programs here
// are stand-ins in <base>/bin, outside the roots and the state folder: `srt` only runs the command
// after "--" (no sandbox), and `omp` runs the fake agent. So these tests check the gateway's rules,
// not the sandbox.
import { chmodSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { FAKE_AGENT, hashToken } from './helpers.mjs';

export const INTENT_TOKEN = 'intent-token-abcdefghijklmnop';
const PASS = ['PATH', 'ACPCODE_TEST_RECORD_DIR'];
// A loopback port for the proxy. Gateways run in parallel test files, so a fixed port would clash.
const proxyPort = () => 20000 + Math.floor(Math.random() * 40000);
const q = (s) => `'${s.replaceAll("'", "'\\''")}'`;

function script(path, body) {
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
}

/** configFn for startGateway. It sets dirs.workspace and dirs.bin. */
export function productivityConfig(dirs, config) {
  dirs.bin = join(dirs.base, 'bin');
  dirs.workspace = join(dirs.root, 'assistant');
  mkdirSync(dirs.bin, { recursive: true });
  mkdirSync(dirs.workspace, { recursive: true });
  script(join(dirs.bin, 'srt'), 'while [ "$1" != "--" ]; do shift; done\nshift\nexec "$@"');
  // The stand-in answers --version as omp 19.x: the gateway refuses any other version (D-146).
  script(join(dirs.bin, 'omp'), `if [ "$1" = "--version" ]; then echo 19.8.11; exit 0; fi\nexec ${q(process.execPath)} ${q(FAKE_AGENT)}`);
  const omp = { command: [join(dirs.bin, 'omp'), 'acp'], envPassthrough: PASS };
  delete config.agent;
  config.runners = {
    bob: { command: [process.execPath, FAKE_AGENT], envPassthrough: PASS },
    assistant: omp,
    'assistant-shell': omp,
  };
  config.defaultRunner = 'bob';
  config.runner = { kind: 'srt', srt: join(dirs.bin, 'srt'), allowedDomains: ['example.test'], allowLocalBinding: true };
  config.productivity = {
    workspace: dirs.workspace, runner: 'assistant', shellRunner: 'assistant-shell', proxyPort: proxyPort(),
    timezone: 'Europe/London', workingHours: ['09:00', '18:00'], earlyBefore: '08:30',
    refreshSeconds: 900, proposalRetentionDays: 7,
  };
  config.tokens.push({ id: 'shortcut', identity: 'owner', sha256: hashToken(INTENT_TOKEN), scope: 'intent' });
}
