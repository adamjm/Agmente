// One gateway, runners of two isolation kinds (D-167, FR-102, T-130). The shared block is the host
// runner; the runner "box" carries its own block for podman, run with fixtures/fake-podman.mjs. The
// test shows: the dry run prints each kind; initialize gives each runner its isolation and whether
// it may run in the workspace; a session on "box" starts under podman, and one on the default
// runner does not.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { mkdtemp } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { auth, connect, dryRun, FAKE_AGENT, rpc, startGateway, useProject } from './helpers.mjs';

const FAKE_PODMAN = fileURLToPath(new URL('./fixtures/fake-podman.mjs', import.meta.url));

/** A gateway whose default runner is the host and whose "box" runner is podman through its own block. */
async function gateway() {
  const podmanDir = await mkdtemp(join(tmpdir(), 'acpcode-kinds-'));
  const gw = await startGateway({}, {
    configFn: (dirs, config) => {
      delete config.agent; // the runners form and the agent block cannot be mixed
      config.defaultRunner = 'bob';
      config.runners = {
        bob: { command: [process.execPath, FAKE_AGENT], envPassthrough: ['PATH'] },
        box: {
          command: [process.execPath, FAKE_AGENT],
          envPassthrough: ['PATH'],
          image: 'fake-image:1',
          runner: { kind: 'podman', podman: FAKE_PODMAN },
        },
      };
    },
    env: { FAKE_PODMAN_DIR: podmanDir },
  });
  gw.podmanDir = podmanDir;
  return gw;
}

/** The fake podman's log: every start, exit and removal it saw. */
function podmanLog(gw) {
  const file = join(gw.podmanDir, 'log.jsonl');
  return existsSync(file) ? readFileSync(file, 'utf8').trim().split('\n').filter(Boolean).map((l) => JSON.parse(l)) : [];
}

test('the dry run prints the kind of each runner', async () => {
  const gw = await gateway();
  try {
    const { status, stdout } = await dryRun(gw.config);
    assert.equal(status, 0, stdout);
    const summary = JSON.parse(stdout.slice(0, stdout.lastIndexOf('}') + 1));
    const kinds = Object.fromEntries(summary.runners.map((r) => [r.id, r.kind]));
    assert.deepEqual(kinds, { bob: 'host', box: 'podman' });
  } finally {
    await gw.stop();
  }
});

test('initialize gives each runner its isolation and workspace eligibility', async () => {
  const gw = await gateway();
  try {
    const { ws } = await connect(gw.url, auth());
    const r = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    const runners = r.result._meta['acpcode/gateway'].runners;
    const byId = Object.fromEntries(runners.map((x) => [x.id, x]));
    assert.equal(byId.bob.isolation, 'none');
    assert.equal(byId.box.isolation, 'container');
    assert.equal(byId.bob.productivity, false, 'the host runner may not run in the workspace');
    assert.equal(byId.box.productivity, false, 'a podman runner may not run in the workspace');
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('a session on the podman runner starts a container; the default runner starts none', async () => {
  const gw = await gateway();
  try {
    const { ws } = await connect(gw.url, auth());
    const { project } = await useProject(gw, ws);
    const before = podmanLog(gw).filter((e) => e.event === 'start').length;

    const onHost = await rpc(ws, 'session/new', { cwd: project.path, mcpServers: [] });
    assert.ok(onHost.result?.sessionId, JSON.stringify(onHost));
    assert.equal(podmanLog(gw).filter((e) => e.event === 'start').length, before, 'the host session starts no container');

    const onBox = await rpc(ws, 'session/new', { cwd: project.path, mcpServers: [], _meta: { 'acpcode/runner': 'box' } });
    assert.ok(onBox.result?.sessionId, JSON.stringify(onBox));
    const starts = podmanLog(gw).filter((e) => e.event === 'start');
    assert.equal(starts.length, before + 1, 'the podman session starts one container');
    assert.equal(starts.at(-1).name.endsWith('-box'), true, `a container of another runner is named for it: ${starts.at(-1).name}`);
    ws.close();
  } finally {
    await gw.stop();
  }
});
