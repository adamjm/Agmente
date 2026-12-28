import Foundation
import ACPClient

// Upcoming screen logic (docs/design/productivity-area-plan.md, section 6.2).
// Text from mail, calendar or the model is shown as plain text by the view (Text(verbatim:)).

/// One row of an Upcoming day, in display order.
enum UpcomingRow: Identifiable, Equatable {
    case event(ProdEvent)
    case due(ProdTask)
    case routine(String)

    var id: String {
        switch self {
        case .event(let event): return "event-\(event.id)"
        case .due(let task): return "due-\(task.id)"
        case .routine(let name): return "routine-\(name)"
        }
    }
}

/// Pure rules for the Upcoming screen. Kept out of the view so they can be tested.
/// Flags are computed by the gateway; this file only passes them through.
enum UpcomingLogic {
    static let maxRowsPerDay = 10

    /// Rows of one day: all-day events first, then timed events by start, then due tasks not yet done, then routines.
    static func rows(for day: ProdDay) -> [UpcomingRow] {
        let allDay = day.events.filter { $0.isAllDay }.sorted { ($0.start, $0.id) < ($1.start, $1.id) }
        let timed = day.events.filter { !$0.isAllDay }.sorted { ($0.start, $0.id) < ($1.start, $1.id) }
        let due = openDue(day)
        return allDay.map(UpcomingRow.event)
            + timed.map(UpcomingRow.event)
            + due.map(UpcomingRow.due)
            + day.routines.map(UpcomingRow.routine)
    }

    /// Due tasks that are not done. A task completed in this session drops out of the day at once.
    static func openDue(_ day: ProdDay) -> [ProdTask] {
        day.due.filter { $0.doneAt == nil }
    }

    /// The first `maxRowsPerDay` rows unless the day is expanded, and how many are hidden.
    static func visible(_ rows: [UpcomingRow], expanded: Bool) -> (shown: [UpcomingRow], hidden: Int) {
        guard !expanded, rows.count > maxRowsPerDay else { return (rows, 0) }
        return (Array(rows.prefix(maxRowsPerDay)), rows.count - maxRowsPerDay)
    }

    /// The number under a strip day: events (tentative ones included) + open due tasks. Routines are not counted.
    /// Nil when zero, so no number is shown.
    static func stripCount(_ day: ProdDay) -> Int? {
        let total = day.events.count + openDue(day).count
        return total > 0 ? total : nil
    }

    /// Header counts, for example "2 events, 1 routine" or "4 due". Empty when there is nothing to count.
    static func countsText(_ day: ProdDay) -> String {
        var parts: [String] = []
        let events = day.events.count
        let routines = day.routines.count
        let due = openDue(day).count
        if events > 0 { parts.append("\(events) \(events == 1 ? "event" : "events")") }
        if routines > 0 { parts.append("\(routines) \(routines == 1 ? "routine" : "routines")") }
        if due > 0 { parts.append("\(due) due") }
        return parts.joined(separator: ", ")
    }

    /// "Tomorrow, Wednesday 13" for tomorrow, else "Thursday 14".
    static func dayTitle(_ day: ProdDay, calendar: Calendar) -> String {
        let name = ProdFormat.format(day.date, .dateTime.weekday(.wide).day())
        return calendar.isDateInTomorrow(day.date) ? "Tomorrow, \(name)" : name
    }

    /// Strip cell text: abbreviated weekday and the day of the month.
    static func stripWeekday(_ day: ProdDay) -> String {
        ProdFormat.format(day.date, .dateTime.weekday(.abbreviated))
    }

    static func stripDayNumber(_ day: ProdDay) -> String {
        ProdFormat.format(day.date, .dateTime.day())
    }

    /// VoiceOver label for a strip cell: "Wednesday 13 January, 3 items" or "..., no items".
    static func stripLabel(_ day: ProdDay) -> String {
        let count = stripCount(day)
        let items: String
        if let count {
            items = "\(count) \(count == 1 ? "item" : "items")"
        } else {
            items = "no items"
        }
        return "\(ProdFormat.day(day.date)), \(items)"
    }

    static func flagTone(_ flag: ProdFlag) -> ForkTone {
        switch flag {
        case .clash: return .error
        case .early, .noTimeSetAside: return .approval
        case .missingPreparation: return .neutral
        }
    }

    static func message(for error: Error) -> String {
        if let productivity = error as? ProductivityError { return productivity.message }
        return "Couldn't load the next days."
    }
}

