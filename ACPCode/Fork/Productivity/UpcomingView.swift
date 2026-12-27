import SwiftUI

/// The Upcoming list. TodayView owns the Today/Upcoming segment and the navigation title,
/// so this view draws neither. It is embedded below the segment.
struct UpcomingView: View {
    let service: any ProductivityService
    @StateObject private var model: UpcomingModel
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Opens the session that planning made (or the one whose prompt was not sent). Nil keeps the person here.
    private let onOpenSession: ((String) -> Void)?
    /// Opens Tools, for the one line that asks for a calendar. Nil hides the button.
    private let onOpenTools: (() -> Void)?
    /// Opens the session that Return started with the composer's text.
    private let onStartSession: ((ProductivityComposerModel.StartedSession) -> Void)?
    /// False inside Today, which has its own composer.
    private let showsComposer: Bool
    @State private var unsent: UnsentPlan?

    private struct UnsentPlan: Identifiable {
        var id: String
        var message: String
    }

    init(service: any ProductivityService, cache: ProductivityCache? = nil, serverId: String? = nil,
         showsComposer: Bool = true,
         onStartSession: ((ProductivityComposerModel.StartedSession) -> Void)? = nil,
         onOpenSession: ((String) -> Void)? = nil,
         onOpenTools: (() -> Void)? = nil) {
        self.service = service
        self.showsComposer = showsComposer
        self.onStartSession = onStartSession
        self.onOpenSession = onOpenSession
        self.onOpenTools = onOpenTools
        _model = StateObject(wrappedValue: UpcomingModel(service: service, cache: cache, serverId: serverId))
    }

    var body: some View {
        Group {
            switch model.phase {
            case .loading:
                ProgressView()
                    .frame(maxWidth: .infinity, minHeight: 200)
                    .accessibilityLabel("Loading the next days")
            case .failed(let message):
                failure(message)
            case .loaded:
                VStack(alignment: .leading, spacing: 0) {
                    if !model.calendarInUse {
                        AgendaSetupView(onOpenTools: onOpenTools)
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    if model.isOffline {
                        OfflineBanner(lastAnswered: model.lastAnswered, detail: "Nothing can be sent from here.",
                                      retry: { Task { await model.load() } })
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    ForEach(model.sourceErrors) { error in
                        Text(verbatim: TodayRows.sourceErrorLine(error, checkedAt: model.checkedAt ?? Date()))
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.tone(.error))
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    loaded
                }
            }
        }
        .safeAreaInset(edge: .bottom) {
            if showsComposer && !model.isOffline {
                ProductivityComposer(service: service, prompt: "Ask about the next days",
                                     onStarted: onStartSession, allowsTask: model.canAddTask,
                                     onTaskAdded: { Task { await model.refresh() } })
                    .background(ForkColor.page)
            }
        }
        .task { await model.load() }
        .alert("Nothing was planned", isPresented: Binding(get: { unsent != nil }, set: { if !$0 { unsent = nil } }),
               presenting: unsent) { plan in
            Button("Open session") { onOpenSession?(plan.id) }
            Button("Stay here", role: .cancel) {}
        } message: { plan in
            Text(verbatim: plan.message)
        }
        .sheet(item: $model.detailEvent) { event in
            UpcomingEventDetail(event: event)
        }
    }

    /// A session made without its prompt is said before the screen changes: opening it replaces this one.
    private func planned(_ sessionId: String) {
        if let message = model.actionError {
            unsent = UnsentPlan(id: sessionId, message: message)
        } else {
            onOpenSession?(sessionId)
        }
    }

    private var loaded: some View {
        GeometryReader { geometry in
            if geometry.size.width >= 700 && !typeSize.isAccessibilitySize && !model.isOffline {
                UpcomingColumnsView(model: model, service: service, width: geometry.size.width, onPlanned: planned)
            } else {
                dayList
            }
        }
    }

    private var dayList: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: ForkSpacing.s12) {
                    if let text = model.checkedText {
                        Group {
                            if model.isStale {
                                Label(text, systemImage: "exclamationmark.triangle")
                                    .foregroundStyle(ForkColor.tone(.approval))
                                    .accessibilityLabel("Out of date. \(text)")
                            } else {
                                Text(verbatim: text)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                        }
                        .font(ForkType.rowMeta)
                        .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    DayStrip(days: model.stripDays,
                             activeDay: model.activeDay,
                             count: { model.stripCount($0) },
                             label: { model.stripLabel($0) },
                             onSelect: { day in
                                 model.select(day)
                                 if let target = model.scrollTarget(for: day) {
                                     withAnimation { proxy.scrollTo(target, anchor: .top) }
                                 }
                             })
                    if let error = model.actionError ?? model.reloadError {
                        Text(verbatim: error)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.tone(.error))
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    // Inside the scroll view: five entries with notes are taller than a phone screen.
                    if !model.isOffline && !model.worthPlanning.isEmpty {
                        WorthPlanningSection(model: model, onPlanned: planned)
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                    }
                    if model.isEmpty {
                        Text("Nothing in the next 14 days")
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                            .frame(maxWidth: .infinity, minHeight: 120)
                    } else {
                        ForEach(model.listDays) { day in
                            section(day)
                                .id(day.date)
                        }
                    }
                }
                .padding(.vertical, ForkSpacing.s12)
            }
            .refreshable { await model.refresh() }
        }
    }

