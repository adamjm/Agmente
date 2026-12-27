import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// Tasks queued for one server address are not sent to another one without the person acting.
@MainActor
final class PendingTaskHostChangeTests: XCTestCase {
    private var directory: URL!
    private var model: AppViewModel!
    private var serverId: UUID!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("queue-host-\(UUID().uuidString)", isDirectory: true)
        model = AppViewModel(storage: .inMemory(), defaults: UserDefaults(suiteName: "queue-host.\(UUID().uuidString)")!,
                             shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false,
                             gatewayInfoCache: GatewayInfoCache(directory: directory))
        model.addServer(name: "Mac", scheme: "ws", host: "localhost:9", token: "", cfAccessClientId: "",
                        cfAccessClientSecret: "", workingDirectory: "/tmp")
        serverId = try XCTUnwrap(model.selectedServerId)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private func queueURL() throws -> URL {
        try ProductivityCache(directory: directory).queueURL(serverId: serverId.uuidString)
    }

    private func update(name: String = "Mac", scheme: String = "ws", host: String = "localhost:9") {
        model.updateServer(serverId, with: ValidatedServerConfiguration(
            name: name, scheme: scheme, host: host, token: "", cfAccessClientId: "", cfAccessClientSecret: "",
            workingDirectory: "/tmp", serverType: .acp, agentInfo: nil, localOnly: false, spkiPins: "",
            clientIdentity: nil, clientIdentityChanged: false))
    }

    private func assertHeldAndNotSent(file: StaticString = #filePath, line: UInt = #line) async throws {
        let queue = PendingTaskQueues.shared(for: try queueURL())
        XCTAssertEqual(queue.items.map(\.refusal), [AppViewModel.queuedForOldAddressText], file: file, line: line)
        let service = CountingTaskService()
        let outcome = await queue.flush(service)
        XCTAssertEqual(service.titles, [], file: file, line: line)
        XCTAssertEqual(outcome.sent, 0, file: file, line: line)
        // It is on disk too, so a later launch does not send it.
        XCTAssertEqual(PendingTaskQueue(fileURL: try queueURL()).items.first?.refusal,
                       AppViewModel.queuedForOldAddressText, file: file, line: line)
    }

    func testAHostChangeHoldsTheQueuedTasks() async throws {
        PendingTaskQueues.shared(for: try queueURL()).enqueue(title: "Call")
        update(host: "localhost:10")
        try await assertHeldAndNotSent()
    }

    func testASchemeChangeHoldsTheQueuedTasks() async throws {
        PendingTaskQueues.shared(for: try queueURL()).enqueue(title: "Call")
        update(scheme: "wss")
        try await assertHeldAndNotSent()
    }

    func testARenameKeepsTheTasksWaiting() throws {
        let queue = PendingTaskQueues.shared(for: try queueURL())
        queue.enqueue(title: "Call")
        update(name: "Other name")
        XCTAssertEqual(queue.items.map(\.refusal), [nil])
    }

    func testAHeldTaskCanBeRemovedAndANewOneIsSent() async throws {
        let queue = PendingTaskQueues.shared(for: try queueURL())
        queue.enqueue(title: "Old")
        update(host: "localhost:10")
        queue.remove(id: try XCTUnwrap(queue.items.first?.id))
        queue.enqueue(title: "New")
        let service = CountingTaskService()
        _ = await queue.flush(service)
        XCTAssertEqual(service.titles, ["New"])
    }

    func testATaskHeldWhileAPassRunsIsNotSent() async throws {
        let queue = PendingTaskQueues.shared(for: try queueURL())
        queue.enqueue(title: "First")
        queue.enqueue(title: "Second")
        let service = CountingTaskService()
        service.beforeAnswer = { [weak self] in self?.update(host: "localhost:10") }
        _ = await queue.flush(service)
        XCTAssertEqual(service.titles, ["First"])
        XCTAssertEqual(queue.items.map(\.title), ["Second"])
        XCTAssertEqual(queue.items.first?.refusal, AppViewModel.queuedForOldAddressText)
    }
}

/// Records each task it is asked to add.
@MainActor
private final class CountingTaskService: ProductivityService {
    var titles: [String] = []
    var beforeAnswer: (() -> Void)?

    private var unused: ProductivityError { .offline }

    func addTask(title: String, clientId: UUID) async throws -> ProdTask {
        titles.append(title)
        beforeAnswer?()
        return ProdTask(id: clientId.uuidString, title: title, note: "", due: nil, origin: nil, doneAt: nil,
                        section: .later, flags: [], assistantNote: nil)
    }

    func today() async throws -> ProdToday { throw unused }
    func upcoming() async throws -> [ProdDay] { throw unused }
    func tasks() async throws -> [ProdTask] { throw unused }
    func pendingProposals() async throws -> [ProdProposal] { throw unused }
    func proposal(id: String) async throws -> ProdProposal { throw unused }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State { throw unused }
    func discard(id: String) async throws { throw unused }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal { throw unused }
    func completeTask(id: String) async throws { throw unused }
    func toolsServers() async throws -> [ToolsServer] { throw unused }
    func saveRules(serverId: String, tools: [ProdTool]) async throws { throw unused }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
    func startSession(serverIds: [String], shell: Bool) async throws -> String { throw unused }
    func routines() async throws -> [ProdRoutine] { throw unused }
    func routine(id: String) async throws -> ProdRoutine { throw unused }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { throw unused }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine { throw unused }
    func deleteRoutine(id: String) async throws { throw unused }
    func templates() async throws -> [ProdTemplate] { throw unused }
    func draftRoutine(description: String) async throws -> ProdRoutine { throw unused }
    func rehearse(routineId: String) async throws -> ProdRehearsal { throw unused }
    func files(routineId: String) async throws -> ProdRoutineFiles { throw unused }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        throw unused
    }
}
