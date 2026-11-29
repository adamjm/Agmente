# Large-text performance: review and phased plan

Status (2026-11-28): partly built, see D-129 and the RESULTS entry of the same date. Built: P0.2, P1.1, P1.2, P1.3, P1.4, P2.1, P2.2, P2.3, P3.1, P3.3. Partly built: P0.1 (signposts for `saveChatState`, `map entries`, `apply snapshot` and `markdown parse` only). Not built: P0.3 (device trace), P0.4, P2.4, P3.2, P3.4 and all of Phase 4. What comes next is in `text-performance-next-steps.md`. No profiling has been done on a device. Every cost below is derived from reading the code and ranked by algorithmic complexity. Treat each as "expected" until P0.3 produces numbers. D-121 says the same about the markdown-cache fix.

Goal: keep the app responsive (scrolling, typing, streaming) when a session holds a lot of text. That means a long history, one very large message, or fast streaming.

## 0. Scope and limits

- Covers the iOS transcript path: gateway event, view model, persistence, `ChatRendering/`, ListViewKit 1.1.8, MarkdownView 3.6.2. The macOS SwiftUI `chatTranscript` fallback is out of scope.
- Third-party behaviour (ListViewKit, Litext, Highlightr) was read from the DerivedData checkouts. Thread-safety of Litext layout off-main is unknown and is a Phase 0 question.
- Per `CLAUDE.md`: new code goes in `ACPCode/Fork/`; upstream edits are small hooks listed per subtask; do not weaken tests; run `scripts/check.sh` after each task; record results in `docs/RESULTS.md`; record each decision as `D-n` in `docs/DECISIONS.md`.

## 1. Verified findings (from code)

| # | Finding | Location | Cost |
| --- | --- | --- | --- |
| F1 | Every chunk calls `saveChatState()`, which calls `persistChatToStorage`. That re-encodes all messages to JSON, deletes all `StoredMessage` rows, re-inserts them and saves, on the main-thread `viewContext`. | `ACPSessionViewModel.swift:1250`, `AppViewModel.swift:1542`, `SessionStorage.swift:371` | O(history) per token |
| F2 | Replay applies each event through the full chunk path (F1, F3, publish). Last-applied seq is memory-only, so this repeats every launch and session open. `headSeq` is returned by `GatewayClient.subscribe` and discarded. | `ServerViewModel.swift:169`, `GatewayClient.swift:115`, `AppViewModel+Gateway.swift` | O(events x history) |
| F3 | `bumpSessionTimestamp` runs per chunk: re-sort all summaries, publish, Core Data fetch and save. | `AppViewModel.swift:1516` | O(sessions log n) per token |
| F4 | `updateUIView` compares `lastMessages != messages` (deep compare of all text). | `ChatTranscriptContainerView.swift:59-83` | O(total text) per update |
| F5 | `render` re-maps the whole transcript each time: trims segments, runs the `HTMLFenceScanner` regex per assistant message, hashes full text, includes full tool output in `toolCallSignature`. `ChatRenderDiff` and the data source rebuild dictionaries over all entries. | `ChatEntryMapper.swift`, `ChatEntry.swift`, `ChatRenderDiff.swift` | O(N + total text) per chunk |
| F6 | `updateQueue` is serial and `.userInteractive`. There is no coalescing, so stale snapshots queue up and are applied in order. | `HighPerformanceChatListView.swift` | Backlog under fast streaming |
| F7 | A streaming message changes `contentHash` every token, so the whole message is re-parsed and every code block re-highlighted. A growing code block misses Highlightr's LRU. | `ChatMarkdownPackageCache.swift` | Quadratic per message |
| F8 | Height is measured on main with one shared `sizingMarkdownView`, then laid out again in the row. A streaming row misses the height cache every token. | `HighPerformanceChatListView.swift:451-527` | ~2x layout per markdown row |
| F9 | `maxMarkdownCharacters = 20000` is declared and unused. No truncation exists. | `ChatTranscriptState.swift:45` | Unbounded message size |
| F10 | ListViewKit `LayoutCache.rebuild()` measures every item with no cached height, synchronously, before first layout. `indicesForVisibleRows` filters and sorts all frames per layout pass. | ListViewKit (pinned dependency) | O(N) on open, width change and every scroll tick |
| F11 | `ApprovalKeyboardRule.awaitingApprovalCount(in:)` scans all messages per body evaluation. All `@Published` fields share one `objectWillChange`, so SwiftUI chrome re-evaluates per token. | `SessionDetailView.swift:194` | O(N) per token |
| F12 | `markdownCache` is never evicted except on theme change. `heightCache` is keyed by exact integer width. | `ChatMarkdownPackageCache.swift`, `ChatHeightCache.swift`, `ipad-ux-plan.md:130` | Memory growth |
| F13 | Gateway sends one WebSocket frame and stores one `events` row per chunk. | `subscribe.go`, `store.go` | Many small frames on replay |

