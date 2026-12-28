// No shortcut reaches the productivity workspace (FR-59, D-142, T-55): each path is refused or
// hidden, on the wire.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { auth, connect, dryRun, rpc, startGateway, userProjects } from './helpers.mjs';
import { callTool, freePort, grantToken, PUBLIC_ORIGIN } from './connector-helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

async function boot(overrides = {}) {
  const recDir = { path: '' };
  const env = {};
  const gw = await startGateway(overrides, {
    env,
    configFn: (dirs, config) => {
      recDir.path = join(dirs.base, 'rec');
      env.ACPCODE_TEST_RECORD_DIR = recDir.path;
      productivityConfig(dirs, config);
    },
  });
  const { ws } = await connect(gw.url, auth());
  const list = await rpc(ws, '_acpcode/projects/list', {});
  const workspace = list.result.projects.find((p) => p.kind === 'productivity');
  const calls = () => {
    const file = join(recDir.path, 'calls.jsonl');
    return existsSync(file) ? readFileSync(file, 'utf8').trim().split('\n').map((l) => JSON.parse(l)) : [];
  };
  const newSession = async (params = {}) => rpc(ws, 'session/new', { cwd: gw.dirs.workspace, mcpServers: [], ...params });
  return { gw, ws, workspace, calls, newSession, stop: async () => { ws.close(); await gw.stop(); } };
}

const refused = (res, code, reason) => {
  assert.equal(res.error?.code, code, JSON.stringify(res));
  if (reason) assert.equal(res.error.data?.reason, reason, JSON.stringify(res));
};

test('other runners and auto-approve are refused; a phone MCP list is ignored and counted; no request reaches an agent', async () => {
  const h = await boot();
  try {
    refused(await h.newSession({ _meta: { 'acpcode/runner': 'bob' } }), -32602);
    assert.equal(h.gw.spawned(), 0, 'no agent started');
    // A phone list is removed before routing and counted, not refused (D-178): the session starts with the proxy only.
    const phone = await h.newSession({ mcpServers: [{ name: 'x', command: '/bin/x', args: [], env: [] }] });
    assert.ok(phone.result?.sessionId, JSON.stringify(phone));
    assert.equal(h.gw.audit.find((l) => l.event === 'mcp_phone_ignored')?.reason, 'count=1');
    refused(await h.newSession({ _meta: { 'acpcode/autoApprove': true } }), -32003);
    refused(await rpc(h.ws, '_acpcode/projects/setAutoApprove', { projectId: h.workspace.id, enabled: true }), -32601); // the project switch is gone (D-179)

    const made = await h.newSession();
    const sid = made.result?.sessionId;
    assert.ok(sid, JSON.stringify(made));
    refused(await rpc(h.ws, '_acpcode/sessions/setAutoApprove', { sessionId: sid, enabled: true }), -32001, 'productivity');
    // Off is what a workspace session always is, so asking for it succeeds and changes nothing.
    for (const enabled of [false, null]) {
      const off = await rpc(h.ws, '_acpcode/sessions/setAutoApprove', { sessionId: sid, enabled });
      assert.deepEqual(off.result, { sessionId: sid, enabled: false, effective: false }, JSON.stringify(off));
    }
    refused(await rpc(h.ws, '_acpcode/mcp/servers/setEnabled', { sessionId: sid, ids: [] }), -32001, 'productivity');
    // The workspace agent gets exactly one MCP server: the gateway proxy (FR-53, D-139). It has no list.
    const sent = h.calls().filter((c) => c.method === 'session/new').map((c) => c.params.mcpServers);
    // Two sessions were made (the one with a phone list, and this one); no refused request reached the agent.
    assert.equal(sent.length, 2);
    for (const list of sent) assert.deepEqual(list.map((s) => [s.name, s.type]), [['gw', 'http']]);
    assert.match(sent.at(-1)[0].url, /^http:\/\/localhost:\d+\/mcp$/, "the agent must be given localhost (D-122)");
  } finally {
    await h.stop();
  }
});

test('writes into the workspace are refused, under a case variant of its path too', async () => {
  const h = await boot();
  try {
    const projectId = h.workspace.id;
    for (const [method, params] of [
      ['_acpcode/skills/put', { projectId, scope: 'project', name: 'a', content: 'x' }],
      ['_acpcode/skills/delete', { projectId, scope: 'project', name: 'a' }],
      ['_acpcode/files/upload', { projectId, path: 'a.txt', contentBase64: 'eA==' }],
      ['_acpcode/git/push', { projectId, credentialId: '0'.repeat(12), confirm: true }],
    ]) {
      refused(await rpc(h.ws, method, params), -32001, 'productivity');
    }
    assert.equal(existsSync(join(h.gw.dirs.workspace, 'a.txt')), false);
    assert.equal(existsSync(join(h.gw.dirs.workspace, '.bob')), false);
    refused(await rpc(h.ws, '_acpcode/projects/createWorktree', { projectId }), -32602);
    for (const path of [h.gw.dirs.workspace, join(h.gw.dirs.root, 'ASSISTANT'), h.gw.dirs.root]) {
      const res = await rpc(h.ws, '_acpcode/projects/create', { name: 'code', path });
      refused(res, -32602);
    }
    const after = await rpc(h.ws, '_acpcode/projects/list', {});
    assert.deepEqual(userProjects(after.result.projects).map((p) => p.id), [projectId]);
  } finally {
    await h.stop();
  }
});

