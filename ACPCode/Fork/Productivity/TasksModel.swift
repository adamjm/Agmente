import Combine
import Foundation

/// Logic for the Tasks screen (docs/design/productivity-area-plan.md 6.5). `TasksView` only renders it.
@MainActor
final class TasksModel: ObservableObject {
    enum LoadState: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    /// One section of open and recently done tasks, in the gateway's grouping.
    struct Group: Identifiable, Equatable {
        let section: ProdTask.Section
        let tasks: [ProdTask]
        var id: String { section.rawValue }
    }

    @Published private(set) var state: LoadState = .loading
    @Published private(set) var tasks: [ProdTask] = []
    @Published private(set) var proposals: [ProdProposal] = []
    @Published private(set) var isOffline = false
    /// The last time the gateway answered, when known.
    @Published private(set) var lastAnswered: Date?
    /// The reason an add or a done did not happen (not a connection problem).
    @Published private(set) var actionMessage: String?

    let queue: PendingTaskQueue
    private let service: any ProductivityService
    private let cache: ProductivityCache?
    private let serverId: String?
    private let now: () -> Date
    private let calendar: Calendar
    private var queueChanges: AnyCancellable?
    /// Counts loads, so an older answer never replaces a newer one.
    private var loadGeneration = 0
    private var completing: Set<String> = []

    init(service: any ProductivityService, queue: PendingTaskQueue? = nil, cache: ProductivityCache? = nil,
         serverId: String? = nil, now: @escaping () -> Date = { Date() }, calendar: Calendar = .current) {
        self.service = service
        self.queue = queue ?? PendingTaskQueue()
        self.cache = cache
        self.serverId = serverId
        self.now = now
        self.calendar = calendar
        // The queue is shown on this screen, so its changes redraw it.
        queueChanges = self.queue.objectWillChange.sink { [weak self] _ in
            self?.objectWillChange.send()
        }
    }

    // MARK: - Derived values

    /// "14 open": every task not done, from the gateway's list.
    var openCount: Int { tasks.filter { $0.doneAt == nil }.count }

    /// Pending proposals of task write tools (the "Needs approval" rows).
    var pendingTaskProposals: [ProdProposal] {
        proposals.filter { $0.kind == "task" && $0.state == .pending }
    }

    var queuedItems: [PendingTask] { queue.items }

    /// Offline and there was never a copy to show.
    var hasNothingSaved: Bool { isOffline && lastAnswered == nil && tasks.isEmpty }

    /// Sections in the gateway's order. A task done on an earlier day is not listed (6.5: it stays struck through until the next day).
    var groups: [Group] {
        let visible = tasks.filter { task in
            guard let done = task.doneAt else { return true }
            return calendar.isDate(done, inSameDayAs: now())
        }
        return ProdTask.Section.allCases.compactMap { section in
            let rows = visible.filter { $0.section == section }
            return rows.isEmpty ? nil : Group(section: section, tasks: rows)
        }
    }

    var isEmpty: Bool {
        groups.isEmpty && pendingTaskProposals.isEmpty && queuedItems.isEmpty
    }

    /// The second line of a row: the note, else origin and due date; "Done at" for a finished task; "No date" when there is nothing.
    func detail(for task: ProdTask) -> String {
        if let done = task.doneAt {
            return "Done at \(ProdFormat.time(done))"
        }
        if !task.note.isEmpty {
            return task.note
        }
        var parts: [String] = []
        if let origin = task.origin, !origin.isEmpty {
            parts.append(origin)
        }
        if let due = task.due {
            parts.append(dueText(due, hasOrigin: !parts.isEmpty))
        }
        return parts.isEmpty ? "No date" : parts.joined(separator: ", ")
    }

