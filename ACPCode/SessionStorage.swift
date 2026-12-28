import CoreData
import Foundation
import ACPClient

/// Provides Core Data persistence for servers and sessions.
/// Sessions are stored locally so they can be restored via `session/load` or reattached via `session/resume` after app restart (depending on agent support).
final class SessionStorage {
    static let shared = SessionStorage(container: PersistenceController.shared.container)
    
    private let container: NSPersistentContainer
    /// Server secrets live here, not in Core Data (FR-10).
    let keychain: KeychainStore
    /// Client certificates for mutual TLS (FR-14).
    let identities: ClientIdentityStore
    private var viewContext: NSManagedObjectContext { container.viewContext }

    /// Sessions per server, read by `fetchSessions`. Cleared by every write and by any change to the view context.
    /// The lock covers the notification handlers, which can run on another thread.
    private let sessionsCacheLock = NSLock()
    private var sessionsCache: [UUID: [StoredSessionInfo]] = [:]
    /// Bumped on every clear, so a fetch that started before a clear does not store its older result.
    private var sessionsCacheGeneration: UInt64 = 0
    private var changeObservers: [NSObjectProtocol] = []

    private func insertStoredServer() -> StoredServer? {
        guard let entity = NSEntityDescription.entity(forEntityName: "StoredServer", in: viewContext) else {
            return nil
        }
        return StoredServer(entity: entity, insertInto: viewContext)
    }

    private func insertStoredSession() -> StoredSession? {
        guard let entity = NSEntityDescription.entity(forEntityName: "StoredSession", in: viewContext) else {
            return nil
        }
        return StoredSession(entity: entity, insertInto: viewContext)
    }

    private func insertStoredMessage() -> StoredMessage? {
        guard let entity = NSEntityDescription.entity(forEntityName: "StoredMessage", in: viewContext) else {
            return nil
        }
        return StoredMessage(entity: entity, insertInto: viewContext)
    }

    private func storedMessageRequest(for session: StoredSession) -> NSFetchRequest<StoredMessage> {
        let request = NSFetchRequest<StoredMessage>(entityName: "StoredMessage")
        request.predicate = NSPredicate(format: "session == %@", session)
        request.sortDescriptors = [NSSortDescriptor(keyPath: \StoredMessage.orderIndex, ascending: true)]
        return request
    }
    
    /// Runs before a server is committed. The simulator's Keychain and Core Data do not fail on their own, so tests
    /// pass one that throws.
    private let beforeServerCommit: () throws -> Void

    init(container: NSPersistentContainer, keychain: KeychainStore = .shared, identities: ClientIdentityStore = .shared,
         beforeServerCommit: @escaping () throws -> Void = {}) {
        self.beforeServerCommit = beforeServerCommit
        self.container = container
        self.keychain = keychain
        self.identities = identities

        let center = NotificationCenter.default
        let context = container.viewContext
        for name in [NSNotification.Name.NSManagedObjectContextObjectsDidChange, .NSManagedObjectContextDidSave] {
            let observer = center.addObserver(forName: name, object: context, queue: nil) { [weak self] _ in
                self?.invalidateSessionsCache()
            }
            changeObservers.append(observer)
        }
    }

    deinit {
        for observer in changeObservers {
            NotificationCenter.default.removeObserver(observer)
        }
    }

    /// Clears the session cache. Called before every save and on every change to the view context.
    private func invalidateSessionsCache() {
        sessionsCacheLock.lock()
        sessionsCache.removeAll()
        sessionsCacheGeneration &+= 1
        sessionsCacheLock.unlock()
    }

    /// Why a server could not be saved, when the store itself refused it.
    enum StorageFailure: Error, Equatable {
        case cannotInsertServer
    }

    /// Every write in this class saves through here, so a write always clears the session cache.
    private func saveViewContext() throws {
        invalidateSessionsCache()
        try viewContext.save()
    }

    /// In-memory store for tests and previews. Uses its own Keychain service so it never touches real secrets.
    static func inMemory(beforeServerCommit: @escaping () throws -> Void = {}) -> SessionStorage {
        let controller = PersistenceController(inMemory: true)
        let scope = "com.acpcode.inmemory.\(UUID().uuidString)"
        return SessionStorage(container: controller.container, keychain: KeychainStore(service: scope),
                              identities: ClientIdentityStore(labelPrefix: scope), beforeServerCommit: beforeServerCommit)
    }

