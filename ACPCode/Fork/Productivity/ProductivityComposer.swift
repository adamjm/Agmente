import Combine
import Foundation
import SwiftUI

/// Logic for the "Ask or add a task" field (6.1). Return starts a workspace session with the text;
/// the "Add as task" chip adds a task. The chip reuses one client id per text, so a retry cannot add twice.
@MainActor
final class ProductivityComposerModel: ObservableObject {
    struct StartedSession: Equatable {
        let sessionId: String
        let prompt: String
    }

    @Published var draft = ""
    @Published private(set) var isBusy = false
    /// True while a session starts. The agent can take several seconds, so the screen says so.
    @Published private(set) var isStarting = false
    @Published private(set) var errorMessage: String?

    private let service: any ProductivityService
    private var taskAttempt: (text: String, clientId: UUID)?
    /// A session that was made but has not taken the text yet. The next Return sends to it, not to another new one.
    private var unsentSessionId: String?

    init(service: any ProductivityService) {
        self.service = service
    }

    var trimmedDraft: String {
        draft.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// The "Add as task" chip shows only when there is text.
    var canAddTask: Bool { !trimmedDraft.isEmpty && !isBusy }
    var canStart: Bool { !trimmedDraft.isEmpty && !isBusy }

    /// Starts a workspace session, with the tools the New session screen would switch on, and sends it the text.
    /// The caller only opens it. The draft is cleared once the text is sent, and kept on any error.
    func startSession() async -> StartedSession? {
        let text = trimmedDraft
        guard !text.isEmpty, !isBusy else { return nil }
        isBusy = true
        isStarting = true
        defer { isBusy = false; isStarting = false }
        do {
            errorMessage = nil
            let id: String
            if let kept = unsentSessionId {
                // One more try only: a session that has gone since must not block every later one.
                unsentSessionId = nil
                id = kept
            } else {
                let tools = try await service.toolsServers().map(\.server).filter(NewAssistantSessionModel.startsOn).map(\.id)
                id = try await service.startSession(serverIds: tools, shell: false)
                unsentSessionId = id
            }
            try await service.sendPrompt(sessionId: id, text: text)
            unsentSessionId = nil
            // Text typed while the request ran is kept.
            if trimmedDraft == text { draft = "" }
            return StartedSession(sessionId: id, prompt: text)
        } catch let error as ProductivityError {
            errorMessage = error.message
        } catch {
            errorMessage = "Something went wrong. Try again."
        }
        return nil
    }

    /// For a screen that cannot open a session. The draft is kept.
    func reportCannotStart() {
        errorMessage = "Can't start a session from this screen. Start one from the menu."
    }

    /// Adds the text as a task. Returns the task on success and clears the draft.
    func addTask() async -> ProdTask? {
        let text = trimmedDraft
        guard !text.isEmpty, !isBusy else { return nil }
        let clientId: UUID
        if let attempt = taskAttempt, attempt.text == text {
            clientId = attempt.clientId
        } else {
            clientId = UUID()
            taskAttempt = (text, clientId)
        }
        isBusy = true
        defer { isBusy = false }
        do {
            let task = try await service.addTask(title: text, clientId: clientId)
            // Text typed while the request ran is kept.
            if trimmedDraft == text { draft = "" }
            taskAttempt = nil
            errorMessage = nil
            return task
        } catch {
            errorMessage = (error as? ProductivityError)?.message ?? "Something went wrong. Try again."
            // A final refusal ends this client id: the next send of the same text gets a new one. Anything that may
            // still reach the gateway keeps the id, so a retry cannot create the task twice.
            if !productivityCanRetrySameId(error) { taskAttempt = nil }
        }
        return nil
    }
}

/// The composer field with its two actions. Text from the field is sent as typed; nothing is rendered as Markdown.
struct ProductivityComposer: View {
    @StateObject private var model: ProductivityComposerModel
    @Environment(\.verticalSizeClass) private var verticalSizeClass
    private let prompt: String
    private let onStarted: ((ProductivityComposerModel.StartedSession) -> Void)?
    private let onTaskAdded: () -> Void
    /// False when the gateway does not allow adding tasks from the phone; the chip is then not shown.
    private let allowsTask: Bool

    init(service: any ProductivityService,
         prompt: String = "Ask or add a task",
         onStarted: ((ProductivityComposerModel.StartedSession) -> Void)? = nil,
         allowsTask: Bool = true,
         onTaskAdded: @escaping () -> Void = {}) {
        _model = StateObject(wrappedValue: ProductivityComposerModel(service: service))
        self.prompt = prompt
        self.onStarted = onStarted
        self.allowsTask = allowsTask
        self.onTaskAdded = onTaskAdded
    }

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            if model.isStarting {
                HStack(spacing: ForkSpacing.s8) {
                    ProgressView()
                    Text("Starting a session")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                .accessibilityElement(children: .combine)
            }
            if let message = model.errorMessage {
                Text(verbatim: message)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.tone(.error))
            }
            if model.canAddTask && allowsTask {
                Button {
                    Task { if await model.addTask() != nil { onTaskAdded() } }
                } label: {
                    Label("Add as task", systemImage: "checkmark.circle")
                        .font(ForkType.rowMeta)
                }
                .forkHitTarget()
                .accessibilityHint("Adds the text as a task")
            }
            HStack(spacing: ForkSpacing.s8) {
                TextField(prompt, text: $model.draft)
                    .font(ForkType.rowTitle.weight(.regular))
                    .submitLabel(.send)
                    .onSubmit {
                        guard model.canStart else { return }
                        // Without someone to open it, the session would run out of sight.
                        guard let onStarted else {
                            model.reportCannotStart()
                            return
                        }
                        Task {
                            if let started = await model.startSession() { onStarted(started) }
                        }
                    }
                    .accessibilityHint(onStarted == nil ? "" : "Return starts a session with this text")
            }
            .padding(.leading, ForkSpacing.s16)
            .padding(.trailing, ForkSpacing.s16)
            .padding(.vertical, composerInnerPadding)
            .background(Capsule().fill(ForkColor.card))
            .overlay(Capsule().strokeBorder(ForkColor.border, lineWidth: 1))
        }
        .padding(.horizontal, ForkSpacing.s16)
        .padding(.vertical, verticalSizeClass == .compact ? ForkSpacing.s4 : ForkSpacing.s8)
    }

    /// Smaller at compact height, so the composer stays a short row (plan 27.2, item 9).
    private var composerInnerPadding: CGFloat {
        verticalSizeClass == .compact ? ForkSpacing.s8 : ForkSpacing.s12
    }
}
