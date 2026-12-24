import SwiftUI

/// Today when the Mac cannot be reached (docs/design/productivity-area-plan.md 6.4). It shows the phone's copy with its
/// age, and nothing can be approved or changed from here. Tasks added here wait in `queue`.
struct AsleepTodayView: View {
    /// Nil when this phone has never had an answer from the Mac.
    let lastAnswered: Date?
    let cached: ProdToday?
    @ObservedObject var queue: PendingTaskQueue
    let retry: () -> Void
    /// The routine's schedule as a sentence, for example "Morning review was due at 07:00. It runs once when the Mac is back."
    /// The phone cannot know whether it ran, so the caller words it as "was due". Nil leaves that line out.
    var routineNote: String? = nil

    @State private var draft = ""
    @FocusState private var draftFocused: Bool
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize

    var body: some View {
        List {
            Section {
                Text(verbatim: ProdFormat.day(Date()))
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
                OfflineBanner(lastAnswered: lastAnswered, detail: bannerDetail, retry: retry)
                    .forkPageRow()
            }
            copySection
            queueSection
        }
        .forkCardList()
        .safeAreaInset(edge: .bottom) { composer }
    }

    private var composer: some View {
        HStack(spacing: ForkSpacing.s8) {
            TextField("Add a task to send later", text: $draft)
                .focused($draftFocused)
                .submitLabel(.done)
                .onSubmit(queueDraft)
            Button("Add", action: queueDraft)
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

    private var bannerDetail: String {
        [routineNote, "Nothing can be sent from here."]
            .compactMap { $0 }
            .joined(separator: " ")
    }

    @ViewBuilder
    private var copySection: some View {
        if let cached {
            Section {
                let proposals = cached.proposals.filter { $0.state == .pending }
                let events = cached.events
                let tasks = cached.tasks.filter { $0.doneAt == nil }
                let total = proposals.count + events.count + tasks.count
                ForEach(Array(proposals.enumerated()), id: \.element.id) { index, proposal in
                    proposalRow(proposal)
                        .forkCardRow(ForkCardPosition(index: index, count: total))
                }
                ForEach(Array(events.enumerated()), id: \.element.id) { index, event in
                    eventRow(event)
                        .forkCardRow(ForkCardPosition(index: proposals.count + index, count: total))
                }
                ForEach(Array(tasks.enumerated()), id: \.element.id) { index, task in
                    taskRow(task)
                        .forkCardRow(ForkCardPosition(index: proposals.count + events.count + index, count: total))
                }
            } header: {
                ProdSectionHeader(title: "Last night's copy", detail: "From \(OfflineBanner.moment(cached.checkedAt))")
            }
        } else {
            Section {
                Text("Nothing saved yet.")
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            } header: {
                ProdSectionHeader(title: "Last night's copy")
            }
        }
    }

    @ViewBuilder
    private var queueSection: some View {
        if !queue.items.isEmpty {
            queuedRows
        }
    }

    private var queuedRows: some View {
        Section {
            ForEach(Array(queue.items.enumerated()), id: \.element.id) { index, item in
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
                        queue.remove(id: item.id)
                    }
                    .buttonStyle(.borderless)
                    .forkHitTarget()
                    .accessibilityLabel("Remove \(item.title) from the queue")
                }
                .forkCardRow(ForkCardPosition(index: index, count: queue.items.count))
            }
        } header: {
            ProdSectionHeader(title: "Waiting to send")
        }
    }

    private func queueDraft() {
        let text = draft
        draft = ""
        queue.enqueue(title: text)
    }

    private func proposalRow(_ proposal: ProdProposal) -> some View {
        let expired = proposal.expires <= Date()
        return VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            HStack(alignment: .top) {
                Text(verbatim: ProposalReviewModel.visible(proposal.title))
                    .font(ForkType.rowTitle)
                Spacer(minLength: ForkSpacing.s8)
                ProdPill(text: expired ? "Expired" : "Paused",
                         glyph: expired ? "clock.badge.xmark" : "pause.circle", tone: .neutral)
            }
            Text(verbatim: ProposalReviewModel.visible(proposal.summary))
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            Text(expired ? "It has expired. It can't be approved from here."
                         : "You can read it. It can't be approved until your Mac is back.")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            DisclosureGroup("Read it") {
                ForEach(proposal.arguments) { argument in
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: ProposalReviewModel.visible(argument.key))
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                        Text(verbatim: ProposalReviewModel.visible(argument.value))
                            .textSelection(.enabled)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityElement(children: .combine)
                }
            }
        }
    }

    private func eventRow(_ event: ProdEvent) -> some View {
        let layout = dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s4))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: ForkSpacing.s12))
        return layout {
            Text(verbatim: ProdFormat.time(event.start))
                .font(ForkType.rowTitle)
                .monospacedDigit()
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: event.title)
                    .font(ForkType.rowTitle)
                if !event.detail.isEmpty {
                    Text(verbatim: event.detail)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
        }
        .accessibilityElement(children: .combine)
    }

    private func taskRow(_ task: ProdTask) -> some View {
        HStack(spacing: ForkSpacing.s12) {
            Image(systemName: "circle")
                .font(.title2)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: task.title)
                    .font(ForkType.rowTitle)
                if let due = task.due {
                    Text(verbatim: "Due \(due.formatted(.dateTime.weekday(.wide).day().month(.abbreviated)))")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
        }
        .accessibilityElement(children: .combine)
    }
}