    /// Secret for a server: the Keychain first, then a Core Data value that could not be migrated yet.
    private func secret(_ stored: StoredServer, _ field: KeychainStore.Field) -> String {
        if let id = stored.id, let value = try? keychain.get(serverId: id, field: field) {
            return value
        }
        return ServerSecretMigration.value(of: stored, field) ?? ""
    }
    
    // MARK: - Server Operations
    
    /// Fetch all stored servers.
    func fetchServers() -> [ACPServerConfiguration] {
        ServerSecretMigration.run(context: viewContext, keychain: keychain)
        let request = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        request.sortDescriptors = [NSSortDescriptor(keyPath: \StoredServer.name, ascending: true)]
        
        do {
            let results = try viewContext.fetch(request)
            return results.map { stored in
                let workingDirectory = Self.normalizedWorkingDirectory(stored.workingDirectory ?? "") ?? ""
                let serverType = ServerType(rawValue: stored.serverType ?? "acp") ?? .acp
                return ACPServerConfiguration(
                    id: stored.id ?? UUID(),
                    name: stored.name ?? "",
                    scheme: stored.scheme ?? "wss",
                    host: stored.host ?? "",
                    token: secret(stored, .token),
                    cfAccessClientId: secret(stored, .cfAccessClientId),
                    cfAccessClientSecret: secret(stored, .cfAccessClientSecret),
                    workingDirectory: workingDirectory,
                    serverType: serverType,
                    localOnly: stored.localOnly
                ).withPins(stored.spkiPins ?? "")
            }
        } catch {
            return []
        }
    }
    
    /// Saves a server, its secrets included. Every failure is thrown, and leaves the server as it was, so a caller
    /// that must not report success (a pairing, simplify stage 3) can undo what it made. A caller that keeps going
    /// can write `try?`.
    func saveServer(_ server: ACPServerConfiguration) throws {
        let fields: [(KeychainStore.Field, String)] = [
            (.token, server.token),
            (.cfAccessClientId, server.cfAccessClientId),
            (.cfAccessClientSecret, server.cfAccessClientSecret),
        ]
        // Read first: if the old values cannot be read, nothing is changed.
        let before = try fields.map { field, _ in (field, try keychain.get(serverId: server.id, field: field)) }
        do {
            try writeServer(server, secrets: fields)
        } catch {
            // A half-made record would go out with the next save, and a new token would stay for a server that did
            // not change.
            viewContext.rollback()
            for (field, value) in before { try? keychain.set(value ?? "", serverId: server.id, field: field) }
            throw error
        }
    }

    private func writeServer(_ server: ACPServerConfiguration, secrets: [(KeychainStore.Field, String)]) throws {
        let request = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        request.predicate = NSPredicate(format: "id == %@", server.id as CVarArg)

        let results = try viewContext.fetch(request)
        let stored: StoredServer
        if let existing = results.first {
            stored = existing
        } else {
            guard let newServer = insertStoredServer() else { throw StorageFailure.cannotInsertServer }
            stored = newServer
            stored.id = server.id
        }

        stored.name = server.name
        stored.scheme = server.scheme
        stored.host = server.host
        // Secrets go to the Keychain; Core Data keeps nil (FR-10).
        for (field, value) in secrets {
            try keychain.set(value, serverId: server.id, field: field)
            ServerSecretMigration.setValue(nil, on: stored, field)
        }
        stored.serverType = server.serverType.rawValue
        stored.localOnly = server.localOnly
        stored.spkiPins = server.spkiPins.isEmpty ? nil : server.spkiPins
        let sanitizedWorkingDirectory = Self.normalizedWorkingDirectory(server.workingDirectory)
        // The model requires a value; a blank one is stored as "", or the whole save fails.
        stored.workingDirectory = sanitizedWorkingDirectory ?? ""

        // Keep the working directory history in sync with the server's configured default.
        var usedDirectories = (stored.usedWorkingDirectories as? [String]) ?? []
        if let sanitizedWorkingDirectory, !usedDirectories.contains(sanitizedWorkingDirectory) {
            usedDirectories.insert(sanitizedWorkingDirectory, at: 0)
        }
        stored.usedWorkingDirectories = usedDirectories as NSArray

        try beforeServerCommit()
        try saveViewContext()
    }

    /// Trims whitespace from a working directory. Returns `nil` when the result is empty so we don't
    /// overwrite stored values with a fabricated default.
    private static func normalizedWorkingDirectory(_ workingDirectory: String) -> String? {
        let trimmed = workingDirectory.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }
    
