import SwiftUI

/// Today / Upcoming segment (local state, 6.1).
enum TodayUpcomingSegment: String, CaseIterable, Identifiable {
    case today = "Today"
    case upcoming = "Upcoming"
    var id: String { rawValue }
}

/// The Today screen (docs/design/productivity-area-plan.md, 6.1). Assumes it sits inside a NavigationStack.
struct TodayView: View {
    @StateObject private var model: TodayModel
    @State private var segment: TodayUpcomingSegment = .today
    /// The approval card that is open on a wide screen.
    @State private var expandedApproval: String?
    /// The approval whose full review is open from a card.
    @State private var reviewing: String?
    @State private var detailEvent: ProdEvent?
    @State private var width: CGFloat = 0
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    private let service: any ProductivityService
    private let cache: ProductivityCache?
    private let serverId: String?
    private let onStartSession: ((ProductivityComposerModel.StartedSession) -> Void)?
    private let onOpenSession: ((String) -> Void)?
    /// Opens Tools, for the one line that asks for a calendar. Nil hides the button.
    private let onOpenTools: (() -> Void)?

    /// `onStartSession` opens the session that Return started with the composer's text. Without it, Return keeps the draft.
    /// `onOpenSession` opens the session that "Plan it" starts in the Upcoming segment.
    /// `cache`, `serverId` and `queueURL` keep the last answer and the queued tasks on the phone for this server.
    init(service: any ProductivityService,
         onStartSession: ((ProductivityComposerModel.StartedSession) -> Void)? = nil,
         cache: ProductivityCache? = nil, serverId: String? = nil, queueURL: URL? = nil,
         onOpenSession: ((String) -> Void)? = nil,
         onOpenTools: (() -> Void)? = nil) {
        self.service = service
        self.cache = cache
        self.serverId = serverId
        self.onStartSession = onStartSession
        self.onOpenSession = onOpenSession
        self.onOpenTools = onOpenTools
        _model = StateObject(wrappedValue: TodayModel(service: service, cache: cache, serverId: serverId,
                                                      queue: PendingTaskQueues.shared(for: queueURL)))
    }

    /// Room for the list and the day timeline side by side. Large text keeps one column.
    private var isWide: Bool { width >= 700 && !dynamicTypeSize.isAccessibilitySize }