test('an intent token neither sees the workspace nor starts or continues a session in it', async () => {
  const h = await boot();
  try {
    const made = await h.newSession();
    const sid = made.result.sessionId;
    const { ws } = await connect(h.gw.url, auth(INTENT_TOKEN));
    const states = [];
    ws.on('message', (d) => {
      const msg = JSON.parse(d.toString());
      if (msg.method === '_acpcode/project/state') states.push(msg.params.projectId);
    });
    const list = await rpc(ws, '_acpcode/projects/list', {});
    assert.equal(list.result.projects.some((p) => p.id === h.workspace.id), false);
    const prompt = [{ type: 'text', text: 'hello' }];
    refused(await rpc(ws, 'session/new', { cwd: h.gw.dirs.workspace }), -32003);
    refused(await rpc(ws, '_acpcode/sessions/create', { cwd: h.gw.dirs.workspace, prompt }), -32003);
    refused(await rpc(ws, '_acpcode/sessions/prompt', { sessionId: sid, prompt }), -32003);
    refused(await rpc(ws, 'session/prompt', { sessionId: sid, prompt }), -32003);
    assert.equal(states.includes(h.workspace.id), false, 'no workspace state for this token');
    assert.equal(h.calls().filter((c) => c.method === 'session/prompt').length, 0);
    ws.close();
  } finally {
    await h.stop();
  }
});

test('a connector grant for all projects neither lists nor reaches the workspace', async () => {
  const connectorPort = await freePort();
  const h = await boot({
    connector: { enabled: true, port: connectorPort, publicOrigin: PUBLIC_ORIGIN, allowedOrigins: ['https://claude.ai'], pairingTimeoutSeconds: 3 },
  });
  try {
    const made = await h.newSession();
    const sid = made.result.sessionId;
    const gw = { ...h.gw, connectorPort, connectorUrl: `http://127.0.0.1:${connectorPort}` };
    const { token } = await grantToken(gw, h.ws, { projects: 'all' });
    for (const [tool, args] of [['list_projects', {}], ['list_sessions', {}], ['list_sessions', { projectId: h.workspace.id }]]) {
      const text = JSON.stringify(await callTool(gw, token, tool, args));
      assert.equal(text.includes(sid) || text.includes(h.workspace.id), false, `${tool} shows the workspace: ${text}`);
    }
    for (const [tool, args] of [['get_context', { sessionId: sid }], ['send_prompt', { sessionId: sid, text: 'hello' }]]) {
      const res = await callTool(gw, token, tool, args);
      assert.equal(res.isError, true, JSON.stringify(res));
    }
    assert.equal(h.calls().filter((c) => c.method === 'session/prompt').length, 0);
  } finally {
    await h.stop();
  }
});

test('initialize marks the shell runner as the shell of the productivity runner (simplify 5, D-179)', async () => {
  const h = await boot();
  try {
    const init = await rpc(h.ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    const gwMeta = init.result._meta['acpcode/gateway'];
    const byId = Object.fromEntries(gwMeta.runners.map((r) => [r.id, r]));
    assert.equal(byId['assistant-shell'].shellOf, 'assistant', 'the shell runner names its agent');
    assert.equal(byId.assistant.shellOf, undefined, 'the productivity runner is no shell');
    assert.equal(byId.bob.shellOf, undefined, 'another agent is no shell');
    assert.equal(gwMeta.defaultRunner, 'bob', 'the default is never the shell runner');
  } finally {
    await h.stop();
  }
});

// A version 1 file may name the shell runner as the default. It started before D-179, so it starts
// now, with the productivity runner as the default, and says so once.
test('a config whose defaultRunner is the shell runner starts, offers the other runner, and audits it', async () => {
  const gw = await startGateway({}, {
    configFn: (dirs, config) => {
      productivityConfig(dirs, config);
      config.defaultRunner = 'assistant-shell';
    },
  });
  try {
    const { ws } = await connect(gw.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.equal(init.result._meta['acpcode/gateway'].defaultRunner, 'assistant');
    const notes = gw.audit.filter((a) => a.event === 'config_ignored' && a.reason.includes('defaultRunner'));
    assert.equal(notes.length, 1, 'one audit line');
    const run = await dryRun(gw.config);
    assert.equal(run.status, 0, run.stderr);
    assert.match(run.stdout, /"defaultRunner": "assistant"/);
    assert.match(run.stdout, /defaultRunner \\?"assistant-shell/, 'the dry run says what it replaced');
    ws.close();
  } finally {
    await gw.stop();
  }
});
