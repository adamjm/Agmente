// The productivity workspace on the wire (FR-52, D-138, T-49): one project of kind productivity,
// made at start from the config block and kept across restarts.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { auth, connect, rpc, spawnGateway, startGateway, userProjects } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const workspaces = async (url) => {
  const { ws } = await connect(url, auth());
  const res = await rpc(ws, '_acpcode/projects/list', {});
  ws.close();
  return userProjects(res.result.projects).filter((p) => p.kind === 'productivity');
};

test('the workspace is created once and survives a restart; without the block it stays and runs nothing', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  let second;
  try {
    const first = await workspaces(gw.url);
    assert.equal(first.length, 1);
    assert.equal(first[0].path, gw.dirs.workspace);
    assert.equal(first[0].runner, 'assistant');

    second = await spawnGateway(gw.config, { configDir: gw.dirs.base });
    assert.deepEqual((await workspaces(second.url)).map((p) => p.id), [first[0].id], 'no second workspace');
    await second.stop();

    const { productivity, ...off } = gw.config;
    second = await spawnGateway(off, { configDir: gw.dirs.base });
    const { ws } = await connect(second.url, auth());
    const res = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.equal(res.error?.code, -32602, JSON.stringify(res));
    assert.equal(second.spawned(), 0, 'no agent started for the stored workspace');
    ws.close();
  } finally {
    if (second) await second.stop();
    await gw.stop();
  }
});

