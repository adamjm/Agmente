# Large-text performance: next steps

Status (2026-11-29): proposed. Follows `docs/design/text-performance-plan.md` (the review and phased plan) and D-129 (what was built). Nothing in this file is built yet.

## 1. Where things stand

Built and tested on the iPhone 17 simulator (741 `ACPCodeTests`, 0 failures): P0.2, P1.1 to P1.4, P2.1 to P2.3, P3.1, P3.3. P0.1 is **partly** built: signposts exist for `saveChatState`, `map entries`, `apply snapshot` and `markdown parse` only (`ChatPerf.swift`, `ChatMarkdownPackageCache.swift`). The first plan listed more.

Not measured on a device. The only timing numbers are XCTest `measure` runs on synthetic transcripts in the simulator (RESULTS 2026-11-28, later entry). Every other gain is expected from code reading. The remaining work is therefore in two parts: find out what is still slow, then fix only that.

Open items from the first plan: P0.3, P0.4, P2.4, P3.2, P3.4, P4.1, P4.2, P4.3. This file also adds N1 to N3 (below) that came out of the build.

## 2. Rules for this phase

- Measure before each structural change. A Phase 3 or 4 item starts only if the trace shows its cost is above the threshold in section 4.
- New code goes in `ACPCode/Fork/`. Upstream files get small hooks only. A change to `SessionDetailView.swift` is mirrored in `CodexSessionDetailView.swift`.
- Do not weaken or edit existing tests. Run `scripts/check.sh` after each task and record the result in `docs/RESULTS.md`. Record each decision as `D-n` in `docs/DECISIONS.md` (next free number is D-130).
- Label every speed claim "measured on <device, build, transcript>" or "expected".

## 3. Tasks

### N1. Finish the instrumentation (prerequisite for N2)
Add `ChatPerf.interval` (or `signposter` begin/end for async spans) around the places the trace cannot see today:
- `HighPerformanceChatListView.listView(_:heightFor:at:)` (line 511), so measure-on-main shows up per row.
- The storage write: `AppViewModel.writeChatToStorage` and `SessionStorage.saveMessages`.
- `AppViewModel.bumpSessionTimestamp` (both the run and the skipped path, so the skip rate is visible).
- Replay: one interval from the `subscribe` answer to the last history event applied (`gatewayReplayStarted` to `gatewayReplayAppliedEvent`), with the event count as a signpost message.
- `ChatRenderDiff.make`, and `ChatMarkdownPackageCache.package` calls that run **on main** (a main-thread parse is the case D-121 left open).
- Render passes dropped by `LatestWinsGate` (a counter), to see how often P2.1 fires.

Done when: all intervals appear under subsystem `com.acpcode.app`, category `Chat`, in an Instruments trace of a streaming turn and of a session open. `scripts/check.sh` and `ACPCodeTests` still pass.

### N2. P0.3 Device trace (gate for everything below)
Run on a physical iPad (the simulator does not show real CoreText or Core Data cost). Use a Release-like build, or Debug with the same optimisation caveat noted in the result.

Procedure, same on each run:
1. **Long history open.** A gateway session with a long log (aim for 5,000 or more events; use a real one, or fill one with the fake agent in `gateway/test/`). Kill and relaunch the app, open the session, record until the transcript is on screen and idle.
2. **Long stream.** In an open long session, stream a reply of at least 20,000 characters, with a code block and a tool call. Record the whole reply.
3. **One huge message.** A single 100,000-character reply. Record the open and a scroll to the top and back.
4. **Idle scroll.** Scroll the long session end to end by hand at normal speed.
5. **Typing while streaming.** Type in the composer during step 2.

Instruments templates: Time Profiler, Hangs, Animation Hitches, Core Data, and the `os_signpost` track. Record also: peak memory, hitch count and longest main-thread block per run.

Record in `docs/RESULTS.md` for each run: device, iOS version, build configuration, session size (messages, events, largest message), and the table in section 4. Keep the `.trace` files out of git; note where they are.

Done when: section 4's table is filled in for runs 1 to 5, and the ranking in `text-performance-plan.md` section 3 is updated with measured values.

