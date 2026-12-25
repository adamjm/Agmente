// Schedule kinds on the wire (D-169, FR-88, T-115): interval, monthly and once schedules are saved,
// shown with their next run, and refused when they are wrong. The old weekly form is stored and
// returned as it was. The zone is Europe/London (productivityConfig).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { auth, connect, rpc, startGateway } from './helpers.mjs';
import { productivityConfig } from './workspace-helpers.mjs';

const WEEKDAYS = { days: [1, 2, 3, 4, 5], times: ['07:00'] };

const withGateway = (fn) => async () => {
  const gw = await startGateway({}, { configFn: productivityConfig });
  const { ws } = await connect(gw.url, auth());
  try {
    await fn({ gw, ws });
  } finally {
    ws.close();
    await gw.stop();
  }
};

const save = (ws, schedule, name = 'Kinds') =>
  rpc(ws, '_acpcode/routines/save', { name, schedule, agent: 'Check the day.', skill: 'Keep to the items.' });

test('the old weekly form is stored and returned unchanged', withGateway(async ({ ws }) => {
  const res = await save(ws, WEEKDAYS);
  assert.ok(res.result, JSON.stringify(res));
  assert.deepEqual(res.result.routine.schedule, { days: [1, 2, 3, 4, 5], times: ['07:00'] });
  assert.equal(res.result.routine.schedule.kind, undefined, 'a weekly schedule has no kind key');
}));

// A new routine is saved off, so the view has no next run yet; the next-run values are checked in Go.
test('an interval saves in its normal form and refuses a bad step', withGateway(async ({ ws }) => {
  const ok = await save(ws, { kind: 'interval', days: [7, 1], everyMinutes: 60, from: '00:00', to: '23:00' });
  assert.ok(ok.result, JSON.stringify(ok));
  assert.deepEqual(ok.result.routine.schedule, { days: [1, 7], kind: 'interval', everyMinutes: 60, from: '00:00', to: '23:00' });

  const bad = await save(ws, { kind: 'interval', days: [1], everyMinutes: 10, from: '08:00', to: '09:00' });
  assert.equal(bad.error?.code, -32602, JSON.stringify(bad));
  assert.match(bad.error.message, /everyMinutes/);
}));

test('a monthly schedule keeps the last day as -1', withGateway(async ({ ws }) => {
  const res = await save(ws, { kind: 'monthly', monthDays: [-1, 15], times: ['07:00'] });
  assert.ok(res.result, JSON.stringify(res));
  assert.deepEqual(res.result.routine.schedule, { kind: 'monthly', monthDays: [-1, 15], times: ['07:00'] });
}));

test('a once schedule saves when its date is ahead, and is refused when it has passed', withGateway(async ({ ws }) => {
  const future = await save(ws, { kind: 'once', date: '2099-06-01', time: '12:00' });
  assert.ok(future.result, JSON.stringify(future));
  assert.deepEqual(future.result.routine.schedule, { kind: 'once', date: '2099-06-01', time: '12:00' });

  const past = await save(ws, { kind: 'once', date: '2001-06-01', time: '12:00' });
  assert.equal(past.error?.code, -32602, JSON.stringify(past));
  assert.match(past.error.message, /in the future/);
}));

test('a key of another kind, an unknown kind and a bad date are refused', withGateway(async ({ ws }) => {
  for (const [schedule, want] of [
    [{ kind: 'interval', days: [1], everyMinutes: 60, from: '08:00', to: '09:00', times: ['08:00'] }, /times is not a key of the interval schedule/],
    [{ kind: 'once', date: '2099-06-01', time: '12:00', days: [1] }, /days is not a key of the once schedule/],
    [{ kind: 'hourly', days: [1], times: ['08:00'] }, /kind must be/],
    [{ kind: 'once', date: '2099-02-30', time: '12:00' }, /date: must be YYYY-MM-DD/],
  ]) {
    const res = await save(ws, schedule);
    assert.equal(res.error?.code, -32602, JSON.stringify(res));
    assert.match(res.error.message, want);
  }
}));