    /// "Due today", "Due Friday" within a week, else "Due 2 February". Lower case "due" after an origin.
    func dueText(_ due: Date, hasOrigin: Bool) -> String {
        let word = hasOrigin ? "due" : "Due"
        let today = calendar.startOfDay(for: now())
        let dueDay = calendar.startOfDay(for: due)
        let days = calendar.dateComponents([.day], from: today, to: dueDay).day ?? 0
        if days == 0 { return "\(word) today" }
        if days > 0 && days < 7 {
            return "\(word) \(due.formatted(.dateTime.weekday(.wide)))"
        }
        return "\(word) \(due.formatted(.dateTime.day().month(.wide)))"
    }

    // MARK: - Loading

    /// Reads tasks and pending proposals. Queued tasks are sent first, and the list is read again if any were sent.
    /// With no connection, the cached copy is shown and the screen is offline.
    func load() async {
        loadGeneration += 1
        let generation = loadGeneration
        do {
            var fetched = try await service.tasks()
            var fetchedProposals = try await service.pendingProposals()
            var stillOffline = false
            if !queue.items.isEmpty {
                let outcome = await queue.flush(service)
                stillOffline = outcome.offline
                if outcome.sent > 0 && !outcome.offline {
                    fetched = try await service.tasks()
                    fetchedProposals = try await service.pendingProposals()
                }
            }
            guard generation == loadGeneration else { return }
            tasks = fetched
            proposals = fetchedProposals
            isOffline = stillOffline
            lastAnswered = now()
            actionMessage = nil
            state = .loaded
            saveCache()
        } catch {
            // A cancelled load (the screen went away) says nothing about the connection.
            guard generation == loadGeneration, !Task.isCancelled else { return }
            if productivityIsConnectionError(error) {
                useCache()
            } else {
                state = .failed(message(for: error))
            }
        }
    }

    // MARK: - Actions

    /// Adds a task. Offline, or when the connection drops, it waits in the queue with the same client id.
    func add(title: String) async {
        let text = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        actionMessage = nil
        let clientId = UUID()
        if isOffline {
            queue.enqueue(title: text, clientId: clientId)
            return
        }
        do {
            let created = try await service.addTask(title: text, clientId: clientId)
            if let index = tasks.firstIndex(where: { $0.id == created.id }) {
                tasks[index] = created
            } else {
                tasks.insert(created, at: 0)
            }
            saveCache()
        } catch {
            if productivityIsConnectionError(error) {
                isOffline = true
                queue.enqueue(title: text, clientId: clientId)
            } else {
                actionMessage = message(for: error)
            }
        }
    }

    /// Marks a task done. Off while offline: the circle is disabled and nothing is sent.
    func complete(_ task: ProdTask) async {
        guard !isOffline, task.doneAt == nil, completing.insert(task.id).inserted else { return }
        defer { completing.remove(task.id) }
        actionMessage = nil
        do {
            try await service.completeTask(id: task.id)
            if let index = tasks.firstIndex(where: { $0.id == task.id }) {
                tasks[index].doneAt = now()
            }
            saveCache()
        } catch {
            if productivityIsConnectionError(error) {
                isOffline = true
            } else {
                actionMessage = message(for: error)
            }
        }
    }

    func removeQueued(id: UUID) {
        queue.remove(id: id)
    }

    // MARK: - Cache

    private func useCache() {
        isOffline = true
        if let serverId, let cached = cache?.load(serverId: serverId) {
            tasks = cached.tasks
            proposals = cached.proposals
            lastAnswered = cached.lastAnswered
        }
        state = .loaded
    }

    /// Stores the tasks and pending proposals. The cache holds the Today part too, which this screen does not change.
    private func saveCache() {
        // Before the first load the lists are partial; saving them would replace a good copy.
        guard state == .loaded, let cache, let serverId else { return }
        let stamp = now()
        try? cache.update(serverId: serverId) { content in
            content.tasks = tasks
            content.proposals = proposals
            content.lastAnswered = stamp
        }
    }

    private func message(for error: Error) -> String {
        (error as? ProductivityError)?.message ?? "Something went wrong. Try again."
    }
}
