// _acpcode/productivity/plan (design section 6.2, plan 13.4): the owner plans time for a task. The
// gateway starts a workspace session on the runner without a shell, with a fixed prompt that names
// the task and the working hours. Refusals name the field and change nothing.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile, realpath } from 'node:fs/promises';
import { sleep } from './helpers.mjs';
import { rpc } from './helpers.mjs';
import { setupRun, lastSessionNew, proxyCall } from './run-helpers.mjs';

test('plan starts a workspace session with a fixed prompt for a cached task, and refuses bad targets', async () => {
  const s = await setupRun();
  try {
    const refreshed = await rpc(s.ws, '_acpcode/productivity/refresh', {});
    assert.ok(refreshed.result, JSON.stringify(refreshed));
    const planned = await rpc(s.ws, '_acpcode/productivity/plan', { serverId: s.server, itemId: 'm-1' });
    assert.match(planned.result?.sessionId ?? '', /\S/, JSON.stringify(planned));
    assert.equal(planned.result.turnId, undefined, 'the answer holds only the session');

    const params = await lastSessionNew(s.record);
    assert.equal(params.cwd, await realpath(s.gw.dirs.workspace), 'the session is not in the workspace');
    let prompt;
    for (let i = 0; i < 100 && !prompt; i++) {
      const calls = (await readFile(`${s.record}/calls.jsonl`, 'utf8')).trim().split('\n').map((l) => JSON.parse(l));
      prompt = calls.find((c) => c.method === 'session/prompt');
      if (!prompt) await sleep(50);
    }
    assert.ok(prompt, 'no prompt reached the agent');
    const text = JSON.stringify(prompt);
    assert.match(text, /Reply to Priya/);
    assert.match(text, /09:00 to 18:00/);

    // The session's writes are held, also a Runs one: the title is untrusted text. Reads run.
    const [entry] = params.mcpServers;
    const token = entry.headers[0].value.replace(/^Bearer /, '');
    assert.equal(params._meta?.['acpcode/askWrites'], undefined, 'the gateway key reached the agent');
    const read = await (await proxyCall(entry.url, token, 'tools/call', { name: 'mail_read_mail', arguments: {} })).json();
    assert.notEqual(read.result?.isError, true, JSON.stringify(read));
    const before = s.mcp.calls.filter((n) => n === 'archive_mail').length;
    const held = proxyCall(entry.url, token, 'tools/call', { name: 'mail_archive_mail', arguments: {} });
    let approval;
    for (let i = 0; i < 100 && !approval; i++) {
      approval = (await rpc(s.ws, '_acpcode/approvals/pending', {})).result.approvals[0];
      if (!approval) await sleep(50);
    }
    assert.ok(approval, 'a Runs write in a planning session was not held');
    await rpc(s.ws, '_acpcode/approvals/answer', { approvalId: approval.approvalId, optionId: 'reject_once' });
    await held;
    assert.equal(s.mcp.calls.filter((n) => n === 'archive_mail').length, before);

    // The same task again at once is refused: each start is a model turn.
    const again = await rpc(s.ws, '_acpcode/productivity/plan', { serverId: s.server, itemId: 'm-1' });
    assert.equal(again.error?.data?.reason, 'too_soon', JSON.stringify(again));

    // Refusals: an unknown task, both target forms at once, and a note id that is not known.
    const unknown = await rpc(s.ws, '_acpcode/productivity/plan', { serverId: s.server, itemId: 'nope' });
    assert.equal(unknown.error?.code, -32602, JSON.stringify(unknown));
    const both = await rpc(s.ws, '_acpcode/productivity/plan', { noteId: 1, serverId: s.server, itemId: 'm-1' });
    assert.equal(both.error?.code, -32602, JSON.stringify(both));
    const noNote = await rpc(s.ws, '_acpcode/productivity/plan', { noteId: 999999 });
    assert.equal(noNote.error?.code, -32602, JSON.stringify(noNote));
  } finally {
    await s.stop();
  }
});