    /// Delete a server and all its associated sessions.
    func deleteServer(id: UUID) {
        let request = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        request.predicate = NSPredicate(format: "id == %@", id as CVarArg)
        
        do {
            let results = try viewContext.fetch(request)
            if let stored = results.first {
                viewContext.delete(stored)
                try saveViewContext()
            }
            try? keychain.deleteAll(serverId: id)
            try? identities.delete(serverId: id)
            try? LegacyPhoneMCPStore.deleteStoredData(serverId: id)
            ProductivityCache.forgetServer(id)
            // The approval key and its pins belong to this server only (D-161).
            DeviceApprovalPins.remove(serverId: id)
            try? KeychainDeviceKeyStore().deleteKey(serverId: id)
            RunnerControlMemory.remove(serverId: id)
        } catch {
        }
    }
    
    // MARK: - Used Working Directories
    
    /// Fetch the list of working directories that have been used with this server.
    func fetchUsedWorkingDirectories(forServerId serverId: UUID) -> [String] {
        let request = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        request.predicate = NSPredicate(format: "id == %@", serverId as CVarArg)
        
        do {
            if let stored = try viewContext.fetch(request).first,
               let directories = stored.usedWorkingDirectories as? [String] {
                return directories
            }
        } catch {
        }
        return []
    }
    
    /// Add a working directory to the list of used directories for a server.
    /// Returns true if the directory was newly added, false if it was already in the list.
    @discardableResult
    func addUsedWorkingDirectory(_ directory: String, forServerId serverId: UUID) -> Bool {
        let request = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        request.predicate = NSPredicate(format: "id == %@", serverId as CVarArg)

        do {
            if let stored = try viewContext.fetch(request).first {
                var directories = (stored.usedWorkingDirectories as? [String]) ?? []
                if !directories.contains(directory) {
                    directories.append(directory)
                    stored.usedWorkingDirectories = directories as NSArray
                    try saveViewContext()
                    return true
                }
            }
        } catch {
        }
        return false
    }
    
    // MARK: - Session Operations
    
    /// Fetch all sessions for a given server. The result is cached per server until the next write or change.
    func fetchSessions(forServerId serverId: UUID) -> [StoredSessionInfo] {
        sessionsCacheLock.lock()
        if let cached = sessionsCache[serverId] {
            sessionsCacheLock.unlock()
            return cached
        }
        let generation = sessionsCacheGeneration
        sessionsCacheLock.unlock()

        let sessions: [StoredSessionInfo]
        do {
            sessions = try loadSessionsFromStore(forServerId: serverId)
        } catch {
            return []
        }

        sessionsCacheLock.lock()
        if generation == sessionsCacheGeneration {
            sessionsCache[serverId] = sessions
        }
        sessionsCacheLock.unlock()
        return sessions
    }

    private func loadSessionsFromStore(forServerId serverId: UUID) throws -> [StoredSessionInfo] {
        let request = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        request.predicate = NSPredicate(format: "server.id == %@", serverId as CVarArg)
        request.sortDescriptors = [NSSortDescriptor(keyPath: \StoredSession.updatedAt, ascending: false)]

        let results = try viewContext.fetch(request)
        return results.map { stored in
            let title = stored.title.flatMap { $0.isEmpty ? nil : $0 } ?? firstPromptTitle(for: stored)
            return StoredSessionInfo(
                sessionId: stored.sessionId ?? "",
                title: title,
                cwd: stored.cwd,
                updatedAt: stored.updatedAt
            )
        }
    }

    /// The title of a session with none: its first stored prompt (plan 27.2, item 2). Read once per cache load;
    /// nothing is written.
    private func firstPromptTitle(for session: StoredSession) -> String? {
        let request = storedMessageRequest(for: session)
        request.predicate = NSPredicate(format: "session == %@ AND role == %@", session, "user")
        request.fetchLimit = 1
        guard let first = try? viewContext.fetch(request).first else { return nil }
        return SessionTitle.fromStoredChat([StoredMessageInfo(
            messageId: first.messageId ?? UUID(),
            role: "user",
            content: first.content ?? "",
            createdAt: first.createdAt ?? Date(),
            segmentsData: nil
        )])
    }

