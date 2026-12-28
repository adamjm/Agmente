import Foundation

// Phone-side copy of the last gateway answers, one file per server (docs/design/productivity-area-plan.md 6.4).
// Written with complete file protection and excluded from backup, as the Core Data store (StoreProtection).
// Deleting the server deletes its file (`delete(serverId:)`). A copy older than `maxAge` is never returned.

struct ProductivityCacheContent: Equatable {
    /// When the phone wrote this copy. Set by `ProductivityCache.save`.
    var savedAt: Date
    /// The last time the gateway answered, as the phone saw it.
    var lastAnswered: Date
    var today: ProdToday?
    var upcoming: [ProdDay]
    var tasks: [ProdTask]
    var proposals: [ProdProposal]
    /// When each part was read. A save by another screen restamps the file, so each part is aged by its own time.
    var upcomingAt: Date? = nil
    var tasksAt: Date? = nil

    init(savedAt: Date, lastAnswered: Date, today: ProdToday? = nil, upcoming: [ProdDay] = [],
         tasks: [ProdTask] = [], proposals: [ProdProposal] = []) {
        self.savedAt = savedAt
        self.lastAnswered = lastAnswered
        self.today = today
        self.upcoming = upcoming
        self.tasks = tasks
        self.proposals = proposals
    }
}

enum ProductivityCacheError: Error, Equatable {
    case invalidServerId
    case serverRemoved
}

/// Reads and writes the cache file of each server. Not main-actor bound: it does file I/O only.
final class ProductivityCache {
    /// Copies older than this are not shown and are deleted on read (6.4).
    static let maxAge: TimeInterval = 7 * 24 * 60 * 60

    private let directory: URL
    private let fileManager: FileManager
    private let now: () -> Date

    init(directory: URL, fileManager: FileManager = .default, now: @escaping () -> Date = { Date() }) {
        self.directory = directory
        self.fileManager = fileManager
        self.now = now
    }

    /// Application Support/Productivity. Falls back to the temporary folder if Application Support is unavailable.
    static func defaultDirectory(fileManager: FileManager = .default) -> URL {
        let base = (try? fileManager.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                         appropriateFor: nil, create: true)) ?? fileManager.temporaryDirectory
        return base.appendingPathComponent("Productivity", isDirectory: true)
    }

    /// The server id is used in a file name, so only ASCII letters, digits and hyphens of at most 64 characters are allowed.
    func fileURL(serverId: String) throws -> URL {
        let valid = !serverId.isEmpty && serverId.count <= 64 && serverId.allSatisfy { character in
            character.isASCII && (character.isLetter || character.isNumber || character == "-")
        }
        guard valid else { throw ProductivityCacheError.invalidServerId }
        return directory.appendingPathComponent("\(serverId).json")
    }

    /// The file of the pending task queue of one server. It has the same name rule as the cache file.
    func queueURL(serverId: String) throws -> URL {
        try fileURL(serverId: serverId).deletingPathExtension().appendingPathExtension("queue.json")
    }

    /// Writes the copy. `savedAt` is stamped with the current time.
    func save(_ content: ProductivityCacheContent, serverId: String) throws {
        let url = try fileURL(serverId: serverId)
        var stamped = content
        stamped.savedAt = now()
        let data = try JSONEncoder().encode(Snapshot(stamped))
        try ProductivityFileStore.write(data, to: url, fileManager: fileManager)
    }

    /// The copy, or nil when there is none, it cannot be read, or it is older than `maxAge`.
    /// A file that does not decode or is too old is deleted. A file that cannot be read now (locked phone) is kept.
    /// Another screen's save restamps the file, so the Today part is also aged by its own `checkedAt`.
    func load(serverId: String) -> ProductivityCacheContent? {
        guard let url = try? fileURL(serverId: serverId), fileManager.fileExists(atPath: url.path) else { return nil }
        guard let data = try? Data(contentsOf: url) else { return nil }
        guard let snapshot = try? JSONDecoder().decode(Snapshot.self, from: data) else {
            try? fileManager.removeItem(at: url)
            return nil
        }
        var content = snapshot.content
        if now().timeIntervalSince(content.savedAt) > Self.maxAge {
            try? fileManager.removeItem(at: url)
            return nil
        }
        if let today = content.today, now().timeIntervalSince(today.checkedAt) > Self.maxAge {
            content.today = nil
            // A copy without its own time is as old as the Today part it was saved with.
            if content.upcomingAt == nil { content.upcoming = [] }
        }
        if let at = content.upcomingAt, now().timeIntervalSince(at) > Self.maxAge {
            content.upcoming = []
            content.upcomingAt = nil
        }
        if let at = content.tasksAt, now().timeIntervalSince(at) > Self.maxAge {
            content.tasks = []
            content.proposals = []
            content.tasksAt = nil
        }
        return content
    }

    /// Changes the copy of one server, starting from the current copy or an empty one, and saves it.
    func update(serverId: String, _ change: (inout ProductivityCacheContent) -> Void) throws {
        var content = load(serverId: serverId) ?? ProductivityCacheContent(savedAt: now(), lastAnswered: now())
        change(&content)
        try save(content, serverId: serverId)
    }

    /// Deletes a removed server's files. `SessionStorage.deleteServer` calls this.
    static func forgetServer(_ id: UUID, directory: URL = defaultDirectory()) {
        ProductivityCache(directory: directory).delete(serverId: id.uuidString)
        GatewayInfoCache.forgetServer(id, directory: directory)
        AreaTabs.forgetProductivityHidden(serverId: id, in: .standard)
    }

    /// The queue file of the server a screen was made for, or nil when the name is not usable.
    static func defaultQueueURL(serverId: String) -> URL? {
        try? ProductivityCache(directory: defaultDirectory()).queueURL(serverId: serverId)
    }

    /// Removes only the copy of answers, for a server that now points somewhere else. Later saves work, and
    /// tasks still waiting to be sent are kept.
    func removeCopy(serverId: String) {
        guard let url = try? fileURL(serverId: serverId) else { return }
        try? fileManager.removeItem(at: url)
    }

    /// Removes the copy and the pending tasks of a server.
    func delete(serverId: String) {
        for url in [try? fileURL(serverId: serverId), try? queueURL(serverId: serverId)] {
            guard let url else { continue }
            // First, so a load or a queue pass that is still running cannot write the file back.
            ProductivityFileStore.forbid(url)
            try? fileManager.removeItem(at: url)
            Task { @MainActor in PendingTaskQueues.forget(fileURL: url) }
        }
    }
}