    private func section(_ day: ProdDay) -> some View {
        let visible = model.visibleRows(for: day)
        return VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            ProdSectionHeader(title: model.dayTitle(day), detail: model.countsText(day))
                .padding(.horizontal, ForkSpacing.rowHorizontal)
            // One card per day, with a divider between rows (wireframe).
            VStack(spacing: 0) {
                ForEach(visible.shown) { row in
                    if row.id != visible.shown.first?.id { Divider() }
                    rowView(row)
                }
            }
            .forkCard()
            .padding(.horizontal, ForkSpacing.rowHorizontal)
            if visible.hidden > 0 {
                Button {
                    model.showMore(day)
                } label: {
                    Text(verbatim: "Show \(visible.hidden) more")
                        .font(ForkType.rowTitle)
                        .foregroundStyle(ForkColor.tone(.accent))
                        .forkHitTarget()
                }
                .padding(.horizontal, ForkSpacing.rowHorizontal)
            }
        }
    }

    @ViewBuilder
    private func rowView(_ row: UpcomingRow) -> some View {
        switch row {
        case .event(let event):
            if let proposalId = model.proposalId(for: event) {
                NavigationLink {
                    ProposalReviewView(service: service, proposalId: proposalId)
                } label: {
                    UpcomingEventRow(event: event)
                }
                .buttonStyle(.plain)
            } else {
                Button {
                    model.detailEvent = event
                } label: {
                    UpcomingEventRow(event: event)
                }
                .buttonStyle(.plain)
            }
        case .due(let task):
            UpcomingDueRow(task: task, isBusy: model.completing.contains(task.id) || model.isOffline) {
                Task { await model.complete(task) }
            }
        case .routine(let name):
            UpcomingRoutineRow(name: name)
        }
    }

    private func failure(_ message: String) -> some View {
        VStack(spacing: ForkSpacing.s12) {
            Text(verbatim: message)
                .font(ForkType.rowTitle)
                .multilineTextAlignment(.center)
            Button {
                Task { await model.load() }
            } label: {
                Text("Try again").forkHitTarget()
            }
        }
        .frame(maxWidth: .infinity, minHeight: 200)
        .padding(ForkSpacing.rowHorizontal)
    }
}

/// A timed or all-day event, or a tentative item. Time moves above the title at accessibility sizes.
private struct UpcomingEventRow: View {
    let event: ProdEvent
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize

    var body: some View {
        let layout = dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s4))
            : AnyLayout(HStackLayout(alignment: .top, spacing: ForkSpacing.s12))
        layout {
            Text(verbatim: timeText)
                .font(ForkType.rowTitle)
                .monospacedDigit()
                .frame(minWidth: 56, alignment: .leading)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: event.title)
                    .font(ForkType.rowTitle)
                    .foregroundStyle(ForkColor.textPrimary)
                if !event.detail.isEmpty {
                    Text(verbatim: event.detail)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if let note = event.assistantNote { AssistantNoteLine(note: note) }
                HStack(spacing: ForkSpacing.s4) {
                    if event.isTentative {
                        ForkBadge(text: "Not set", glyph: "questionmark.circle", tone: .neutral)
                    }
                    ForEach(event.flags, id: \.self) { flag in
                        ForkBadge(text: flag.rawValue, glyph: flag.glyph, tone: UpcomingLogic.flagTone(flag))
                    }
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, ForkSpacing.rowHorizontal)
        .padding(.vertical, ForkSpacing.rowVertical)
        .frame(maxWidth: .infinity, alignment: .leading)
        .overlay {
            if event.isTentative {
                RoundedRectangle(cornerRadius: 12)
                    .strokeBorder(ForkColor.textSecondary, style: StrokeStyle(lineWidth: 1, dash: [5, 4]))
            }
        }
        .contentShape(RoundedRectangle(cornerRadius: 12))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(accessibilityText)
    }

    private var timeText: String {
        event.isAllDay ? "All day" : ProdFormat.time(event.start)
    }

    private var accessibilityText: String {
        var parts = [timeText, event.title]
        if !event.detail.isEmpty { parts.append(event.detail) }
        if let note = event.assistantNote { parts.append(TodayRows.assistantNoteLabel(note)) }
        if event.isTentative { parts.append("Not set") }
        parts.append(contentsOf: event.flags.map(\.rawValue))
        return parts.joined(separator: ", ")
    }
}

