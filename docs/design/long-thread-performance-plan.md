# Long threads: typing and scrolling plan

Status (2026-12-23): steps 1 to 5 built (D-134, D-135; see RESULTS 2026-12-23). Step 7 is built: the forwarding cut (D-136) and ListViewKit 4.12.2 (D-137; see RESULTS 2026-12-23). Step 6 (device trace) is not done. Sections 1, 2 and 5 describe the code before the change. Follows `text-performance-next-steps.md` (N4 and N7) and D-129 to D-132.

Labels: **code** = read in the source; **measured** = small standalone benchmark on an Apple M1, not the app; **inferred** = reasoning only. No device trace was recorded for this review, so the share of each cost on a phone is unknown.

## 1. Symptoms

1. Typing slows when a session has many messages.
2. Scrolling slows when the thread is long.

## 2. Causes, ranked

| # | Cause | Hits | Evidence |
| --- | --- | --- | --- |
| C1 | Resubscribe loop. A replay leaves out a closed `elicitation_request` (`gateway/internal/server/subscribe.go:183`). The phone sees a hole in `seq` and subscribes again from the same place (`AppViewModel+Gateway.swift`, `.gap`), and the next replay has the same hole. RESULTS 2026-11-30 recorded 7,756 superseded subscribes in about 6 s. | Both, plus an incomplete chat | code. That the slow sessions hold such an event is not confirmed |
| C2 | Markdown cache cliff. The cache holds 1,024 entries and `render` walks every markdown, thought and plan entry in order. Above the cap every lookup misses. | Scrolling (older rows parse on main) and streaming (whole thread parsed again per chunk) | measured with `LRUCache.swift`: 1,024 entries give 0 misses on an unchanged second pass, 1,025 give 1,025 |
| C3 | Every keystroke redraws the app shell. `promptText` is published beside `chatMessages` and forwarded through `ServerViewModel` and `AppViewModel`. | Typing | code |
| C4 | Work inside that redraw: full transcript scans (`isStreaming`, open approvals, running strip), and the closed drawer, which stays mounted, rebuilds its session list several times and runs a Core Data fetch per connection with no list in memory (`AppViewModel.cachedSessionSummaries`). | Typing, and typing while streaming | code. The transcript scans grow with the thread; the drawer cost grows with sessions and connections |
| C5 | Per-chunk work on main over all rows: the app diff and then the library diff. | Streaming, typing or scrolling while streaming | measured on a copy: about 4 ms at 1,000 rows, 9 ms at 3,000, 19 ms at 6,000 (a 120 Hz frame is 8.3 ms) |
| C6 | Opening or rotating measures every row on main. | Open, rotation | code |
| C7 | Row cost as it enters or lays out: markdown text built on main, collapsed thoughts parsed and rendered though hidden, tool rows call `sizeThatFits` on every layout pass, and the list lays out all visible rows on every scroll frame. | Scrolling at any length | code |

Checked and ruled out: ListViewKit's scan for visible rows takes about 0.02 ms per frame at 5,000 rows (measured).

## 3. Reducing the volume: show the last 200 rows

The model, storage, copy, diffs, turn numbers and approvals keep the whole transcript. Only the list is cut. This bounds C2, C5 and C6 together.

1. Count **rows** (`ChatEntry`), not messages or turns. One agent turn is one message and can hold hundreds of tool calls.
2. On open, show the last 200 rows. The top row is a button, "Show earlier (N hidden)", which adds 200. It does not load on its own while scrolling.
3. Cut after mapping, in `HighPerformanceChatListView.visibleEntries(from:)`. Keep `rawEntries` whole, so "Show more" and open thoughts survive.
4. Hold the start as an entry id, not a count, so new rows do not slide the window under a reader. If the id is gone, use the default.
5. First version: the window only grows while the session is open, and resets on reopen. Trimming in a live session makes ListViewKit 1.1.8 treat every row as moved.
6. "Show earlier" keeps the reader's place: turn off auto-scroll, clear pending entries, record the first visible row and its offset, apply without animation, then restore the offset.
7. An approval that is still open is never hidden. Extend the window back to it. Find it by its permission options or approval request id, not by status, because a later tool update can overwrite the status.
8. Parse markdown only for rows in the window, and not for collapsed thoughts.