    /// Save or update a session for a given server.
    func saveSession(_ session: StoredSessionInfo, forServerId serverId: UUID) {
        // First, find the server
        let serverRequest = NSFetchRequest<StoredServer>(entityName: "StoredServer")
        serverRequest.predicate = NSPredicate(format: "id == %@", serverId as CVarArg)
        
        do {
            guard let server = try viewContext.fetch(serverRequest).first else {
                return
            }
            
            // Check if session already exists
            let sessionRequest = NSFetchRequest<StoredSession>(entityName: "StoredSession")
            sessionRequest.predicate = NSPredicate(
                format: "sessionId == %@ AND server.id == %@",
                session.sessionId,
                serverId as CVarArg
            )
            
            let results = try viewContext.fetch(sessionRequest)
            let stored: StoredSession
            let isNew: Bool
            if let existing = results.first {
                stored = existing
                isNew = false
            } else {
                guard let newSession = insertStoredSession() else { return }
                stored = newSession
                stored.sessionId = session.sessionId
                stored.server = server
                isNew = true
            }
            
            // Never overwrite existing fields with nil, since callers often pass nil
            // to indicate "unknown" (e.g., before the first user message sets a title).
            if let title = session.title {
                stored.title = title
            }
            if let cwd = session.cwd {
                stored.cwd = cwd
            }
            if let updatedAt = session.updatedAt {
                stored.updatedAt = updatedAt
            } else if isNew {
                // Avoid forcing "today" grouping for sessions with unknown timestamps.
                stored.updatedAt = nil
            }
            
            try saveViewContext()
        } catch {
        }
    }
    
    /// Update fields of an existing session.
    /// - Parameters:
    ///   - title: When non-nil, updates the stored title.
    ///   - touchUpdatedAt: When true, sets `updatedAt` to `Date()` (local activity timestamp).
    func updateSession(sessionId: String, forServerId serverId: UUID, title: String?, touchUpdatedAt: Bool = true) {
        let request = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        request.predicate = NSPredicate(
            format: "sessionId == %@ AND server.id == %@",
            sessionId,
            serverId as CVarArg
        )
        
        do {
            if let stored = try viewContext.fetch(request).first {
                if let title = title {
                    stored.title = title
                }
                if touchUpdatedAt {
                    stored.updatedAt = Date()
                }
                try saveViewContext()
            }
        } catch {
        }
    }
    
    /// Delete a session.
    func deleteSession(sessionId: String, forServerId serverId: UUID) {
        let request = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        request.predicate = NSPredicate(
            format: "sessionId == %@ AND server.id == %@",
            sessionId,
            serverId as CVarArg
        )
        
        do {
            if let stored = try viewContext.fetch(request).first {
                viewContext.delete(stored)
                try saveViewContext()
            }
        } catch {
        }
    }
    
    /// Delete all sessions for a server.
    func deleteAllSessions(forServerId serverId: UUID) {
        let request = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        request.predicate = NSPredicate(format: "server.id == %@", serverId as CVarArg)
        
        do {
            let results = try viewContext.fetch(request)
            for session in results {
                viewContext.delete(session)
            }
            try saveViewContext()
        } catch {
        }
    }

    /// Remove any stored sessions for this server that are not in `keeping`.
    /// Intended to keep Core Data in sync with agents that support `session/list`.
    @discardableResult
    func pruneSessions(forServerId serverId: UUID, keeping sessionIds: Set<String>) -> Int {
        let request = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        request.predicate = NSPredicate(format: "server.id == %@", serverId as CVarArg)

        do {
            let results = try viewContext.fetch(request)
            var deleted = 0
            for session in results {
                let id = session.sessionId ?? ""
                if !sessionIds.contains(id) {
                    viewContext.delete(session)
                    deleted += 1
                }
            }
            if viewContext.hasChanges {
                try saveViewContext()
            }
            return deleted
        } catch {
            return 0
        }
    }
    
    // MARK: - Message Operations
    
    /// What one `saveMessages` call changed (text-performance-plan P1.2).
    struct SaveMessagesResult: Equatable {
        var inserted = 0
        var updated = 0
        var deleted = 0
        var unchanged = 0
    }

