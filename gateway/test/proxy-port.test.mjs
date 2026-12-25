// The workspace proxy opens its loopback port only when the productivity block is present (D-138,
// plan 10.12). The test asks the OS which ports the gateway process listens on: with no block the
// phone's port is the only one; with the block the proxy's port is listened on as well. Needs lsof.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { auth, connect, rpc, sleep, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const HAS_LSOF = spawnSync('lsof', ['-v'], { encoding: 'utf8' }).error === undefined;

// The TCP ports the process listens on, read by lsof.
function listenPorts(pid) {
  const out = spawnSync('lsof', ['-nP', '-a', '-p', String(pid), '-iTCP', '-sTCP:LISTEN', '-Fn'], { encoding: 'utf8' }).stdout ?? '';
  return out.split('\n').filter((l) => l.startsWith('n')).map((l) => Number(l.match(/:(\d+)$/)?.[1])).filter(Boolean);
}

async function waitPorts(pid, want) {
  let ports = [];
  for (let i = 0; i < 100; i++) {
    ports = listenPorts(pid);
    if (want(ports)) return ports;
    await sleep(50);
  }
  return ports;
}

test('without the productivity block the gateway listens on the phone port only', { skip: !HAS_LSOF && 'lsof is not installed' }, async () => {
  const gw = await startGateway();
  try {
    const phonePort = Number(new URL(gw.url).port);
    const ports = await waitPorts(gw.pid, (p) => p.length > 0);
    assert.deepEqual(ports, [phonePort], `listening ports ${JSON.stringify(ports)}`);
    // The workspace methods do not exist, so nothing could have asked for the proxy.
    const { ws } = await connect(gw.url, auth());
    assert.equal((await rpc(ws, '_acpcode/productivity/info', {})).error?.code, -32601);
    // Read again now that the gateway is serving: a port opened late would show here.
    assert.deepEqual(listenPorts(gw.pid), [phonePort]);
    ws.close();
  } finally {
    await gw.stop();
  }
});

test('with the productivity block the proxy port is listened on as well, and only that one extra', { skip: !HAS_LSOF && 'lsof is not installed' }, async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  try {
    const phonePort = Number(new URL(gw.url).port);
    const proxyPort = gw.config.productivity.proxyPort;
    const ports = await waitPorts(gw.pid, (p) => p.includes(proxyPort));
    assert.ok(ports.includes(proxyPort), `proxy port ${proxyPort} is not listened on: ${JSON.stringify(ports)}`);
    assert.ok(ports.includes(phonePort));
    assert.equal(ports.length, 2, `unexpected listening ports ${JSON.stringify(ports)}`);
  } finally {
    await gw.stop();
  }
});
