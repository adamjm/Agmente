# UI and notification fixes — 2026-12-22

## Owner decisions
- Thinking traces: collapsible and collapsed by default.
- Composer: grow through seven lines, then scroll.
- Approval notifications: use all appropriate channels without duplicate alerts.
- Completion notifications: retain the generic `Turn finished` body; do not include agent output.
- Delivery remains background-only, matching the existing policy.

## Evidence and change points

### 1. Thinking traces
- iOS uses `ChatTranscriptContainerView` → `HighPerformanceChatListView` in both `SessionDetailView.swift` and `CodexSessionDetailView.swift`.
- `HighPerformanceChatListView.isThoughtExpanded` currently returns true for every streaming thought, and `toggleThoughtExpansion` refuses to toggle a streaming entry. That makes streaming traces impossible to collapse.
- `ThoughtRowView` already has header toggling and a default `isExpanded = false`; preserve that row API.
- Change the list state so expansion is only the explicit per-entry set, remove the streaming toggle guard, and make the row re-render on toggle. Keep streaming indication separate from expansion.
- Apply the same default-collapsed behavior to the macOS SwiftUI fallback thought cards, where streaming currently forces expansion.

### 2. Composer sizing
- Both session views previously capped `textEditorHeight` at a fixed 110 points; the final implementation uses the shared helper below.
- The iOS representable already uses a scrollable `UITextView`; the macOS representable uses a vertical `NSScrollView`/`NSTextView`.
- Centralize the formulas in `PromptComposerTextFieldHeight`: compute content height, cap it at seven line heights plus vertical insets, and apply that height explicitly in both session views. The native view remains scrollable at the cap.
- Update both `SessionDetailView.swift` and `CodexSessionDetailView.swift`; keep the existing send/return-key behavior unchanged.

### 3. Reply/result selection and copying
- macOS fallback text already uses `.textSelection(.enabled)`.
- iOS markdown rows already use `MarkdownTextView` with an `LTXLabel` that MarkdownView 3.6.2 initializes with `isSelectable = true`; preserve that native partial-selection path and the whole-row copy controller.
- `ToolCallRowView.outputLabel` is a `UILabel`, which cannot provide partial text selection. Replace only the output display with a non-editable, selectable `UITextView`, preserving the existing font, truncation, visibility, and layout calculations.
- Keep `MessageCopyController` for whole-row Copy/VoiceOver actions; partial selection uses the native text view’s selection/copy menu.

### 4. Notifications
- Gateway approval creation already calls `pushNotify(push.ApprovalNeeded, …)` in `gateway/internal/server/approvals.go`.
- The app has three existing channels: gateway APNs, `ApprovalLocalNotifier` for background fallback when no remote push is registered, and `ApprovalLiveActivityCoordinator` for the approval Live Activity.
- Preserve the no-duplicate rule: do not add a local alert when a remote push is registered, and keep foreground suppression. Ensure a live approval refresh synchronizes the inbox/Live Activity and uses the local fallback when appropriate.
- Direct ACP/Codex approvals do not use the gateway inbox. Reuse `ApprovalLocalNotifier` for their background local alert, but skip gateway servers there because `refreshGatewayApprovals` already handles them.
- Completed-stop delegate methods in `ServerViewModel` and `CodexServerViewModel` provide the direct-server local completion alert. Gateway completion remains the existing APNs `push.TurnEnded` path; neither path includes agent output.
- `gateway/internal/server/supervisor.go` already calls `pushNotify` for non-error turn completion. Keep `push.TurnEnded` and its generic `Turn finished` payload; do not add prompt, assistant, or tool output to the notification.
- Add focused regression coverage for the approval trigger/channel decision and the completion trigger where the existing tests do not cover it.

## Execution order
1. Transcript collapse/default state and selection behavior.
2. Composer height in both session views.
3. Approval/live-activity synchronization and completion notification regression coverage.
4. Run the narrow Swift and gateway tests that exercise the changed paths; report any platform verification that cannot be performed here.

## Verification limits
- Simulators are available for UI verification. APNs delivery still requires the owner’s Apple key and a real device; unit tests can cover notification state, payload, and trigger logic only.

## Verification performed
- `LocalApprovalNotifierTests`: 14 tests passed.
- `ChatThoughtExpansionTests`: streaming thought starts collapsed and toggles in both directions.
- `MessageCopyTests`: 13 tests passed, including native partial selection for tool output.
- `PromptComposerHeightTests`: iOS and fallback growth/cap tests passed.
- Gateway `internal/push` and focused server push tests passed.
- macOS build with `CODE_SIGNING_ALLOWED=NO` succeeded.
- Simulator UI was launched. Return automation sent separate prompts instead of inserting lines, so composer height was verified with deterministic tests rather than a visual measurement. Real-device APNs delivery was not tested.
