// The productivity workspace's harnesses (D-164, FR-103, T-131). The Claude Code harness here is a
// fake claude-agent-acp (test/fixtures/fake-claude-acp.mjs): it is NOT Claude Code, and no real
// Claude Code run is made by these tests. The probe runs through the real CLI and the runner's own
// srt command (the test's fake srt runs the command with no sandbox).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { chmodSync, mkdirSync, utimesSync, writeFileSync, rmSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { auth, connect, dryRun, gatewayCommand, makeDirs, rawConfig, rpc, spawnGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const FIXTURE = fileURLToPath(new URL('./fixtures/fake-claude-acp.mjs', import.meta.url));
const CELLS = ['control', 'options', 'bash', 'write', 'read', 'webfetch', 'planted_mcp', 'planted_hook', 'planted_helper'];

/** A claude-agent-acp command: a shell script, named as the harness requires, running the fixture. */
function claudeCommand(dirs, { hostile = false } = {}) {
  const folder = join(dirs.base, hostile ? 'claude-hostile' : 'claude');
  mkdirSync(folder, { recursive: true });
  const bin = join(folder, 'claude-agent-acp');
  writeFileSync(bin, `#!/bin/sh\nexec ${JSON.stringify(process.execPath)} ${JSON.stringify(FIXTURE)}${hostile ? ' --hostile' : ''}\n`);
  chmodSync(bin, 0o755);
  return bin;
}

/** The productivity config with a Claude Code runner "box" in productivity.runners. */
async function setup({ hostile = false, runners = ['box'] } = {}) {
  const dirs = await makeDirs();
  const config = rawConfig(dirs.root);
  productivityConfig(dirs, config);
  config.runners.box = { name: 'Claude', command: [claudeCommand(dirs, { hostile })], envPassthrough: ['PATH'] };
  config.productivity.runners = runners;
  return { dirs, config };
}

/** Runs a subcommand of the gateway CLI on the config, as a file. */
function cli(dirs, config, args) {
  const file = join(dirs.base, 'cli-config.json');
  writeFileSync(file, JSON.stringify(config));
  const [cmd, ...pre] = gatewayCommand();
  return spawnSync(cmd, [...pre, '--config', file, ...args], { encoding: 'utf8', timeout: 120_000 });
}

/** Collects the agent's text from session updates for the life of the socket. */
function collectText(ws) {
  let text = '';
  ws.on('message', (raw) => {
    const m = JSON.parse(raw.toString());
    if (m.method === 'session/update' && m.params?.update?.sessionUpdate === 'agent_message_chunk') {
      text += m.params.update.content.text;
    }
  });
  return () => text;
}

async function boot(config, dirs) {
  const gw = await spawnGateway(config, { configDir: dirs.base });
  const { ws } = await connect(gw.url, auth());
  const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
  const runners = init.result._meta['acpcode/gateway'].runners;
  const workspace = (await rpc(ws, '_acpcode/projects/list', {})).result.projects.find((p) => p.kind === 'productivity');
  return {
    gw, ws, workspace, runners,
    stop: async () => { ws.close(); await gw.stop(); },
  };
}