/// Holds the Upcoming screen's state. The view only renders it.
@MainActor
final class UpcomingModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    @Published private(set) var phase: Phase = .loading
    /// Tomorrow to 14 days ahead, one entry per day, as the service returns them.
    @Published private(set) var days: [ProdDay] = []
    @Published private(set) var checkedAt: Date?
    /// Days whose "Show N more" was tapped.
    @Published private(set) var expandedDays: Set<Date> = []
    /// The strip day the person tapped. Nil means the first day with rows.
    @Published private(set) var selectedDay: Date?
    @Published private(set) var actionError: String?
    /// False when no server is used for calendar, so the screen says how to add one.
    @Published private(set) var calendarInUse = true
    /// The sources that did not answer on the last read, as plain lines.
    @Published private(set) var sourceErrors: [ProdSourceError] = []
    /// False when the gateway does not allow adding tasks from the phone.
    @Published private(set) var canAddTask = true
    /// A reload that failed while days were already on screen. The old days stay.
    @Published private(set) var reloadError: String?
    /// Tasks whose completion is in flight, so a second tap does nothing.
    @Published private(set) var completing: Set<String> = []
    /// The timed event whose detail sheet is open.
    @Published var detailEvent: ProdEvent?

    /// True when the last read could not reach the Mac: the days are a copy and nothing can be done from here (6.4).
    @Published private(set) var isOffline = false
    /// When the days on screen were read.
    @Published private(set) var lastAnswered: Date?
    /// "Worth planning now" (design 6.17), from the last live read. Empty when offline.
    @Published private(set) var worthPlanning: [ProdPlanItem] = []
    /// The tasks whose planning session is being started, so their button shows progress.
    @Published private(set) var startingPlans: Set<String> = []

    private let service: any ProductivityService
    private let cache: ProductivityCache?
    private let serverId: String?
    private let fixedCalendar: Calendar?
    /// Read each time: the gateway's zone is only known after the first answer.
    private var calendar: Calendar { fixedCalendar ?? ProdFormat.calendar }
    private let clock: () -> Date
    private let refreshSeconds: Int
    private var generation = 0

    init(service: any ProductivityService, calendar: Calendar? = nil,
         now: @escaping () -> Date = Date.init, refreshSeconds: Int = 900,
         cache: ProductivityCache? = nil, serverId: String? = nil) {
        self.service = service
        self.cache = cache
        self.serverId = serverId
        self.fixedCalendar = calendar
        self.clock = now
        self.refreshSeconds = refreshSeconds
        ProductivityChangeHub.shared.register(self)
    }

    /// Older than 2 x the refresh interval (plan, common rules).
    var isStale: Bool {
        guard let checkedAt else { return false }
        return clock().timeIntervalSince(checkedAt) > Double(2 * refreshSeconds)
    }

    /// "Next 14 days. Checked at 07:02", naming the day when the check was not today.
    var checkedText: String? {
        checkedAt.map {
            "Next 14 days. " + TodayRows.checkedLine(checkedAt: $0, now: clock(), calendar: calendar)
        }
    }

    /// The section to scroll to for a strip tap. An empty day has no section, so the next one with rows.
    func scrollTarget(for day: ProdDay) -> Date? {
        listDays.first { $0.date >= day.date }?.date ?? listDays.last?.date
    }

    /// All 14 days, for the strip.
    var stripDays: [ProdDay] { days }

    /// Only the days that have rows, for the list.
    var listDays: [ProdDay] { days.filter { !UpcomingLogic.rows(for: $0).isEmpty } }

    /// The strip day shown as selected: the tapped one, else the first day with rows.
    var activeDay: Date? { selectedDay ?? listDays.first?.date }

    var isEmpty: Bool { phase == .loaded && listDays.isEmpty }

    func load() async {
        generation += 1
        let current = generation
        do {
            let answer = try await service.upcomingAndPlanning()
            let fresh = answer.days.sorted { $0.date < $1.date }
            // A newer load started while this one waited: drop this answer.
            guard current == generation else { return }
            days = fresh
            worthPlanning = answer.planning
            phase = .loaded
            reloadError = nil
            isOffline = false
            lastAnswered = clock()
            saveCache(fresh)
            if let selectedDay, !fresh.contains(where: { $0.date == selectedDay }) {
                self.selectedDay = nil
            }
        } catch is CancellationError {
            return
        } catch {
            guard current == generation, !Task.isCancelled else { return }
            // Planning starts a session, so nothing is offered from a copy.
            worthPlanning = []
            isOffline = productivityIsConnectionError(error)
            if isOffline, useCopy() { return }
            if phase == .loaded {
                reloadError = UpcomingLogic.message(for: error)
            } else {
                phase = .failed(UpcomingLogic.message(for: error))
            }
            return
        }
        // The same read gives the checked time, the setup state and which sources did not answer.
        guard let status = try? await service.today(), current == generation else { return }
        checkedAt = status.checkedAt == .distantPast ? nil : status.checkedAt
        calendarInUse = status.calendarInUse
        sourceErrors = status.errors
        canAddTask = status.canAddTask
    }

    /// Offline with nothing read yet: shows the saved days that are still ahead. False when there is no copy.
    private func useCopy() -> Bool {
        guard lastAnswered == nil, let serverId, let copy = cache?.load(serverId: serverId), let at = copy.upcomingAt
        else { return false }
        let today = calendar.startOfDay(for: clock())
        days = copy.upcoming.filter { calendar.startOfDay(for: $0.date) > today }
        lastAnswered = at
        checkedAt = nil
        reloadError = nil
        phase = .loaded
        return true
    }

    private func saveCache(_ fresh: [ProdDay]) {
        guard let cache, let serverId else { return }
        let stamp = clock()
        try? cache.update(serverId: serverId) { content in
            content.upcoming = fresh
            content.upcomingAt = stamp
            content.lastAnswered = stamp
        }
    }

    /// Pull to refresh: the gateway reads its servers, then the days are read.
    func refresh() async {
        await service.refresh()
        await load()
    }

    /// Starts planning for one task of "Worth planning now" and returns the session to open, or nil when none was made.
    /// A session made without its prompt is returned too, with the reason said in `actionError`.
    func plan(_ item: ProdPlanItem) async -> String? {
        guard !isOffline else {
            actionError = "Planning needs your Mac. Nothing was sent."
            return nil
        }
        guard !startingPlans.contains(item.id) else { return nil }
        startingPlans.insert(item.id)
        defer { startingPlans.remove(item.id) }
        do {
            let sessionId = try await service.planTask(serverId: item.serverId, itemId: item.itemId)
            actionError = nil
            return sessionId
        } catch ProductivityError.planPromptNotSent(let sessionId) {
            actionError = ProductivityError.planPromptNotSent(sessionId).message
            return sessionId
        } catch {
            actionError = UpcomingLogic.message(for: error)
            return nil
        }
    }

    func rows(for day: ProdDay) -> [UpcomingRow] { UpcomingLogic.rows(for: day) }

    func visibleRows(for day: ProdDay) -> (shown: [UpcomingRow], hidden: Int) {
        UpcomingLogic.visible(rows(for: day), expanded: expandedDays.contains(day.date))
    }

    func showMore(_ day: ProdDay) {
        expandedDays.insert(day.date)
    }

    func select(_ day: ProdDay) {
        selectedDay = day.date
    }

    func stripCount(_ day: ProdDay) -> Int? { UpcomingLogic.stripCount(day) }

    func dayTitle(_ day: ProdDay) -> String { UpcomingLogic.dayTitle(day, calendar: calendar) }

    func countsText(_ day: ProdDay) -> String { UpcomingLogic.countsText(day) }

    func stripLabel(_ day: ProdDay) -> String { UpcomingLogic.stripLabel(day) }

    /// A tentative event opens its proposal. Any other event has no link.
    func proposalId(for event: ProdEvent) -> String? {
        event.isTentative && !isOffline ? event.proposalId : nil
    }

    /// Marks a due task done, then reads the days again so it drops out of its day.
    func complete(_ task: ProdTask) async {
        guard !isOffline, task.canComplete, !completing.contains(task.id) else { return }
        completing.insert(task.id)
        defer { completing.remove(task.id) }
        actionError = nil
        do {
            try await service.completeTask(id: task.id)
            await load()
        } catch {
            actionError = UpcomingLogic.message(for: error)
        }
    }
}


// MARK: - Gateway change notices (`_acpcode/productivity/changed`)

extension UpcomingModel: ProductivityChangeListener {
    var changeServerId: String? { serverId }
    var watchedChanges: Set<GatewayProductivityChange> { [.items] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await load()
    }
}