Unverified: whether the `updates` log array in `AppViewModel` is capped (no cap found by grep).

## 2. Plan

Order: measure first, then the cheap and low-risk fixes, then structural work, then changes that touch dependencies or the wire protocol.

### Phase 0: Measure (prerequisite for everything else)

**P0.1 Instrumentation**
- Add `OSSignposter` intervals around: `saveChatState`, `persistChatToStorage`, `bumpSessionTimestamp`, `ChatEntryMapper.entries`, `ChatRenderDiff.make`, `applySnapshot`, `heightFor`, markdown parse (exists), and replay application.
- Put helper code in `ACPCode/Fork/Perf/`. Upstream files get one-line hooks only.
- Done when: intervals show in Instruments for a streaming turn and a session open.

**P0.2 Synthetic benchmark**
- Add `measure {}` tests to `ChatRenderingTests` (it has none today) using generated transcripts: (a) 1,000 messages, (b) 5,000 chunk events replayed, (c) one 200 KB assistant message streamed in 200-char chunks, (d) many tool calls with large output.
- Cover `ChatEntryMapper.entries`, `ChatRenderDiff.make`, markdown package build, and the persistence write path against an in-memory store.
- Done when: baseline numbers are in `docs/RESULTS.md`.

**P0.3 Device trace**
- One Instruments trace on a physical iPad: open a long session, then stream a long reply. Rank F1 to F11 by measured time and fill the ranking back into this document.
- Done when: the ranking in section 3 is updated with measured values and any item that measures as negligible is dropped.

**P0.4 Answer the unknowns**
- Is Litext `intrinsicContentSize` safe off-main? Write a small test or trace. Mark the answer "tested" or "unknown".
- Can gateway sessions drop local persistence? Trace the `loadChatFromStorage` fallback in the subscribe error path.
- Is `updates` capped?

### Phase 1: Persistence and replay (F1, F2, F3). Expected biggest win, low risk

**P1.1 Debounce chat persistence**
- Replace the per-chunk `saveChatState()` and `persistChatToStorage` with a coalescing scheduler: flush on turn end (`handleStopReason`, `finishStreamingMessage`), on scene backgrounding, and on a 1 to 2 s timer.
- Files: `ACPSessionViewModel.swift` (hook), new scheduler under `ACPCode/Fork/`.
- Done when: a unit test shows N chunks cause at most one write per interval; a crash-safety decision is recorded in `DECISIONS.md` (what is lost if the app is killed mid-turn).

**P1.2 Incremental, off-main storage writes**
- Change `SessionStorage.saveMessages` to upsert only changed messages instead of delete-all and re-insert. Use `newBackgroundContext()`.
- Done when: existing storage tests pass unchanged; a new test confirms unchanged rows are not rewritten; main-thread time for a save is near zero in the P0 trace.

**P1.3 Batch replay**
- Use `headSeq` from `subscribe`. For events with seq <= `headSeq`, suppress persistence, bookkeeping and publishes, then do one publish and one render at the end. Live events afterwards go through the normal path.
- Files: `ServerViewModel.swift`, `AppViewModel+Gateway.swift`, `GatewayClient.swift` (stop discarding `headSeq`).
- Done when: a test replays 5,000 events with one `chatMessages` publish and one persistence flush; transcript content is identical to the unbatched result.

**P1.4 Cheap session bookkeeping**
- Skip `bumpSessionTimestamp` work when the session is already first; otherwise limit to once per few seconds; skip the sort and the Core Data write on the streaming path.
- Cap the `updates` log (ring buffer) if P0.4 shows it is unbounded.
- Done when: `bumpSessionTimestamp` no longer shows in the streaming trace.

### Phase 2: Render pipeline (F4, F5, F6, F11)

**P2.1 Latest-wins render gate**
- In `HighPerformanceChatListView.render`, drop superseded passes (generation counter or single pending slot) and cap to 30 to 60 Hz while streaming.
- Done when: a test shows a burst of K updates yields at most a bounded number of snapshot applications and the final state matches.

**P2.2 Revision counter instead of array compare**
- Add a revision (or version) to the session view model's message store. `ChatTranscriptContainerView.updateUIView` compares revisions, not `[ChatMessage]`.
- Done when: `updateUIView` cost is independent of transcript size in the benchmark.

**P2.3 Incremental entry mapping**
- Cache mapped `ChatEntry` values per message id and revision. Re-map only changed messages. Replace full-text `hashValue` with a mutation counter or length plus tail.
- Run `HTMLFenceScanner` only when the text contains a "```html" fence, and only after streaming ends.
- Done when: mapper cost per chunk is O(changed message), not O(transcript); existing `ChatRenderingTests` pass unchanged.

