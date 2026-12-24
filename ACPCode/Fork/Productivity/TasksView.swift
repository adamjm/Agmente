import SwiftUI

/// All open tasks, grouped by time (docs/design/productivity-area-plan.md 6.5). Logic is in `TasksModel`.
struct TasksView: View {
    @StateObject private var model: TasksModel
    @FocusState private var composerFocused: Bool
    @State private var draft = ""
    @State private var showsAllLater = false
    private let service: any ProductivityService

    /// Rows of "Later" shown before "Show all".
    private static let laterPreviewLimit = 20

    /// `queue` and `cache` are optional so the screen can be shown on its own; pass them to keep tasks and copies on the phone.
    init(service: any ProductivityService, queue: PendingTaskQueue? = nil, cache: ProductivityCache? = nil, serverId: String? = nil,
         queueURL: URL? = nil) {
        self.service = service
        _model = StateObject(wrappedValue: TasksModel(service: service, queue: queue, cache: cache, serverId: serverId,
                                                  queueURL: queueURL))
    }

    var body: some View {
        List {
            if model.isOffline {
                Section {
                    OfflineBanner(lastAnswered: model.lastAnswered,
                                  detail: "Nothing can be sent from here. A task you add waits on this phone.",
                                  retry: { Task { await model.load() } })
                    .forkPageRow()
                }
            }
            switch model.state {
            case .loading:
                Section {
                    ProgressView().frame(maxWidth: .infinity)
                }
            case .failed(let message):
                Section {
                    Text(verbatim: message)
                    Button("Try again") { Task { await model.load() } }
                        .forkHitTarget()
                }
            case .loaded:
                loadedContent
            }
        }
        .forkCardList()
        .navigationTitle("Tasks")
        .toolbar {
            if model.canAddTask && model.configured {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        composerFocused = true
                    } label: {
                        Image(systemName: "plus")
                    }
                    .accessibilityLabel("Add a task")
                    .forkHitTarget()
                }
            }
        }
        .safeAreaInset(edge: .bottom) {
            if model.canAddTask && model.configured {
                composer
            }
        }
        .task { await model.load() }
        .refreshable { await model.refresh() }
    }

    @ViewBuilder
    private var loadedContent: some View {
        if !model.configured {
            Section { AgendaSetupView() }
        }
        if !model.sourceErrors.isEmpty {
            Section {
                ForEach(model.sourceErrors) { error in
                    Text(verbatim: TodayRows.sourceErrorLine(error, checkedAt: model.lastAnswered ?? Date()))
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.tone(.error))
                        .forkPageRow()
                }
            }
        }
        if model.configured && !model.hasNothingSaved {
            Section {
                Text(verbatim: "\(model.openCount) open")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        if model.configured && model.isEmpty {
            Section {
                Text(model.hasNothingSaved ? "Nothing saved yet." : "No open tasks")
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        if !model.pendingTaskProposals.isEmpty {
            Section {
                ForEach(Array(model.pendingTaskProposals.enumerated()), id: \.element.id) { index, proposal in
                    if model.isOffline {
                        // Read only while the Mac cannot be reached: nothing can be approved from here (6.4).
                        proposalRow(proposal)
                            .forkCardRow(ForkCardPosition(index: index, count: model.pendingTaskProposals.count))
                    } else {
                        NavigationLink {
                            ProposalReviewView(service: service, proposalId: proposal.id)
                        } label: {
                            proposalRow(proposal)
                        }
                        .forkCardRow(ForkCardPosition(index: index, count: model.pendingTaskProposals.count))
                    }
                }
            } header: {
                ProdSectionHeader(title: "Needs approval")
            }
        }
        if !model.queuedItems.isEmpty {
            Section {
                ForEach(Array(model.queuedItems.enumerated()), id: \.element.id) { index, item in
                    queuedRow(item)
                        .forkCardRow(ForkCardPosition(index: index, count: model.queuedItems.count))
                }
            } header: {
                ProdSectionHeader(title: "Waiting to send")
            }
        }
        ForEach(model.groups) { group in
            let limited = group.section == .later && !showsAllLater
            let shown = limited ? Array(group.tasks.prefix(Self.laterPreviewLimit)) : group.tasks
            Section {
                ForEach(Array(shown.enumerated()), id: \.element.id) { index, task in
                    taskRow(task)
                        .forkCardRow(ForkCardPosition(index: index, count: shown.count))
                }
                if limited && group.tasks.count > Self.laterPreviewLimit {
                    Button("Show all (\(group.tasks.count))") { showsAllLater = true }
                        .forkHitTarget()
                        .forkPageRow()
                }
            } header: {
                ProdSectionHeader(title: group.section.rawValue, detail: "\(group.tasks.count)")
            }
        }
        if let message = model.actionMessage {
            Section {
                Text(verbatim: message)
                    .foregroundStyle(ForkColor.tone(.error))
                    .forkPageRow()
            }
        }
    }

    private var composer: some View {
        HStack(spacing: ForkSpacing.s8) {
            TextField("Add a task", text: $draft)
                .focused($composerFocused)
                .submitLabel(.done)
                .onSubmit(submit)
            Button("Add", action: submit)
                .buttonStyle(.borderless)
                .foregroundStyle(ForkColor.accent)
                .disabled(draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                .forkHitTarget()
        }
        .padding(.leading, ForkSpacing.s16)
        .padding(.trailing, ForkSpacing.s8)
        .padding(.vertical, ForkSpacing.s8)
        .background(Capsule().fill(ForkColor.card))
        .overlay(Capsule().strokeBorder(ForkColor.border, lineWidth: 1))
        .padding(.horizontal, ForkSpacing.s16)
        .padding(.vertical, ForkSpacing.s8)
        .background(ForkColor.page)
    }

    private func submit() {
        let text = draft
        draft = ""
        Task { await model.add(title: text) }
    }

    private func taskRow(_ task: ProdTask) -> some View {
        let done = task.doneAt != nil
        return HStack(alignment: .center, spacing: ForkSpacing.s12) {
            Button {
                Task { await model.complete(task) }
            } label: {
                Image(systemName: done ? "checkmark.circle.fill" : "circle")
                    .font(.title2)
                    .foregroundStyle(done ? ForkColor.tone(.accent) : ForkColor.textSecondary)
            }
            .buttonStyle(.plain)
            .forkHitTarget()
            .disabled(done || model.isOffline || !task.canComplete)
            .accessibilityLabel(done ? "\(task.title), done" : "Mark \(task.title) done")

            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: task.title)
                    .font(ForkType.rowTitle)
                    .strikethrough(done)
                Text(verbatim: model.detail(for: task))
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                if let note = task.assistantNote { AssistantNoteLine(note: note) }
            }
        }
    }

    private func proposalRow(_ proposal: ProdProposal) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            ProdPill(text: "Needs approval", glyph: "exclamationmark.circle", tone: .approval)
            Text(verbatim: proposal.title)
                .font(ForkType.rowTitle)
            Text(verbatim: proposal.summary)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        .accessibilityElement(children: .combine)
    }

    private func queuedRow(_ item: PendingTask) -> some View {
        HStack(spacing: ForkSpacing.s12) {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: item.title)
                    .font(ForkType.rowTitle)
                Text(verbatim: item.refusal ?? "Waiting to send")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            Spacer(minLength: ForkSpacing.s8)
            Button("Remove") {
                model.removeQueued(id: item.id)
            }
            // Borderless, so a tap elsewhere on the row does not remove the task.
            .buttonStyle(.borderless)
            .forkHitTarget()
            .accessibilityLabel("Remove \(item.title) from the queue")
        }
    }
}
