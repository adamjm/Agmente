import Combine
import Foundation

/// Logic for the Today screen (docs/design/productivity-area-plan.md, 6.1). The view only renders this.
/// Everything here is computed from `ProdToday` and the clock, so tests need no view.
@MainActor
final class TodayModel: ObservableObject {
    enum LoadState: Equatable {
        case idle
        case loading
        case loaded
    }

    /// Approvals shown before "Show all (N)".
    static let approvalPreviewLimit = 5

    @Published private(set) var loadState: LoadState = .idle
    /// The last answer from the gateway. Kept when a later refresh fails, so the screen still shows it.
    @Published private(set) var today: ProdToday?
    /// Set when the last load failed. Shown above the cached copy, or alone when there is none.
    @Published private(set) var errorMessage: String?
    /// True when the last failure was "no gateway connection" (6.4).
    @Published private(set) var isOffline = false
    @Published private(set) var showsAllApprovals = false
    /// Set when an approval that was on screen expired before it was answered.
    @Published private(set) var expiredNotice: String?

    private let service: any ProductivityService
    private let clock: () -> Date
    private let refreshSeconds: Int
    /// Approvals on screen after the last load, with their expiry.
    private var shownApprovals: [String: Date] = [:]
    /// Only the newest load may set the screen; an older answer that arrives late is dropped.
    private var loadGeneration = 0
    private var completingTasks: Set<String> = []

    init(service: any ProductivityService, now: @escaping () -> Date = Date.init, refreshSeconds: Int = 900) {
        self.service = service
        self.clock = now
        self.refreshSeconds = refreshSeconds
    }

    var now: Date { clock() }

    // MARK: Loading

    /// Reads `today`. A failure keeps the cached copy and sets `errorMessage`.
    func load() async {
        loadGeneration += 1
        let generation = loadGeneration
        if today == nil { loadState = .loading }
        do {
            let fresh = try await service.today()
            guard generation == loadGeneration else { return }
            let expired = await aShownApprovalExpired(in: fresh)
            guard generation == loadGeneration else { return }
            if expired { expiredNotice = "Expired. Nothing was sent." }
            today = fresh
            shownApprovals = Dictionary(approvals.map { ($0.id, $0.expires) }, uniquingKeysWith: { first, _ in first })
            errorMessage = nil
            isOffline = false
            loadState = .loaded
        } catch is CancellationError {
            if generation == loadGeneration, today == nil { loadState = .idle }
        } catch {
            guard generation == loadGeneration else { return }
            show(error)
            loadState = today == nil ? .idle : .loaded
        }
    }

    /// Pull to refresh: the gateway reads its servers, then the screen is read.
    func refresh() async {
        await service.refresh()
        await load()
    }

    /// Marks a task done, then reads the screen again. A second tap while the first is running does nothing.
    func completeTask(id: String) async {
        guard !completingTasks.contains(id) else { return }
        completingTasks.insert(id)
        defer { completingTasks.remove(id) }
        do {
            try await service.completeTask(id: id)
        } catch {
            show(error)
            return
        }
        await load()
    }

    /// Called on a timer while the screen is shown, so expiry and staleness follow the clock.
    func tick() async {
        let current = now
        if shownApprovals.values.contains(where: { $0 <= current }) {
            await load()
        } else {
            objectWillChange.send()
        }
    }

    private func show(_ error: any Error) {
        errorMessage = (error as? ProductivityError)?.message ?? "Something went wrong. Try again."
        isOffline = (error as? ProductivityError) == .offline
    }

    func showAllApprovals() {
        showsAllApprovals = true
    }

    /// Approvals still waiting and not yet expired at `now`, in the order the gateway sent them.
    var approvals: [ProdProposal] {
        let current = now
        return (today?.proposals ?? []).filter { $0.state == .pending && $0.expires > current }
    }

    var visibleApprovals: [ProdProposal] {
        showsAllApprovals ? approvals : Array(approvals.prefix(Self.approvalPreviewLimit))
    }

    var hiddenApprovalCount: Int {
        approvals.count - visibleApprovals.count
    }

    /// Events in start order. Events are never cut.
    var events: [ProdEvent] {
        (today?.events ?? []).sorted { $0.start < $1.start }
    }

    /// Tasks not yet done, with due times first, then tasks with no time.
    var openTasks: [ProdTask] {
        (today?.tasks ?? [])
            .filter { $0.doneAt == nil }
            .sorted { lhs, rhs in
                switch (lhs.due, rhs.due) {
                case let (l?, r?): return l < r
                case (_?, nil): return true
                case (nil, _?): return false
                case (nil, nil): return false
                }
            }
    }

    /// Events and tasks in one list for "Your day". A task sits at its due time; a task with none goes last.
    var dayItems: [TodayDayItem] {
        let items = events.map(TodayDayItem.event) + openTasks.map(TodayDayItem.task)
        return items.enumerated().sorted { lhs, rhs in
            let l = lhs.element.sortTime, r = rhs.element.sortTime
            if l != r { return l < r }
            return lhs.offset < rhs.offset
        }.map(\.element)
    }

    // MARK: Freshness

    /// "Stale": `checkedAt` older than twice the refresh interval (6.1 common rules).
    var isStale: Bool {
        guard let checkedAt = today?.checkedAt, checkedAt != .distantPast else { return false }
        return now.timeIntervalSince(checkedAt) > Double(2 * refreshSeconds)
    }

    /// False when the gateway has no calendar or task server mapped yet.
    var isConfigured: Bool { today?.configured ?? true }

    /// Source errors reported by the gateway, shown per source.
    var sourceErrors: [ProdSourceError] {
        today?.errors ?? []
    }

    // MARK: Expiry

    /// True only when the gateway's own record says an approval that was on screen expired. One that left the list
    /// because it was answered elsewhere must not be reported as "Nothing was sent".
    private func aShownApprovalExpired(in fresh: ProdToday) async -> Bool {
        let current = now
        for (id, expires) in shownApprovals {
            var record = fresh.proposals.first { $0.id == id }
            if record == nil, expires <= current { record = try? await service.proposal(id: id) }
            guard let record else { continue }
            if record.state == .expired || (record.state == .pending && record.expires <= current) { return true }
        }
        return false
    }

    func dismissExpiredNotice() {
        expiredNotice = nil
    }
}

/// One row of "Your day": an event or an open task.
enum TodayDayItem: Equatable, Identifiable {
    case event(ProdEvent)
    case task(ProdTask)

    var id: String {
        switch self {
        case .event(let e): return "event-\(e.id)"
        case .task(let t): return "task-\(t.id)"
        }
    }

    /// Start of an event, due time of a task. A task with no time sorts last.
    var sortTime: Date {
        switch self {
        case .event(let e): return e.start
        case .task(let t): return t.due ?? .distantFuture
        }
    }
}