/// Writes one productivity file with complete protection, and keeps it out of backup.
enum ProductivityFileStore {
    /// Files of removed servers. Server ids are never reused.
    nonisolated(unsafe) private static var removed: Set<String> = []
    private static let lock = NSLock()

    static func forbid(_ url: URL) {
        lock.withLock { _ = removed.insert(url.standardizedFileURL.path) }
    }

    static func write(_ data: Data, to url: URL, fileManager: FileManager = .default) throws {
        guard !lock.withLock({ removed.contains(url.standardizedFileURL.path) }) else {
            throw ProductivityCacheError.serverRemoved
        }
        try fileManager.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true,
                                        attributes: [.protectionKey: FileProtectionType.complete])
        try data.write(to: url, options: [.atomic, .completeFileProtection])
        try fileManager.setAttributes([.protectionKey: FileProtectionType.complete], ofItemAtPath: url.path)
        StoreProtection.excludeFromBackup(storeURL: url)
    }
}

// MARK: - Codable snapshot

// The app models are not Codable, so the file holds plain mirrors of them. Unknown raw values fall back to a default.

private struct Snapshot: Codable {
    var savedAt: Date
    var lastAnswered: Date
    var today: TodayRecord?
    var upcoming: [DayRecord]
    var tasks: [TaskRecord]
    var proposals: [ProposalRecord]
    var upcomingAt: Date?
    var tasksAt: Date?

    init(_ content: ProductivityCacheContent) {
        savedAt = content.savedAt
        lastAnswered = content.lastAnswered
        today = content.today.map(TodayRecord.init)
        upcoming = content.upcoming.map(DayRecord.init)
        tasks = content.tasks.map(TaskRecord.init)
        proposals = content.proposals.map(ProposalRecord.init)
        upcomingAt = content.upcomingAt
        tasksAt = content.tasksAt
    }

    var content: ProductivityCacheContent {
        var content = ProductivityCacheContent(savedAt: savedAt, lastAnswered: lastAnswered, today: today?.model,
                                 upcoming: upcoming.map(\.model), tasks: tasks.map(\.model),
                                 proposals: proposals.map(\.model))
        content.upcomingAt = upcomingAt
        content.tasksAt = tasksAt
        return content
    }
}

private struct TaskRecord: Codable {
    var id: String
    var title: String
    var note: String
    var due: Date?
    var origin: String?
    var doneAt: Date?
    var section: String
    var flags: [String]
    var assistantNote: NoteRecord?
    var missingPreparation: NoteRecord?
    /// Optional, so a copy written before source names still loads.
    var sourceName: String?

    init(_ task: ProdTask) {
        sourceName = task.sourceName
        assistantNote = task.assistantNote.map(NoteRecord.init)
        missingPreparation = task.missingPreparation.map(NoteRecord.init)
        id = task.id
        title = task.title
        note = task.note
        due = task.due
        origin = task.origin
        doneAt = task.doneAt
        section = task.section.rawValue
        flags = task.flags.map(\.rawValue)
    }