/// A due task with a circle to mark it done.
private struct UpcomingDueRow: View {
    let task: ProdTask
    let isBusy: Bool
    let onComplete: () -> Void

    var body: some View {
        HStack(alignment: .center, spacing: ForkSpacing.s12) {
            Text("Due")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: task.title)
                    .font(ForkType.rowTitle)
                    .foregroundStyle(ForkColor.textPrimary)
                if !task.note.isEmpty {
                    Text(verbatim: task.note)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if let note = task.assistantNote { AssistantNoteLine(note: note) }
                if !task.flags.isEmpty {
                    HStack(spacing: ForkSpacing.s4) {
                        ForEach(task.flags, id: \.self) { flag in
                            ForkBadge(text: flag.rawValue, glyph: flag.glyph, tone: UpcomingLogic.flagTone(flag))
                        }
                    }
                }
            }
            Spacer(minLength: 0)
            Button(action: onComplete) {
                Image(systemName: "circle")
                    .font(.title3)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkHitTarget()
            }
            .buttonStyle(.plain)
            .disabled(isBusy || !task.canComplete)
            .accessibilityLabel("Mark \(task.title) done")
        }
        .padding(.horizontal, ForkSpacing.rowHorizontal)
        .padding(.vertical, ForkSpacing.rowVertical)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// A routine that runs on this day. Routines are shown, not counted.
private struct UpcomingRoutineRow: View {
    let name: String

    var body: some View {
        HStack(spacing: ForkSpacing.s8) {
            Image(systemName: "arrow.triangle.2.circlepath")
                .foregroundStyle(ForkColor.textSecondary)
            Text(verbatim: "\(name) runs")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, ForkSpacing.rowHorizontal)
        .padding(.vertical, ForkSpacing.rowVertical)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("Routine \(name)")
    }
}

/// The detail of a timed event: title, time, details and people. Plain text only.
struct UpcomingEventDetail: View {
    let event: ProdEvent
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Text(verbatim: event.title)
                        .font(.title3.weight(.semibold))
                    Text(verbatim: timeText)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if !event.detail.isEmpty {
                    Section("Details") {
                        Text(verbatim: event.detail)
                    }
                }
                if let note = event.assistantNote {
                    Section { AssistantNoteLine(note: note) }
                }
                if !event.people.isEmpty {
                    Section("People") {
                        ForEach(event.people, id: \.self) { person in
                            Text(verbatim: person)
                        }
                    }
                }
            }
            .forkPage()
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button { dismiss() } label: {
                        Text("Done").forkHitTarget()
                    }
                }
            }
        }
    }

    private var timeText: String {
        if event.isAllDay { return "All day" }
        return "\(ProdFormat.day(event.start)), \(ProdFormat.time(event.start)) to \(ProdFormat.time(event.end))"
    }
}

    /// "Worth planning now" (design 6.17): tasks with no time set aside or a missing-preparation note. Offline
    /// it is not shown, because planning starts a session on the Mac.
struct WorthPlanningSection: View {
    @ObservedObject var model: UpcomingModel
    /// The session planning made. `model.actionError` is set when its prompt was not sent.
    let onPlanned: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Worth planning now")
                .font(ForkType.rowTitle)
                .accessibilityAddTraits(.isHeader)
            VStack(spacing: 0) {
                ForEach(Array(model.worthPlanning.enumerated()), id: \.element.id) { index, item in
                    if index > 0 { Divider() }
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: ProposalReviewModel.visible(item.title))
                            .font(ForkType.rowTitle)
                        Text(verbatim: item.reason == .missingPreparation ? ProdFlag.missingPreparation.rawValue
                                                                          : ProdFlag.noTimeSetAside.rawValue)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.tone(.approval))
                        if let note = item.note {
                            AssistantNoteLine(note: note).lineLimit(3)
                        }
                        Button {
                            Task {
                                if let sessionId = await model.plan(item) { onPlanned(sessionId) }
                            }
                        } label: {
                            if model.startingPlans.contains(item.id) {
                                ProgressView()
                            } else {
                                Text("Plan it")
                            }
                        }
                        .buttonStyle(.bordered)
                        .disabled(model.startingPlans.contains(item.id))
                        .accessibilityLabel("Plan \(ProposalReviewModel.visible(item.title))")
                        .accessibilityIdentifier("worthPlanning.plan.\(item.id)")
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(ForkSpacing.s12)
                }
            }
            .background(RoundedRectangle(cornerRadius: 14, style: .continuous).fill(ForkColor.card))
        }
        .padding(.vertical, ForkSpacing.s8)
    }
}
