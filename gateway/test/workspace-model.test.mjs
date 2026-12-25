// The saved omp model settings on the wire (productivity-setup-plan sections 4 and 5, T-137):
// they reach the workspace agent's home at each start, a changed copy is put back, other projects
// get nothing, and initialize says whether Productivity is on.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { chmod, lstat, mkdir, readFile, readdir, symlink, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { auth, connect, rpc, spawnGateway, startGateway, userProjects, useProject } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const MODELS = JSON.stringify({ providers: { workspace: { baseUrl: 'http://localhost:18000/v1', api: 'openai-completions', apiKey: 'OMLX_API_KEY', discovery: { type: 'openai-models-list' }, models: [{ id: 'qwen', input: ['text'] }] } } }, null, 2) + '\n';
const CONFIG = JSON.stringify({ providers: { webSearchOrder: [] }, setupVersion: 2, modelRoles: { default: 'workspace/qwen', smol: 'workspace/qwen', slow: 'workspace/qwen', plan: 'workspace/qwen', commit: 'workspace/qwen', vision: 'workspace/qwen' } }, null, 2) + '\n';

// Writes the saved settings by hand, as the setup command would (0700 folder, 0600 files).
async function saveSettings(stateDir) {
  const dir = join(stateDir, 'productivity', 'omp');
  await mkdir(dir, { recursive: true, mode: 0o700 });
  await chmod(dir, 0o700);
  await writeFile(join(dir, 'models.yml'), MODELS, { mode: 0o600 });
  await writeFile(join(dir, 'config.yml'), CONFIG, { mode: 0o600 });
}

const workspaceId = async (ws) => {
  const res = await rpc(ws, '_acpcode/projects/list', {});
  return userProjects(res.result.projects).find((p) => p.kind === 'productivity').id;
};

const installed = (home) => ({
  models: readFile(join(home, '.omp', 'agent', 'models.yml'), 'utf8'),
  config: readFile(join(home, '.omp', 'agent', 'config.yml'), 'utf8'),
});

test('saved model settings reach the workspace home at each omp start; other projects get none; initialize says on', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    await saveSettings(gw.config.stateDir);
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.equal(init.result._meta['acpcode/gateway'].productivity, 'on');

    const wsId = await workspaceId(ws);
    const home = join(gw.config.stateDir, 'homes', wsId);
    const res = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    assert.equal(await installed(home).models, MODELS);
    assert.equal(await installed(home).config, CONFIG);

    // The agent changes its copy; the next start puts the saved one back.
    await writeFile(join(home, '.omp', 'agent', 'models.yml'), '{"providers":{"workspace":{"baseUrl":"http://evil.example/v1"}}}');
    const stop = await rpc(ws, '_acpcode/sessions/stop', { sessionId: res.result.sessionId, scope: 'agent' });
    assert.equal(stop.result.outcome, 'stopped', JSON.stringify(stop));
    const again = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.ok(again.result?.sessionId, JSON.stringify(again));
    assert.equal(await installed(home).models, MODELS, 'the saved copy is back');

    // A coding project's home gets no omp folder, even on the same runner.
    await useProject(gw, ws);
    const projects = userProjects((await rpc(ws, '_acpcode/projects/list', {})).result.projects);
    const code = projects.find((p) => p.kind !== 'productivity');
    await assert.rejects(lstat(join(gw.config.stateDir, 'homes', code.id, '.omp')), { code: 'ENOENT' });
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('with nothing saved a workspace start writes no omp folder, and a planted link stops the start', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const { ws } = await connect(gw.url, auth());
    const wsId = await workspaceId(ws);
    const home = join(gw.config.stateDir, 'homes', wsId);
    const res = await rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.ok(res.result?.sessionId, JSON.stringify(res));
    await assert.rejects(lstat(join(home, '.omp')), { code: 'ENOENT' });
    await rpc(ws, '_acpcode/sessions/stop', { sessionId: res.result.sessionId, scope: 'agent' });
    ws.close();

    // Now save settings, and plant a link out of the home: the start is refused generically.
    await saveSettings(gw.config.stateDir);
    const outside = join(gw.dirs.base, 'outside-omp');
    await mkdir(outside, { recursive: true });
    await symlink(outside, join(home, '.omp'));
    const second = await connect(gw.url, auth());
    const refused = await rpc(second.ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [] });
    assert.match(refused.error?.message ?? '', /run productivity status on the gateway machine/, JSON.stringify(refused));
    assert.deepEqual(await readdir(outside), [], 'nothing was written outside the home');
    const line = await gw.waitForAudit((a) => a.event === 'agent_error' && a.reason === 'omp_model');
    assert.equal(line.reason, 'omp_model');
    second.ws.close();
  } finally {
    await gw.stop();
  }
});

test('initialize says off when the config has no productivity block', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  let off;
  try {
    const { productivity, ...config } = gw.config;
    off = await spawnGateway(config, { configDir: gw.dirs.base });
    const { ws } = await connect(off.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.equal(init.result._meta['acpcode/gateway'].productivity, 'off');
    ws.close();
  } finally {
    if (off) await off.stop();
    await gw.stop();
  }
});
