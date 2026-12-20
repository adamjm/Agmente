# Deterministic simulation testing

## Purpose
- `deterministic-sim-test/` contains standalone Go spikes for `testing/synctest` assumptions.
- The gateway simulator itself lives in `gateway/internal/server` as `_test.go` files and runs the real `internal/server` code with fake I/O.
- The Node wire suite remains the external contract under D-021. D-133 defines the in-package simulation layer.

## Ownership and rules
- The owner owns the simulator invariant list. An agent may add an invariant but may not remove, loosen, or skip one without an approved decision entry.
- Use stable `testing/synctest.Test` on Go 1.26 or later; do not use `GOEXPERIMENT=synctest` or the removed `synctest.Run` API.
- Exact trace replay is limited to single-action steps with a simulator-driven fake agent. Concurrent bursts require repeated invariant checks and `-race`.
- Keep real processes, network sockets, and random-byte I/O out of simulator bubbles. Production defaults remain real; fakes are test-only.
- Add dependencies only with a decision entry. The initial simulator uses the standard library.

## Commands
```bash
(cd deterministic-sim-test && go test -v ./...)
(cd gateway && go test ./internal/server -run TestSim)
(cd gateway && go test ./internal/server -run FuzzSim -fuzz FuzzSim -fuzztime 5m)
```

## Key files
- `deterministic-sim-test/spike_test.go`: standalone feasibility spikes.
- `deterministic-sim-test/Agmente gateway deterministic simulation testing plan – Tab 1.md`: original proposal.
- `gateway/internal/server`: simulator, fake agent/phone, trace, and invariant tests once implemented.
