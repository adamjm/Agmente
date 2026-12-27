import CoreData
import XCTest
@testable import ACPCode

/// The Add Server form allows a blank working directory, so a server saved that way must reach the store.
@MainActor
final class ServerBlankWorkingDirectoryTests: XCTestCase {
    func testServerWithBlankWorkingDirectoryIsSaved() throws {
        let controller = PersistenceController(inMemory: true)
        let scope = "com.acpcode.tests.\(UUID().uuidString)"
        let storage = SessionStorage(container: controller.container, keychain: KeychainStore(service: scope),
                                     identities: ClientIdentityStore(labelPrefix: scope))
        let server = ACPServerConfiguration(id: UUID(), name: "Blank", scheme: "wss", host: "example.test",
                                            token: "", cfAccessClientId: "", cfAccessClientSecret: "",
                                            workingDirectory: "")

        try! storage.saveServer(server)

        // A second context sees only what was really saved, not objects still pending in the first.
        let fresh = controller.container.newBackgroundContext()
        let count = try fresh.performAndWait {
            try fresh.count(for: NSFetchRequest<NSManagedObject>(entityName: "StoredServer"))
        }
        XCTAssertEqual(count, 1)
        XCTAssertEqual(storage.fetchServers().first?.workingDirectory, "")
    }
}