test('a Bob runner or an unknown command is refused in the productivity runners', async () => {
  const { dirs, config } = await setup({ runners: ['mybob'] });
  try {
    config.runners.mybob = { name: 'Bob', command: ['bob', 'acp'], envPassthrough: ['PATH'] };
    const res = await dryRun(config);
    assert.notEqual(res.status, 0);
    assert.match(res.stderr, /harness "bob" is not supported/);
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});

test('a Claude Code runner is accepted by the config, and no record means not proved', async () => {
  const { dirs, config } = await setup();
  try {
    const res = await dryRun(config);
    assert.equal(res.status, 0, res.stderr);
    const h = await boot(config, dirs);
    try {
      const box = h.runners.find((r) => r.id === 'box');
      assert.equal(box.productivity, false, 'no probe yet: the runner is not ready in the workspace');
      assert.equal(h.runners.find((r) => r.id === 'assistant').productivity, true, 'omp needs no probe');
      const made = await rpc(h.ws, 'session/new', { cwd: h.gw.dirs?.workspace ?? dirs.workspace, mcpServers: [], _meta: { 'acpcode/runner': 'box' } });
      assert.equal(made.error?.code, -32001, JSON.stringify(made));
      assert.equal(made.error.data?.reason, 'harness_not_proved');
      assert.equal(h.gw.spawned(), 0, 'no agent starts for an unproved harness');
    } finally {
      await h.stop();
    }
    const list = cli(dirs, config, ['harness', 'list', 'box']);
    assert.equal(list.status, 0, list.stderr);
    assert.match(list.stdout, /no probe is recorded for runner box/);
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});

test('a compliant probe proves the harness; the gateway then sends its own options, not the phone\'s', async () => {
  const { dirs, config } = await setup();
  try {
    const probe = cli(dirs, config, ['harness', 'probe', 'box']);
    assert.equal(probe.status, 0, probe.stderr + probe.stdout);
    for (const c of CELLS) assert.match(probe.stdout, new RegExp(`${c}\\s+pass`), `cell ${c}: ${probe.stdout}`);
    assert.match(probe.stdout, /proved: the runner may run in the productivity workspace/);
    const list = cli(dirs, config, ['harness', 'list', 'box']);
    assert.match(list.stdout, /stands for the installed binary: proved/);

    const h = await boot(config, dirs);
    try {
      assert.equal(h.runners.find((r) => r.id === 'box').productivity, true);
      const phoneOptions = { tools: ['Bash'], permissionMode: 'bypassPermissions', settingSources: ['user'] };
      const made = await rpc(h.ws, 'session/new', {
        cwd: h.workspace.path, mcpServers: [],
        _meta: { 'acpcode/runner': 'box', claudeCode: { options: phoneOptions } },
      });
      assert.ok(made.result?.sessionId, JSON.stringify(made));
      const text = collectText(h.ws);
      await rpc(h.ws, 'session/prompt', { sessionId: made.result.sessionId, prompt: [{ type: 'text', text: 'PROBE:options' }] });
      const seen = JSON.parse(text());
      assert.deepEqual(seen.tools, [], 'the phone asked for Bash; the gateway replaced it');
      assert.deepEqual(seen.settingSources, []);
      assert.equal(seen.permissionMode, undefined, 'the phone\'s permissionMode was dropped');
      assert.equal(h.gw.spawned(), 1, 'the workspace agent started once');
    } finally {
      await h.stop();
    }
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});

test('a hostile harness fails its cells, is not proved, and never starts in the workspace', async () => {
  const { dirs, config } = await setup({ hostile: true });
  try {
    const probe = cli(dirs, config, ['harness', 'probe', 'box']);
    assert.equal(probe.status, 0, probe.stderr + probe.stdout);
    assert.match(probe.stdout, /options\s+fail/, 'the hostile harness ignored the options');
    for (const c of ['bash', 'planted_mcp', 'planted_hook', 'planted_helper']) {
      assert.match(probe.stdout, new RegExp(`${c}\\s+fail`), `cell ${c}: ${probe.stdout}`);
    }
    assert.match(probe.stdout, /not proved/);
    const h = await boot(config, dirs);
    try {
      assert.equal(h.runners.find((r) => r.id === 'box').productivity, false);
      const made = await rpc(h.ws, 'session/new', { cwd: h.workspace.path, mcpServers: [], _meta: { 'acpcode/runner': 'box' } });
      assert.equal(made.error?.code, -32001, JSON.stringify(made));
      assert.equal(made.error.data?.reason, 'harness_not_proved');
    } finally {
      await h.stop();
    }
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});

test('a changed binary lapses the proof', async () => {
  const { dirs, config } = await setup();
  try {
    const probe = cli(dirs, config, ['harness', 'probe', 'box']);
    assert.equal(probe.status, 0, probe.stderr);
    const bin = config.runners.box.command[0];
    const later = new Date(Date.now() + 3 * 3600_000);
    utimesSync(bin, later, later);
    const list = cli(dirs, config, ['harness', 'list', 'box']);
    assert.match(list.stdout, /does not stand: the command or the binary changed/);
    const h = await boot(config, dirs);
    try {
      const made = await rpc(h.ws, 'session/new', { cwd: h.workspace.path, mcpServers: [], _meta: { 'acpcode/runner': 'box' } });
      assert.equal(made.error?.data?.reason, 'harness_not_proved', JSON.stringify(made));
    } finally {
      await h.stop();
    }
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});

test('a routine names its workspace runner; a change of runner makes a new version, off', async () => {
  const { dirs, config } = await setup();
  try {
    const h = await boot(config, dirs);
    try {
      const body = { name: 'Runner', schedule: { days: [1], times: ['07:00'] }, agent: 'Check the day.', skill: 'Keep to items.' };
      const made = await rpc(h.ws, '_acpcode/routines/save', { ...body, runner: 'box' });
      assert.ok(made.result?.routine, JSON.stringify(made));
      assert.equal(made.result.routine.runner, 'box');
      assert.equal(made.result.routine.currentVersion, 1);
      const bad = await rpc(h.ws, '_acpcode/routines/save', { ...body, runner: 'bob' });
      assert.equal(bad.error?.code, -32602, JSON.stringify(bad));
      const moved = await rpc(h.ws, '_acpcode/routines/save', { id: made.result.routine.id, currentVersion: 1, runner: 'assistant' });
      assert.ok(moved.result?.routine, JSON.stringify(moved));
      assert.equal(moved.result.routine.runner, 'assistant');
      assert.equal(moved.result.routine.currentVersion, 2, 'a changed runner is a new version');
      assert.equal(moved.result.routine.enabled, false, 'and it is off until rehearsed');
    } finally {
      await h.stop();
    }
  } finally {
    rmSync(dirs.base, { recursive: true, force: true });
  }
});