    var body: some View {
        HStack(spacing: 0) {
            column
            // Offline the timeline goes too: its tentative items open a review.
            if isWide && segment == .today && !model.isOffline {
                Rectangle().fill(ForkColor.divider).frame(width: 1)
                DayTimeline(events: model.events, service: service, onOpen: { detailEvent = $0 })
                    .frame(width: min(360, width * 0.38))
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .sheet(item: $detailEvent) { UpcomingEventDetail(event: $0) }
        .navigationDestination(item: $reviewing) { ProposalReviewView(service: service, proposalId: $0) }
    }

    private var column: some View {
        VStack(alignment: .leading, spacing: 0) {
            header
            switch segment {
            case .today:
                if model.isOffline {
                    // The Mac cannot be reached: the saved copy, the queue, and no approval (6.4).
                    AsleepTodayView(lastAnswered: model.lastAnswered, cached: model.today, queue: model.queue,
                                    retry: { Task { await model.load() } })
                } else {
                    todayList
                }
            case .upcoming:
                UpcomingView(service: service, cache: cache, serverId: serverId, showsComposer: false,
                             onOpenSession: onOpenSession, onOpenTools: onOpenTools)
            }
            // Outside the switch, so the draft survives a change of segment. Offline, nothing can be sent from here.
            if !model.isOffline {
                ProductivityComposer(service: service,
                                     prompt: composerPrompt,
                                     onStarted: onStartSession,
                                     allowsTask: model.today?.canAddTask ?? true,
                                     onTaskAdded: { Task { await model.refresh() } })
            }
        }
        .background(ForkColor.page)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                NavigationLink {
                    RoutinesView(service: service)
                } label: {
                    Image(systemName: "calendar.badge.clock")
                }
                .accessibilityLabel("Routines")
            }
        }
        .task { await model.load() }
        .task {
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(60))
                if !Task.isCancelled { await model.tick() }
            }
        }
    }

    /// Offers a task only when the gateway can add one.
    private var composerPrompt: String {
        guard segment == .today else { return "Ask about the next days" }
        return model.today?.canAddTask == true ? "Ask or add a task" : "Ask the assistant"
    }

    /// Time beside the title, or above it at accessibility text sizes.
    private var rowLayout: AnyLayout {
        dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s4))
            : AnyLayout(HStackLayout(alignment: .top, spacing: ForkSpacing.s12))
    }

    // MARK: Header

    @ViewBuilder
    private var header: some View {
        if isWide {
            HStack(alignment: .top, spacing: ForkSpacing.s16) {
                titleBlock
                Spacer(minLength: 0)
                segmentPicker.frame(width: 220)
            }
            .padding(.horizontal, ForkSpacing.s16)
            .padding(.vertical, ForkSpacing.s8)
        } else {
            VStack(alignment: .leading, spacing: ForkSpacing.s8) {
                titleBlock
                    .padding(.horizontal, ForkSpacing.s16)
                    .padding(.top, ForkSpacing.s8)
                segmentPicker
                    .padding(.horizontal, ForkSpacing.s16)
                    .padding(.bottom, ForkSpacing.s8)
            }
        }
    }

    private var titleBlock: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            ForkScreenHeader(title: segment == .today || !isWide ? "Today" : "Upcoming")
            if segment == .today || !isWide, let today = model.today {
                checkedLine(today)
            }
        }
    }

    private var segmentPicker: some View {
        Picker("Day view", selection: $segment) {
            ForEach(TodayUpcomingSegment.allCases) { item in
                Text(item.rawValue).tag(item)
            }
        }
        .pickerStyle(.segmented)
    }

    @ViewBuilder
    private func checkedLine(_ today: ProdToday) -> some View {
        let text = "\(ProdFormat.day(today.date)). \(TodayRows.checkedLine(checkedAt: today.checkedAt, now: model.now))"
        if model.isStale {
            Label(text, systemImage: "exclamationmark.triangle")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.tone(.approval))
                .accessibilityLabel("Out of date. \(text)")
        } else {
            Text(verbatim: text)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
    }

    // MARK: List

    private var todayList: some View {
        List {
            if let notice = model.expiredNotice {
                Section {
                    Text(verbatim: notice)
                        .foregroundStyle(ForkColor.tone(.error))
                        .forkPageRow()
                    Button("Dismiss") { model.dismissExpiredNotice() }
                        .forkHitTarget()
                        .forkPageRow()
                }
            }

            if let message = model.errorMessage {
                Section {
                    Text(verbatim: message)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.tone(model.isOffline ? .neutral : .error))
                        .forkPageRow()
                    Button("Try again") { Task { await model.load() } }
                        .forkHitTarget()
                        .forkPageRow()
                }
            }

            if model.today == nil {
                if model.loadState == .loading || model.errorMessage == nil {
                    placeholderRows
                }
            } else {
                approvalsSection
                if !model.calendarInUse {
                    Section { AgendaSetupView(onOpenTools: onOpenTools).forkPageRow() }
                }
                if isWide {
                    wideTasksSection
                } else {
                    daySection
                }
                sourceErrorsSection
            }
        }
        .forkCardList()
        .refreshable { await model.refresh() }
    }

    private var placeholderRows: some View {
        Section {
            ForEach(0..<3, id: \.self) { index in
                Text(verbatim: "Loading your day")
                    .font(ForkType.rowTitle)
                    .forkCardRow(ForkCardPosition(index: index, count: 3))
            }
        }
        .redacted(reason: .placeholder)
        .accessibilityLabel("Loading")
    }

    private var approvalsSection: some View {
        Section {
            if model.approvals.isEmpty {
                Text("Nothing needs you")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkCardRow()
            } else {
                ForEach(Array(model.visibleApprovals.enumerated()), id: \.element.id) { index, proposal in
                    let row = TodayApprovalRow(proposal)
                    if isWide {
                        TodayApprovalCard(service: service, proposal: proposal,
                                     isExpanded: expandedApproval == proposal.id,
                                     toggle: { expandedApproval = expandedApproval == proposal.id ? nil : proposal.id },
                                     review: { reviewing = proposal.id },
                                     onChanged: { Task { await model.load() } })
                            .forkPageRow()
                    } else {
                    NavigationLink {
                        ProposalReviewView(service: service, proposalId: proposal.id)
                    } label: {
                        HStack(alignment: .top, spacing: ForkSpacing.s12) {
                            Image(systemName: row.glyph)
                                .foregroundStyle(ForkColor.tone(.approval))
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                                Text(verbatim: row.title)
                                    .font(ForkType.rowTitle)
                                ProposalPreviewLines(preview: row.preview, note: row.summary)
                            }
                        }
                        .accessibilityElement(children: .ignore)
                        .accessibilityLabel(row.accessibilityLabel)
                    }
                    .forkCardRow(ForkCardPosition(index: index, count: model.visibleApprovals.count))
                    }
                }
                if model.hiddenApprovalCount > 0 {
                    Button("Show all (\(model.approvals.count))") { model.showAllApprovals() }
                        .forkHitTarget()
                        .forkPageRow()
                }
            }
        } header: {
            ProdSectionHeader(title: "Needs approval",
                              detail: model.approvals.isEmpty ? nil : "\(model.approvals.count)")
        }
    }

    private var daySection: some View {
        Section {
            let items = model.dayItems
            if items.isEmpty {
                Text("No events today")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            } else {
                ForEach(Array(items.enumerated()), id: \.element.id) { index, item in
                    Group {
                        switch item {
                        case .event(let event): eventItem(event)
                        case .task(let task): taskRow(task)
                        }
                    }
                    .forkCardRow(ForkCardPosition(index: index, count: items.count))
                }
            }
        } header: {
            ProdSectionHeader(
                title: "Your day",
                detail: TodayRows.daySummary(events: model.events.count, tasks: model.openTasks.count))
        }
    }

    /// Beside the timeline, the list holds only what the timeline does not: all-day events and tasks.
    private var wideTasksSection: some View {
        Section {
            let items = model.dayItems.filter { item in
                if case .event(let event) = item { return event.isAllDay }
                return true
            }
            if items.isEmpty {
                Text("No tasks today")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            } else {
                ForEach(Array(items.enumerated()), id: \.element.id) { index, item in
                    Group {
                        switch item {
                        case .event(let event): eventItem(event)
                        case .task(let task): taskRow(task)
                        }
                    }
                    .forkCardRow(ForkCardPosition(index: index, count: items.count))
                }
            }
        } header: {
            ProdSectionHeader(title: "Tasks", detail: nil)
        }
    }

    /// A tentative event is not in the calendar yet: it says so and opens its proposal.
    @ViewBuilder
    private func eventItem(_ event: ProdEvent) -> some View {
        if event.isTentative, let proposalId = event.proposalId {
            NavigationLink {
                ProposalReviewView(service: service, proposalId: proposalId)
            } label: {
                eventRow(event)
            }
        } else {
            eventRow(event)
        }
    }

    private func eventRow(_ event: ProdEvent) -> some View {
        rowLayout {
            Text(verbatim: event.isAllDay ? "All day" : ProdFormat.time(event.start))
                .font(ForkType.rowTitle)
                .monospacedDigit()
                .frame(minWidth: 52, alignment: .leading)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: event.title)
                    .font(ForkType.rowTitle)
                let second = TodayRows.eventSecondLine(event)
                if !second.isEmpty {
                    Text(verbatim: second)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if let note = event.assistantNote { AssistantNoteLine(note: note) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if event.isTentative {
                ForkBadge(text: "Not set", glyph: "questionmark.circle")
            }
            ForEach(event.flags, id: \.self) { flag in
                ForkBadge(text: flag.rawValue, glyph: flag.glyph, tone: .approval)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(TodayRows.eventLabel(event))
    }

    private func taskRow(_ task: ProdTask) -> some View {
        rowLayout {
            Text("Task")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
                .frame(minWidth: 52, alignment: .leading)
            HStack(alignment: .top, spacing: ForkSpacing.s8) {
                Button {
                    Task { await model.completeTask(id: task.id) }
                } label: {
                    Image(systemName: "circle")
                        .font(.title3)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkHitTarget()
                }
                // Borderless, so a tap on the row does not mark the task done.
                .buttonStyle(.borderless)
                .disabled(!task.canComplete)
                .accessibilityLabel(TodayRows.taskDoneLabel(task))
                VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                    Text(verbatim: task.title)
                        .font(ForkType.rowTitle)
                    if !task.note.isEmpty {
                        Text(verbatim: task.note)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                    if let note = task.assistantNote { AssistantNoteLine(note: note) }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(TodayRows.taskLabel(task))
            }
        }
    }

    private var sourceErrorsSection: some View {
        Group {
            ForEach(model.sourceErrors) { error in
                Section {
                    Text(verbatim: TodayRows.sourceErrorLine(error, checkedAt: model.today?.checkedAt ?? model.now))
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.tone(.error))
                        .forkPageRow()
                    Button("Try again") { Task { await model.refresh() } }
                        .forkHitTarget()
                        .forkPageRow()
                }
            }
        }
    }
}
