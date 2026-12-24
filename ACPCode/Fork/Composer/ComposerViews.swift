import SwiftUI
#if os(iOS)
import UIKit
#endif

/// The send rule both composers use: connected, a session is open, no turn is running, and something to send.
enum ComposerSendRules {
    static func hasText(_ text: String) -> Bool {
        !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    static func canSend(isReady: Bool, text: String, hasImages: Bool, hasCommand: Bool) -> Bool {
        isReady && (hasText(text) || hasImages || hasCommand)
    }
}

/// Measures the composer editor height. One sizing text view is reused for every measurement, instead of one per call.
@MainActor
enum ComposerEditorHeight {
#if os(iOS)
    private static let sizingTextView: UITextView = {
        let textView = UITextView()
        textView.isScrollEnabled = false
        return textView
    }()

    /// The same result as `PromptComposerTextFieldHeight.iOS`, measured with the shared text view.
    static func iOS(text: String, width: CGFloat, font: UIFont) -> CGFloat {
        let inset = sizingTextView.textContainerInset
        let baseHeight = font.lineHeight + inset.top + inset.bottom
        let maximumHeight = 7 * font.lineHeight + inset.top + inset.bottom
        guard width > 0 else {
            return max(36, min(maximumHeight, ceil(baseHeight)))
        }
        sizingTextView.font = font
        sizingTextView.text = text.isEmpty ? " " : text
        let size = sizingTextView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude))
        return max(36, min(maximumHeight, ceil(max(baseHeight, size.height))))
    }
#endif
}

/// The layout that differs between the ACP and Codex composers. The values are the ones each composer used before.
struct ComposerEditorStyle {
    let editorPadding: EdgeInsets
    let placeholderPadding: EdgeInsets
    let accessibilityIdentifier: String?
    /// Puts the prompt actions into the focused scene, so Cmd+Return and Cmd+. work while the editor has focus.
    let sendsFromScene: Bool

    static let acp = ComposerEditorStyle(
        editorPadding: EdgeInsets(top: 4, leading: 6, bottom: 0, trailing: 6),
        placeholderPadding: EdgeInsets(top: 12, leading: 11, bottom: 0, trailing: 0),
        accessibilityIdentifier: nil,
        sendsFromScene: true
    )

    static let codex = ComposerEditorStyle(
        editorPadding: EdgeInsets(top: 4, leading: 10, bottom: 4, trailing: 10),
        placeholderPadding: EdgeInsets(top: 12, leading: 16, bottom: 12, trailing: 16),
        accessibilityIdentifier: "codexPromptEditor",
        sendsFromScene: false
    )
}

/// The prompt editor and its placeholder. It alone reads the draft text, so typing redraws only this view.
struct ComposerEditor: View {
    @ObservedObject var draft: ComposerDraft
    var isFocused: FocusState<Bool>.Binding
    /// Connected, a session is open, and no turn is running.
    var isReady: Bool
    var hasImages: Bool
    var hasCommand: Bool
    var canCancel: Bool
    var placeholder: String
    var style: ComposerEditorStyle
    /// Runs when the send rule holds: a tap on Send, or Return.
    var onSend: () -> Void
    var onCancel: () -> Void

    @State var measuredWidth: CGFloat = 0

    private var canSend: Bool {
        ComposerSendRules.canSend(isReady: isReady, text: draft.text, hasImages: hasImages, hasCommand: hasCommand)
    }

    private func send() {
        guard canSend else { return }
        onSend()
    }

    private var editorHeight: CGFloat {
#if os(iOS)
        ComposerEditorHeight.iOS(text: draft.text, width: measuredWidth, font: UIFont.preferredFont(forTextStyle: .body))
#else
        PromptComposerTextFieldHeight.fallback(text: draft.text, width: measuredWidth)
#endif
    }

    private var sceneActions: PromptComposerActions {
        PromptComposerActions(canSend: canSend, send: send, canCancel: canCancel, cancel: onCancel)
    }

    @ViewBuilder
    private func identified<Content: View>(_ content: Content) -> some View {
        if let identifier = style.accessibilityIdentifier {
            content.accessibilityIdentifier(identifier)
        } else {
            content
        }
    }

