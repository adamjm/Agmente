// Stored proposals on the wire (plan 5.2, plan 12.4, D-141). The wire cannot create a proposal row
// yet (the queue is task 12.3), so these tests cover the refusals: each one is answered before any
// row is read or any upstream is reached. The approve, edit and discard paths are covered in Go
// (internal/server/proposals_test.go), which seeds the database and counts the calls.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { auth, connect, rpc, startGateway } from './helpers.mjs';
import { INTENT_TOKEN, productivityConfig } from './workspace-helpers.mjs';

const H = 'a'.repeat(64);

async function withBlock(fn) {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const { ws } = await connect(gw.url, auth());
  try {
    await fn(gw, ws);
  } finally {
    ws.close();
    await gw.stop();
  }
}

test('without the productivity block the proposal methods are method not found', async () => {
  const gw = await startGateway({});
  const { ws } = await connect(gw.url, auth());
  try {
    for (const method of ['_acpcode/proposals/list', '_acpcode/proposals/approve', '_acpcode/proposals/discard']) {
      const res = await rpc(ws, method, { items: [], ids: [] });
      assert.equal(res.error?.code, -32601, `${method}: ${JSON.stringify(res)}`);
    }
  } finally {
    ws.close();
    await gw.stop();
  }
});

test('list with an empty store is an empty list; an unknown state is a bad parameter', async () => {
  await withBlock(async (_gw, ws) => {
    const ok = await rpc(ws, '_acpcode/proposals/list', {});
    assert.deepEqual(ok.result, { proposals: [] });
    const bad = await rpc(ws, '_acpcode/proposals/list', { state: 'gone' });
    assert.equal(bad.error?.code, -32602);
  });
});

test('get, edit and discard of an unknown id are refused with unknown_proposal, and change nothing', async () => {
  await withBlock(async (_gw, ws) => {
    for (const [method, params] of [
      ['_acpcode/proposals/get', { id: 'nope' }],
      ['_acpcode/proposals/discard', { ids: ['nope'] }],
      ['_acpcode/proposals/edit', { id: 'nope', argsHash: H, args: { to: 'x' } }],
      ['_acpcode/proposals/approve', { items: [{ id: 'nope', argsHash: H }] }],
    ]) {
      const res = await rpc(ws, method, params);
      assert.equal(res.error?.code, -32602, `${method}: ${JSON.stringify(res)}`);
      assert.equal(res.error?.data?.reason, 'unknown_proposal', method);
    }
  });
});

test('approve refuses a bad batch: empty, too many, repeated, extra keys, bad hash', async () => {
  await withBlock(async (_gw, ws) => {
    const many = Array.from({ length: 21 }, (_, i) => ({ id: `p${i}`, argsHash: H }));
    const cases = [
      { items: [] },
      { items: many },
      { items: [{ id: 'a', argsHash: H }, { id: 'a', argsHash: H }] },
      { items: [{ id: 'a', argsHash: H, args: {} }] },
      { items: [{ id: 'a', argsHash: 'short' }] },
      { items: [{ id: 'a' }] },
      { items: 'x' },
    ];
    for (const params of cases) {
      const res = await rpc(ws, '_acpcode/proposals/approve', params);
      assert.equal(res.error?.code, -32602, JSON.stringify(params).slice(0, 80));
    }
  });
});

test('discard refuses an empty list and a repeated id', async () => {
  await withBlock(async (_gw, ws) => {
    assert.equal((await rpc(ws, '_acpcode/proposals/discard', { ids: [] })).error?.code, -32602);
    assert.equal((await rpc(ws, '_acpcode/proposals/discard', { ids: ['a', 'a'] })).error?.code, -32602);
  });
});

test('edit refuses an args value that is not an object, and a bad hash, before any lookup', async () => {
  await withBlock(async (_gw, ws) => {
    assert.equal((await rpc(ws, '_acpcode/proposals/edit', { id: 'a', argsHash: H, args: ['x'] })).error?.code, -32602);
    assert.equal((await rpc(ws, '_acpcode/proposals/edit', { id: 'a', argsHash: 'no', args: {} })).error?.code, -32602);
  });
});

test('an intent token is refused with -32003 for every proposal method', async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const { ws } = await connect(gw.url, auth(INTENT_TOKEN));
  try {
    for (const [method, params] of [
      ['_acpcode/proposals/list', {}],
      ['_acpcode/proposals/approve', { items: [{ id: 'a', argsHash: H }] }],
      ['_acpcode/proposals/discard', { ids: ['a'] }],
    ]) {
      const res = await rpc(ws, method, params);
      assert.equal(res.error?.code, -32003, `${method}: ${JSON.stringify(res)}`);
    }
  } finally {
    ws.close();
    await gw.stop();
  }
});