200 is a starting value (inferred), to be set from the trace.

**Folding finished turns** ("12 steps, 3 files changed") is deferred. It does not bound the live turn, "finished" is not reliable for restored transcripts, and it could hide an approval. Reconsider it as a readability feature.

## 4. Order of work

| Step | Change | Check |
| --- | --- | --- |
| 1 | **Replay loop (C1).** The gateway sends a placeholder event at the skipped `seq`; the phone allows one subscribe in flight per session. Needs a D-n entry. | Wire test: a session with a closed elicitation and later events replays with no hole. App test: repeated gaps cause one subscribe |
| 2 | **Approval cards (section 5).** Must land before the window. | Mapper tests for an edit-kind approval, with and without output, ACP and Codex |
| 3 | **Typing (C3, C4).** Move the draft to its own object, read by two small views: the editor (with placeholder and height) and the send button (with the Cmd+Return action). Pass streaming, connection and command state in as values. Cache the transcript scans by `chatRevision`. Read the drawer's rows once per redraw and cache the stored sessions. Reuse one view to size the text. Same for Codex. | 10 draft edits cause 0 publishes on the session, server and app models (10 on the session model today). 10 reads of `isStreaming` cause 1 scan |
| 4 | **Window (section 3).** Also replace the app diff, which is only tested for "empty", with an array compare. | 199, 200, 201 and 1,100 rows; one turn with 800 tool calls; "Show earlier" moves the top row by at most 1 pt; no second parse of unchanged rows |
| 5 | **Row cost (C7).** Keep the tool preview, its remaining count and its height until the payload or width changes. Reuse mapped rows for unchanged segments of a streaming message. | Layout twice with the same payload: one measure |
| 6 | **Trace on the iPhone Air (N2)**, Release build, the slowest real session. | Section 6 |
| 7 | Only if the trace still fails: ListViewKit 4.x, or cut the session-to-app forwarding. | D-n entry first |

Steps 3 and 4 are structural (N4 and N7), which `text-performance-next-steps.md` puts behind a trace. The owner's two reports are the reason to do them now. If that rule should stand, run step 6 straight after step 2.

**ListViewKit.** The app pins 1.1.8; 4.12.2 is current. The new version finds rows with a tree index, measures rows when needed, holds the visible position and lays out less per frame (code). Its API is different (`ListViewAdapter` and `ListViewDiffableDataSource` are gone), so it is a rewrite of the adapter plus device tuning. It does not fix C1 to C4.

## 5. Bugs found on the way

1. **An approval for an edit or write has no card in the chat list.** `ChatEntryMapper` moves file-change calls out of the tool rows, and the file-changes row has no buttons. ACP sessions still show the buttons in the "Running now" strip while the turn runs. Codex sessions have no strip, and their file-change approvals use kind `file`, so no approve button was found inside the session view (code; not run).
2. **A changed diff may not refresh.** The file-changes row hash uses id, path and status, not the diff (`ChatEntry.fileChanges`).

## 6. Trace: what to record

| Run | Pass |
| --- | --- |
| Open, then idle 60 s | At most 2 `gateway replay` begins, no run of `superseded` |
| Open a long session | No hang over 250 ms |
| Scroll to the top and back, twice | Never 3 hitches in a row; no `markdown parse on main` on the second pass |
| Type for 30 s while idle | Under 16 ms of main-thread work per keystroke |
| Type while a long reply streams | Under 4 ms of main-thread work per chunk; keystroke latency under 100 ms |

Also record the row count by kind and peak memory.

## 7. Not covered

- A cold open still replays the whole event log and updates the model per event (P4.3).
- Tool output is stored without a limit. It must stay whole for diffs. The window hides its cost; storage does not shrink.