### N3. P0.4 Answer the unknowns
Each answer is "tested" or "unknown", with how it was tested.
1. **Litext off-main.** Is `LTXLabel.intrinsicContentSize` (and `MarkdownTextView.boundingSize`) safe on a background thread? Write a test that measures a `MarkdownTextView` from a background queue under the Thread Sanitizer and the Main Thread Checker. Gates P4.2's "measure off-main" idea.
2. **Local persistence for gateway sessions.** Is the local Core Data copy needed? Trace what reads it: the `loadChatFromStorage` fallback in the `subscribeToGatewaySession` error path, and cold open before the connection is up. If the fallback is the only reader, decide whether to keep it. Record the decision. Do not remove anything on a guess.
3. **Kill window.** After P1.1, force-quit mid-stream and reopen. Record how much of the streaming reply is missing, for a gateway session and for a non-gateway agent. The expected loss is up to 1.5 s of the streaming reply (D-129). This one is a device check.

### N4. P2.4 Reduce SwiftUI shell invalidation (only if N2 shows it)
Condition: N2 run 2 shows `SessionDetailView.body` evaluations or `ApprovalKeyboardRule.awaitingApprovalCount` above threshold.
- Keep the awaiting-approval count incrementally in `ACPSessionViewModel` instead of scanning all messages per body evaluation.
- Evaluate splitting the per-token `chatMessages` publisher from the other `@Published` fields (`promptText`, `stopReason`, and so on), so typing and chrome do not re-evaluate per token. A separate `ObservableObject` for the transcript is the likely shape. Check every place `objectWillChange` is forwarded (`ServerViewModel.setupSessionViewModelObservation`).
- Apply to `SessionDetailView.swift` and `CodexSessionDetailView.swift`.

Done when: body evaluations per streamed token drop in the trace, and the existing UI behaviour tests pass unchanged.

### N5. P3.2 Throttle the streaming parse (only if N2 shows it)
Condition: N2 run 2 or 3 shows main-thread time in `markdown parse`, Highlightr or `heightFor` growing with the streaming message's length.
- While a message streams, re-parse at 5 to 10 Hz instead of per token. The full parse runs when the stream ends.
- Skip Highlightr for an unclosed code fence while streaming.
- If the parser allows it, parse only the tail block. Check this against the cut logic of P3.1 (`LongMessageCut`): both must agree on what is shown.
- The row must show the latest text at stream end, and `contentHash` handling must not leave a stale package in the cache (the cache is keyed by `contentHash`).

Done when: parse time per second of streaming no longer grows with message length in the benchmark, and a golden test shows the final rendered package equals the unthrottled one.

### N6. P3.4 Avoid a main-thread parse on first configure (only if N2 shows it)
Condition: N2 shows `markdown parse` on the main thread during normal scroll or after a theme change (D-121 says it can happen).
- In `render`, pre-parse the entries nearest the viewport first, or pre-parse after a theme change on the render queue before applying.
- Keep `configureRowView` and `heightFor` as the fallback.

Done when: no `markdown parse` interval appears on main during an idle scroll in the trace.

### N7. Phase 4, only if N2 still shows a long history as the cost
Choose one of P4.1 or P4.2 after N3 item 1, and do P4.3 separately.
- **P4.1 Transcript windowing.** Render only the last K messages and show a "Load earlier" row. This keeps N bounded without touching ListViewKit. Decide K from the trace and record it. Check: scroll position, search, deep links to a message, and the `ChatScrollAnimationPolicy` behaviour.
- **P4.2 ListViewKit patch.** `LayoutCache.rebuild()` measures every row with no cached height, and `indicesForVisibleRows` filters and sorts all frames per layout pass. Fork or patch for estimated heights with lazy measure and an indexed visible-row lookup. Needs a D-n entry because it leaves the pinned 1.1.8 upstream. Moving measure off-main depends on N3 item 1.
- **P4.3 Gateway event compaction.** Coalesce consecutive `agent_message_chunk` events, or answer `afterSeq: 0` with a collapsed transcript plus a checkpoint seq. This changes the wire protocol: SPEC and DECISIONS entries, Go tests, `gateway/test/` wire tests, and the app's `GatewaySequence` handling. Schedule it on its own, after the app-side work has been measured.