    /// Save messages for a session. After the call the session holds exactly `messages`, in that order.
    /// Rows are matched by `messageId`: a row that is already identical is left untouched, a row that differs is
    /// updated in place, a new message is inserted, and a stored row with no matching message is deleted.
    /// (This used to delete every row and re-insert all of them on each call.) Runs on the main-thread `viewContext`.
    @discardableResult
    func saveMessages(_ messages: [StoredMessageInfo], forSessionId sessionId: String, serverId: UUID) -> SaveMessagesResult {
        let saveState = ChatPerf.begin("storage save messages")
        defer { ChatPerf.end("storage save messages", saveState) }
        var result = SaveMessagesResult()
        // First find the session
        let sessionRequest = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        sessionRequest.predicate = NSPredicate(
            format: "sessionId == %@ AND server.id == %@",
            sessionId,
            serverId as CVarArg
        )
        
        do {
            guard let session = try viewContext.fetch(sessionRequest).first else {
                return result
            }
            
            // Stored rows by messageId. A list per id so duplicate ids (never produced today) still map one to one.
            var existingById: [UUID: [StoredMessage]] = [:]
            var orphans: [StoredMessage] = []
            for stored in try viewContext.fetch(storedMessageRequest(for: session)) {
                if let id = stored.messageId {
                    existingById[id, default: []].append(stored)
                } else {
                    orphans.append(stored)
                }
            }
            
            let messageSet = session.mutableSetValue(forKey: "messages")

            for (index, messageInfo) in messages.enumerated() {
                let orderIndex = Int32(index)
                if var candidates = existingById[messageInfo.messageId], !candidates.isEmpty {
                    let stored = candidates.removeFirst()
                    existingById[messageInfo.messageId] = candidates
                    var changed = false
                    if stored.role != messageInfo.role { stored.role = messageInfo.role; changed = true }
                    if stored.content != messageInfo.content { stored.content = messageInfo.content; changed = true }
                    if stored.createdAt != messageInfo.createdAt { stored.createdAt = messageInfo.createdAt; changed = true }
                    if stored.orderIndex != orderIndex { stored.orderIndex = orderIndex; changed = true }
                    if stored.segmentsData != messageInfo.segmentsData { stored.segmentsData = messageInfo.segmentsData; changed = true }
                    if changed { result.updated += 1 } else { result.unchanged += 1 }
                    continue
                }
                guard let stored = insertStoredMessage() else { continue }
                stored.messageId = messageInfo.messageId
                stored.role = messageInfo.role
                stored.content = messageInfo.content
                stored.createdAt = messageInfo.createdAt
                stored.orderIndex = orderIndex
                stored.segmentsData = messageInfo.segmentsData
                stored.session = session
                messageSet.add(stored)
                result.inserted += 1
            }

            // Whatever was not matched no longer exists.
            for stored in orphans + existingById.values.flatMap({ $0 }) {
                viewContext.delete(stored)
                result.deleted += 1
            }
            
            if viewContext.hasChanges {
                try saveViewContext()
            }
        } catch {
        }
        return result
    }
    
    /// Fetch all messages for a session, ordered by creation.
    func fetchMessages(forSessionId sessionId: String, serverId: UUID) -> [StoredMessageInfo] {
        let sessionRequest = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        sessionRequest.predicate = NSPredicate(
            format: "sessionId == %@ AND server.id == %@",
            sessionId,
            serverId as CVarArg
        )
        
        do {
            guard let session = try viewContext.fetch(sessionRequest).first else {
                return []
            }

            let messages = try viewContext.fetch(storedMessageRequest(for: session))

            return messages.map { stored in
                StoredMessageInfo(
                    messageId: stored.messageId ?? UUID(),
                    role: stored.role ?? "user",
                    content: stored.content ?? "",
                    createdAt: stored.createdAt ?? Date(),
                    segmentsData: stored.segmentsData
                )
            }
        } catch {
            return []
        }
    }
    
    /// Delete all messages for a session.
    func deleteMessages(forSessionId sessionId: String, serverId: UUID) {
        let sessionRequest = NSFetchRequest<StoredSession>(entityName: "StoredSession")
        sessionRequest.predicate = NSPredicate(
            format: "sessionId == %@ AND server.id == %@",
            sessionId,
            serverId as CVarArg
        )
        
        do {
            guard let session = try viewContext.fetch(sessionRequest).first else {
                return
            }

            let existingMessages = try viewContext.fetch(storedMessageRequest(for: session))
            for message in existingMessages {
                viewContext.delete(message)
            }

            try saveViewContext()
        } catch {
        }
    }
}

// MARK: - Data Types

/// A lightweight struct representing session info stored in Core Data.
/// Maps to the `StoredSession` entity but is easier to work with in Swift code.
struct StoredSessionInfo: Identifiable, Hashable {
    var id: String { sessionId }
    let sessionId: String
    let title: String?
    let cwd: String?
    let updatedAt: Date?
    
    /// Convert to the view model's SessionSummary type.
    func toSessionSummary() -> SessionSummary {
        SessionSummary(id: sessionId, title: title, cwd: cwd, updatedAt: updatedAt)
    }
}

/// A lightweight struct representing message info stored in Core Data.
/// Maps to the `StoredMessage` entity but is easier to work with in Swift code.
struct StoredMessageInfo: Identifiable, Hashable {
    var id: UUID { messageId }
    let messageId: UUID
    let role: String
    let content: String
    let createdAt: Date
    /// Encoded segments data (for assistant messages with tool calls, etc.)
    let segmentsData: Data?
}