**P2.4 Reduce SwiftUI shell invalidation**
- Maintain the approval count incrementally instead of `awaitingApprovalCount(in:)` per body evaluation. Evaluate splitting the high-frequency `chatMessages` publisher from other `@Published` state.
- Apply every hook to both `SessionDetailView.swift` and `CodexSessionDetailView.swift`, which stay separate per `Agents.md`.
- Done when: body evaluations per token drop in the trace.

### Phase 3: Parse and layout of large text (F7, F8, F9, F12)

**P3.1 Cap very large messages**
- Wire up `maxMarkdownCharacters`: collapse text beyond the limit behind a "Show more" control, with expand state stored per entry. Check VoiceOver label and Dynamic Type.
- Done when: a 100k-character message opens without a main-thread stall in the benchmark.

**P3.2 Throttle streaming parse**
- While a message is streaming, re-parse at 5 to 10 Hz. Skip Highlightr for unclosed fences. Parse only the tail block if the parser allows. Do a full parse at stream end.
- Done when: parse time per second of streaming is bounded regardless of message length.

**P3.3 Bounded caches**
- Add LRU or count/byte caps to `markdownCache` and `heightCache`. Drop entries for removed ids. Bucket widths to 8 pt. Add content size category to the height key.
- Done when: a unit test shows cache size stays at or below its cap under a resize loop.

**P3.4 Avoid main-thread parse on first configure**
- Pre-parse entries near the viewport first in `render`. Revisit D-121's "parse still runs on main on first configure" after P0.3 shows how often it happens.
- Done when: the trace shows no markdown parse on main during normal scroll.

### Phase 4: Library and protocol changes (F10, F13). Do only if Phases 1 to 3 are not enough

**P4.1 Bound N with transcript windowing**
- Render only the last K messages with a "Load earlier" row. This avoids forking ListViewKit.
- Done when: opening a 10,000-event session lays out O(K) rows.

**P4.2 ListViewKit patch (alternative to P4.1)**
- Fork or patch ListViewKit for estimated heights with lazy measurement, and for an indexed visible-row lookup instead of filter-and-sort per layout. Needs a D-n entry because it leaves the pinned upstream.
- Moving measurement off-main depends on the P0.4 Litext answer.

**P4.3 Gateway event compaction**
- Coalesce consecutive `agent_message_chunk` events, or return a collapsed snapshot plus a checkpoint seq when `afterSeq == 0`.
- Needs SPEC and DECISIONS entries, wire-test updates (`gateway/test/`), and Go tests. This changes the wire protocol, so schedule it separately.

## 3. Expected ranking (to be replaced by P0.3 measurements)

| Rank | Subtasks | Why | Effort | Risk |
| --- | --- | --- | --- | --- |
| 1 | P1.1, P1.2 | O(history) main-thread DB write per token | S to M | Low to medium (what is lost on kill) |
| 2 | P1.3 | O(events x history) on every open | M | Low |
| 3 | P2.1 | Stops snapshot backlog | S | Low |
| 4 | P2.2, P2.3 | Removes O(total text) per update | M | Medium (cache invalidation bugs) |
| 5 | P3.1, P3.2 | Bounds quadratic parse and giant messages | M | Medium (UI behaviour change) |
| 6 | P1.4, P2.4 | Per-token SwiftUI and bookkeeping noise | S to M | Low |
| 7 | P3.3, P3.4 | Memory growth and main-thread first-parse | S to M | Low |
| 8 | P4.x | Structural; only if still slow | L | High |

## 4. Verification for every subtask

- `scripts/check.sh` passes with no new warnings.
- Existing tests are unchanged and pass; new tests are added, not substituted.
- The matching P0.2 benchmark is re-run and the before/after numbers go into `docs/RESULTS.md`.
- Any behaviour or durability decision goes into `docs/DECISIONS.md` as `D-n`.
- Transcript content is identical before and after (a golden-transcript test for P1.3, P2.3 and P3.x).

## 5. Risks and open questions

- Debounced persistence changes crash-time durability (P1.1). Decide and record the acceptable loss window.
- Batched replay must not delay approval prompts that arrive in the replayed tail. Cover this in a P1.3 test.
- Incremental caching (P2.3, P3.3) can show stale text if the revision is not bumped on every mutation path. Audit each mutator in `ACPSessionViewModel.swift` (`appendAssistantText`, `applyToolCallUpdate`, `appendUserChunk`, and others).
- `CodexSessionDetailView.swift` and the Codex view model must get the same treatment where they share the path.
- All numbers are unmeasured until P0.3.
