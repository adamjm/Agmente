// The tool rules and the productivity info on the wire (plan 11.1, FR-55, FR-58, D-140, D-142).
// A fake MCP server is registered and synced with the admin command, as the Mac admin does. The
// phone-side methods are full-scope only; the intent token gets -32003. The URL and the server's
// command never appear in any answer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { auth, connect, gatewayCommand, rpc, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

// A fake MCP server with two tools.
async function fakeMCP() {
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const msg = JSON.parse(body);
    if (msg.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let result;
    if (msg.method === 'initialize') {
      result = { protocolVersion: '2025-11-25', capabilities: { tools: {} }, serverInfo: { name: 'fake-mail', version: '1' } };
    } else if (msg.method === 'tools/list') {
      const tool = (name) => ({ name, description: `${name} does a thing`, inputSchema: { type: 'object', properties: {} } });
      result = { tools: [tool('read_mail'), tool('send_mail')] };
    } else {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${srv.address().port}/mcp`, close: () => new Promise((r) => srv.close(r)) };
}

// The admin command, run against the gateway's own config file.
function admin(gw, args, stdin = '') {
  const [cmd, ...pre] = gatewayCommand();
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, [...pre, '--config', join(gw.dirs.base, 'config.json'), ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => (stdout += d));
    child.stderr.on('data', (d) => (stderr += d));
    child.on('error', reject);
    child.on('close', (code) => {
      if (code !== 0) reject(new Error(`${args.join(' ')} failed (${code}): ${stderr}`));
      else resolve(stdout);
    });
    if (stdin) child.stdin.end(stdin);
    else child.stdin.end(); // a command that reads no input may be gone already
  });
}

// Registers the fake server, syncs its catalogue and returns its id and the reviewed hashes.
async function seed(gw, mcp) {
  const id = JSON.parse(await admin(gw, ['mcp-server', 'put'], JSON.stringify({ name: 'mail', transport: 'http', url: mcp.url, defaultEnabled: true, signInHelp: 'Sign in on the Mac' }))).id;
  await admin(gw, ['mcp-server', 'sync', id]);
  const listing = await admin(gw, ['tool-rule', 'list', id]);
  const reviewed = (tool) => listing.split('\n').find((l) => l.includes(`"${tool}"`)).match(/schema=(\S+)/)[1];
  return { id, reviewed };
}

const withGateway = (fn) => async () => {
  const mcp = await fakeMCP();
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    await fn({ gw, mcp });
  } finally {
    await gw.stop();
    await mcp.close();
  }
};

test('without a productivity block the rules methods are method-not-found', async () => {
  const gw = await startGateway({});
  try {
    const { ws } = await connect(gw.url, auth());
    for (const method of ['_acpcode/productivity/info', '_acpcode/mcp/rules/list']) {
      const res = await rpc(ws, method, {});
      assert.equal(res.error?.code, -32601, JSON.stringify(res));
    }
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('the extension "productivity" is listed only when the block is configured', async () => {
  const off = await startGateway({});
  try {
    const { ws } = await connect(off.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.equal(init.result._meta['acpcode/gateway'].extensions.includes('productivity'), false);
    ws.close();
  } finally {
    await off.stop();
  }
  const on = await startGateway({}, { configFn: productivityConfig });
  try {
    const { ws } = await connect(on.url, auth());
    const init = await rpc(ws, 'initialize', { protocolVersion: 1, clientCapabilities: {} });
    assert.equal(init.result._meta['acpcode/gateway'].extensions.includes('productivity'), true);
    ws.close();
  } finally {
    await on.stop();
  }
});

test('a token that is not full scope is refused with -32003 on every rules method', withGateway(async ({ gw }) => {
  const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
  for (const method of ['_acpcode/productivity/info', '_acpcode/mcp/rules/list', '_acpcode/mcp/rules/get', '_acpcode/mcp/rules/set']) {
    const res = await rpc(ws, method, { serverId: '0'.repeat(32), revision: 0, tools: [] });
    assert.equal(res.error?.code, -32003, `${method}: ${JSON.stringify(res)}`);
  }
  ws.close();
}));

// One choice per tool (D-178): off, ask or allow. A new tool asks. Allow needs the reason the owner
// chose it for (reads or undoable), and a sending tool can never be allowed. Replaced the old rule,
// class and reversible fields: the contract changed, so these expectations changed with it.
test('rules: listing, reading, choosing, the revision and the send rule; no URL in any answer', withGateway(async ({ gw, mcp }) => {
  const { id, reviewed } = await seed(gw, mcp);
  // Only the host sets a tool's class (the wire carries no class, D-178): the owner classes the sending tool as send.
  await admin(gw, ['tool-rule', 'set', id, 'send_mail', '--rule', 'asks', '--class', 'send', '--reviewed', reviewed('send_mail')]);
  const { ws } = await connect(gw.url, auth());

  // Every tool starts as ask, and each new one counts as new.
  const list = await rpc(ws, '_acpcode/mcp/rules/list', {});
  const server = list.result.servers.find((s) => s.id === id);
  assert.ok(server, JSON.stringify(list));
  assert.equal(server.name, 'mail');
  assert.equal(server.signInHelp, 'Sign in on the Mac');
  // send_mail was reviewed by the host command above, so only read_mail is new.
  assert.deepEqual(server.counts, { allow: 0, ask: 2, off: 0, new: 1 });
  assert.deepEqual(server.usedBy, []);
  assert.equal(JSON.stringify(list).includes('127.0.0.1'), false, 'no server URL in the list');

  const got = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: id });
  // The host command above moved the revision once; the owner's reads and writes use what was read.
  const rev = got.result.revision;
  assert.equal(rev, 1);
  const read = got.result.tools.find((t) => t.name === 'read_mail');
  assert.equal(read.choice, 'ask');
  assert.equal(read.isNew, true);
  assert.equal(read.canAllow, true);
  assert.equal(read.schemaHash, reviewed('read_mail'));
  assert.equal(read.description, 'read_mail does a thing');
  assert.equal(got.result.tools.find((t) => t.name === 'send_mail').canAllow, false, 'a sending tool cannot be allowed');

  // Allow without the reason the owner chose is refused.
  const noReason = await rpc(ws, '_acpcode/mcp/rules/set', { serverId: id, revision: rev, tools: [{ name: 'read_mail', choice: 'allow', reviewedHash: reviewed('read_mail') }] });
  assert.equal(noReason.error?.data?.reason, 'needs_reason', JSON.stringify(noReason));

  // Allow without the hash of what was read is refused.
  const unseen = await rpc(ws, '_acpcode/mcp/rules/set', { serverId: id, revision: rev, tools: [{ name: 'read_mail', choice: 'allow', because: 'reads' }] });
  assert.equal(unseen.error?.data?.reason, 'review_required', JSON.stringify(unseen));
  assert.equal(JSON.stringify(got).includes(mcp.url), false, 'no server URL in the rules');

  // A sending tool cannot be allowed, whatever the reason.
  const send = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: rev, tools: [{ name: 'send_mail', choice: 'allow', because: 'reads', reviewedHash: reviewed('send_mail') }],
  });
  assert.equal(send.error?.code, -32001, JSON.stringify(send));
  assert.equal(send.error.data.reason, 'send_cannot_run');

  // A stale revision is refused and changes nothing.
  const stale = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: 7, tools: [{ name: 'read_mail', choice: 'allow', because: 'reads', reviewedHash: reviewed('read_mail') }],
  });
  assert.equal(stale.error?.code, -32001);
  assert.equal(stale.error.data.reason, 'stale_revision');

  // An unknown tool is a parameter error.
  const ghost = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: rev, tools: [{ name: 'ghost', choice: 'off' }],
  });
  assert.equal(ghost.error?.code, -32602);
  assert.equal(ghost.error.data.reason, 'unknown_tool');

  // A reviewed read tool may be allowed for reads. The revision goes up by one.
  const set = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: rev, tools: [{ name: 'read_mail', choice: 'allow', because: 'reads', reviewedHash: reviewed('read_mail') }],
  });
  assert.equal(set.error, undefined, JSON.stringify(set));
  assert.equal(set.result.revision, rev + 1, 'the saved batch moves the revision by one');

  const after = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: id });
  assert.equal(after.result.revision, rev + 1);
  const readAfter = after.result.tools.find((t) => t.name === 'read_mail');
  assert.equal(readAfter.choice, 'allow');
  assert.equal(readAfter.isNew, false, 'a reviewed tool is no longer new');
  const list2 = await rpc(ws, '_acpcode/mcp/rules/list', {});
  const s2 = list2.result.servers.find((s) => s.id === id);
  assert.deepEqual(s2.counts, { allow: 1, ask: 1, off: 0, new: 0 });

  // A set with the revision read before it is now stale.
  const again = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: 0, tools: [{ name: 'send_mail', choice: 'ask', reviewedHash: reviewed('send_mail') }],
  });
  assert.equal(again.error?.data?.reason, 'stale_revision');

  // An unknown server is a parameter error.
  const none = await rpc(ws, '_acpcode/mcp/rules/get', { serverId: 'f'.repeat(32) });
  assert.equal(none.error?.code, -32602);
  ws.close();
}));

test('a rule set with a reviewed hash that is not the current one is refused', withGateway(async ({ gw, mcp }) => {
  const { id } = await seed(gw, mcp);
  const { ws } = await connect(gw.url, auth());
  const res = await rpc(ws, '_acpcode/mcp/rules/set', {
    serverId: id, revision: 0, tools: [{ name: 'read_mail', choice: 'allow', because: 'reads', reviewedHash: 'a'.repeat(64) }],
  });
  assert.equal(res.error?.code, -32001, JSON.stringify(res));
  assert.equal(res.error.data.reason, 'changed');
  ws.close();
}));

test('productivity info: the workspace, its runners, and the counts', withGateway(async ({ gw }) => {
  const { ws } = await connect(gw.url, auth());
  const res = await rpc(ws, '_acpcode/productivity/info', {});
  assert.equal(res.error, undefined, JSON.stringify(res));
  const info = res.result;
  assert.equal(info.workspace.path, gw.dirs.workspace);
  assert.ok(info.workspace.projectId);
  assert.equal(info.runner, 'assistant');
  assert.equal(info.shellRunner, 'assistant-shell');
  assert.equal(info.timezone, 'Europe/London');
  assert.deepEqual(info.workingHours, ['09:00', '18:00']);
  assert.deepEqual(info.counts, { approvals: 0, openTasks: 0, failedRoutines: 0 });
  ws.close();
}));