    var body: some View {
        let editor = identified(
            PromptComposerTextField(
                text: $draft.text,
                isFocused: isFocused,
                canSend: canSend,
                onSend: send
            )
            .frame(height: editorHeight)
            .background(
                GeometryReader { geo in
                    Color.clear
                        .onAppear { measuredWidth = geo.size.width }
                        .onChange(of: geo.size.width) { _, newWidth in
                            measuredWidth = newWidth
                        }
                }
            )
            .padding(style.editorPadding)
            .font(.body)
            .scrollContentBackground(.hidden)
        )

        let stack = ZStack(alignment: .topLeading) {
            editor
            if draft.text.isEmpty && !hasImages {
                Text(placeholder)
                    .font(.body)
                    .foregroundStyle(ForkColor.textSecondary)
                    .padding(style.placeholderPadding)
                    .allowsHitTesting(false)
            }
        }

        if style.sendsFromScene {
            stack.focusedSceneValue(\.promptComposerActions, sceneActions)
        } else {
            stack
        }
    }
}

/// The ACP send and stop button. Its look is the one the composer always had.
struct ComposerSendButton: View {
    @ObservedObject var draft: ComposerDraft
    var isReady: Bool
    var hasImages: Bool
    var hasCommand: Bool
    var isStreaming: Bool
    var isConnected: Bool
    var canCancel: Bool
    var send: () -> Void
    var cancel: () -> Void

    var body: some View {
        let canSend = ComposerSendRules.canSend(isReady: isReady, text: draft.text, hasImages: hasImages, hasCommand: hasCommand)
        Button {
            if isStreaming {
                cancel()
            } else if canSend {
                send()
            }
        } label: {
            Image(systemName: isStreaming ? "stop.fill" : "arrow.up")
                .font(.system(size: 15, weight: .bold))
                .foregroundStyle(isStreaming ? Color.primary : Color.white)
                .frame(width: 32, height: 32)
                .background(
                    Circle()
                        .fill(isStreaming ? ForkColor.sidebarSelected : (isConnected ? ForkColor.buttonPrimary : ForkColor.controlBorder))
                )
                .forkHitTarget()
                .accessibilityLabel(isStreaming ? "Stop response" : "Send message")
        }
        .disabled(!(canSend || canCancel))
        .buttonStyle(.plain)
    }
}

/// The Codex send, stop and reset button. Its look and actions are the ones the Codex composer always had.
struct CodexComposerSendButton: View {
    @ObservedObject var draft: ComposerDraft
    var isReady: Bool
    var hasImages: Bool
    var hasCommand: Bool
    var isStreaming: Bool
    var isConnected: Bool
    var canCancel: Bool
    var canReset: Bool
    var send: () -> Void
    var interrupt: () -> Void
    var reset: () -> Void

    var body: some View {
        let canSend = ComposerSendRules.canSend(isReady: isReady, text: draft.text, hasImages: hasImages, hasCommand: hasCommand)
        Button {
            if canCancel {
                interrupt()
            } else if canReset {
                reset()
            } else {
                send()
            }
        } label: {
            let showsPendingAction = isStreaming
            Image(systemName: showsPendingAction ? "stop.fill" : "paperplane.fill")
                .accessibilityLabel(showsPendingAction ? "Stop response" : "Send message")
                .font(.headline.weight(.bold))
                .foregroundStyle(showsPendingAction ? Color.primary : Color.white)
                .frame(width: 44, height: 44)
                .background(
                    Circle()
                        .fill(showsPendingAction ? ForkColor.sidebarSelected : (isConnected ? ForkColor.buttonPrimary : ForkColor.controlBorder))
                )
                .overlay(
                    Circle()
                        .stroke(ForkColor.controlBorder, lineWidth: showsPendingAction ? 1 : 0)
                )
        }
        .disabled(!canSend && !canCancel && !canReset)
        .buttonStyle(.plain)
        .accessibilityLabel(
            canCancel ? "Stop" : (canReset ? "Reset" : "Send")
        )
        .accessibilityIdentifier("codexSendButton")
    }
}