### N8. Close-out
- Update `text-performance-plan.md` status (it currently lists P0.1 as built; it is partial until N1).
- Update `docs/RESULTS.md` with every run's table, and `docs/DECISIONS.md` (D-130 and later).
- Run `scripts/check.sh`. The 5 gateway wire failures that also fail on a clean `HEAD` (listed in RESULTS 2026-11-28, later entry) are known; any new failure is not.

## 4. Decision table for N2 (fill in per run)

A cost is "large" when it matches or exceeds the threshold. The thresholds are starting points chosen for a 60 Hz display (16.7 ms frame budget); change them with a reason if the trace argues for it.

| Cost to read from the trace | Threshold | Run | Measured | If large, do |
| --- | --- | --- | --- | --- |
| Longest main-thread block while opening a long session | over 250 ms (a visible hang) | 1 | | N7 (P4.1 or P4.2), check replay first |
| Main-thread time in replay application | over 100 ms | 1 | | Confirm P1.3 batches; look for a path that bypasses `isReplayingHistory` |
| `heightFor` total on main at open | over 100 ms | 1 | | N7 |
| Main-thread time per streamed chunk (all intervals) | over 4 ms at the end of a 20,000-character reply | 2 | | N5, then N4 |
| `markdown parse` on main per second of streaming | over 10% of main-thread time | 2, 3 | | N5, N6 |
| `saveChatState` plus storage write per second | over 5% of main-thread time | 2 | | Storage on a background context (not done in D-129) |
| SwiftUI body evaluations per streamed token | more than 1 | 2, 5 | | N4 |
| Hitches (frames over budget) while scrolling | any run of 3 or more in a row | 4 | | N7, then check `ListViewKit` layout cost |
| Peak memory growth while streaming and scrolling | grows without a plateau | 2, 4 | | Re-check cache caps (1,024 / 8,192) and the `ChatEntryMappingCache` |
| Composer keystroke latency while streaming | over 100 ms | 5 | | N4 |

## 5. Order and dependencies

1. N1, then N2 (blocking for everything below).
2. N3 in parallel with N2 (items 1 and 2 are independent of the trace).
3. N4, N5 and N6 each only if N2 says so. They touch different files and can run in parallel: N4 in the view-model and `SessionDetailView` files, N5 and N6 in `ChatMarkdownPackageCache` and `HighPerformanceChatListView`. Keep one owner per file.
4. N7 last. N7's P4.3 needs its own SPEC and DECISIONS entry before any gateway change.
5. N8.

## 6. Risks and open questions

- **Simulator numbers.** The benchmarks so far ran in the simulator on synthetic transcripts. They show direction only. Do not use them to set thresholds.
- **Throttled saves.** Up to 1.5 s of a streaming reply is lost on a force-quit (D-129). N3 item 3 confirms it on a device; if it is not acceptable, shorten the interval or flush on a first-token boundary.
- **Cache caps.** 1,024 entries (markdown), 8,192 (height), 1.5 s (save), 3 s (bump) and 500 (log) are reasoned, not measured. Re-check them against N2's memory and timing results.
- **Dynamic Type.** The height cache now keys on the content size category, but `ForkMarkdownTheme.make()` fixes markdown fonts when the theme is created, so a live text-size change keeps old-size markdown fonts until the theme is rebuilt. This predates D-129. It is not in scope here unless N2 or on-device testing shows a problem.
- **"Show more".** Not yet seen on a device. Check its look, its tap target, and VoiceOver at the smallest and largest text sizes before calling P3.1 done.
- **Shared code.** The gateway and ACP paths share `ACPSessionViewModel`, so a change for one affects Codex sessions too. Run the Codex view tests with each change.
- **Wire tests.** `scripts/check.sh` exits 1 today because of 5 pre-existing wire failures (one is blocked by the Vault Radar hook on this machine). A clean gate is not available until those are fixed, so compare failures against that list.