    var model: ProdTask {
        var task = ProdTask(id: id, title: title, note: note, due: due, origin: origin, doneAt: doneAt,
                            section: ProdTask.Section(rawValue: section) ?? .later,
                            flags: flags.compactMap(ProdFlag.init(rawValue:)), assistantNote: assistantNote?.model,
                            missingPreparation: missingPreparation?.model)
        task.sourceName = sourceName
        return task
    }
}

/// The assistant's note in the offline copy. Optional, so a copy written before notes existed still loads.
private struct NoteRecord: Codable {
    var text: String
    var created: Date?

    init(_ note: ProdAssistantNote) {
        text = note.text
        created = note.created
    }

    var model: ProdAssistantNote { ProdAssistantNote(text: text, created: created) }
}

private struct EventRecord: Codable {
    var id: String
    var title: String
    var start: Date
    var end: Date
    var detail: String
    var people: [String]
    var isAllDay: Bool
    var flags: [String]
    var isTentative: Bool
    var proposalId: String?
    var assistantNote: NoteRecord?
    var missingPreparation: NoteRecord?

    init(_ event: ProdEvent) {
        assistantNote = event.assistantNote.map(NoteRecord.init)
        missingPreparation = event.missingPreparation.map(NoteRecord.init)
        id = event.id
        title = event.title
        start = event.start
        end = event.end
        detail = event.detail
        people = event.people
        isAllDay = event.isAllDay
        flags = event.flags.map(\.rawValue)
        isTentative = event.isTentative
        proposalId = event.proposalId
    }

    var model: ProdEvent {
        ProdEvent(id: id, title: title, start: start, end: end, detail: detail, people: people,
                  isAllDay: isAllDay, flags: flags.compactMap(ProdFlag.init(rawValue:)),
                  isTentative: isTentative, proposalId: proposalId, assistantNote: assistantNote?.model,
                 missingPreparation: missingPreparation?.model)
    }
}

private struct ProposalRecord: Codable {
    struct Argument: Codable { var key: String; var value: String }
    struct Source: Codable { var from: String; var time: String; var quote: String }

    var id: String
    var kind: String
    var title: String
    var summary: String
    var toolName: String
    var verb: String
    var arguments: [Argument]
    var argsHash: String
    var revision: Int
    var whatRuns: String
    var expires: Date
    var source: Source?
    var state: String

    init(_ proposal: ProdProposal) {
        id = proposal.id
        kind = proposal.kind
        title = proposal.title
        summary = proposal.summary
        toolName = proposal.toolName
        verb = proposal.verb.rawValue
        arguments = proposal.arguments.map { Argument(key: $0.key, value: $0.value) }
        argsHash = proposal.argsHash
        revision = proposal.revision
        whatRuns = proposal.whatRuns
        expires = proposal.expires
        source = proposal.source.map { Source(from: $0.from, time: $0.time, quote: $0.quote) }
        state = proposal.state.rawValue
    }

    var model: ProdProposal {
        var proposal = ProdProposal(
            id: id, kind: kind, title: title, summary: summary, toolName: toolName,
            verb: ProdProposal.Verb(rawValue: verb) ?? .sendReply,
            arguments: arguments.map { ProdProposal.Argument(key: $0.key, value: $0.value) },
            argsHash: argsHash, whatRuns: whatRuns, expires: expires,
            source: source.map { ProdProposal.Source(from: $0.from, time: $0.time, quote: $0.quote) })
        proposal.revision = revision
        proposal.state = ProdProposal.State(rawValue: state) ?? .unknown
        return proposal
    }
}

private struct DayRecord: Codable {
    var date: Date
    var events: [EventRecord]
    var due: [TaskRecord]
    var routines: [String]

    init(_ day: ProdDay) {
        date = day.date
        events = day.events.map(EventRecord.init)
        due = day.due.map(TaskRecord.init)
        routines = day.routines
    }

    var model: ProdDay {
        ProdDay(date: date, events: events.map(\.model), due: due.map(\.model), routines: routines)
    }
}

private struct TodayRecord: Codable {
    struct SourceError: Codable { var source: String; var message: String }

    var date: Date
    var checkedAt: Date
    var proposals: [ProposalRecord]
    var events: [EventRecord]
    var tasks: [TaskRecord]
    var errors: [SourceError]

    init(_ today: ProdToday) {
        date = today.date
        checkedAt = today.checkedAt
        proposals = today.proposals.map(ProposalRecord.init)
        events = today.events.map(EventRecord.init)
        tasks = today.tasks.map(TaskRecord.init)
        errors = today.errors.map { SourceError(source: $0.source, message: $0.message) }
    }

    var model: ProdToday {
        ProdToday(date: date, checkedAt: checkedAt, proposals: proposals.map(\.model), events: events.map(\.model),
                  tasks: tasks.map(\.model), errors: errors.map { ProdSourceError(source: $0.source, message: $0.message) })
    }
}
