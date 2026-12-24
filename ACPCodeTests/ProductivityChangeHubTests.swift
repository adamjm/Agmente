import XCTest
import ACPClient
@testable import ACPCode

/// `_acpcode/productivity/changed` (gateway productivity_changed.go): one coalesced delivery per burst, to the
/// screens of the selected server that watch the kind. Nothing here sends a request.
@MainActor
final class ProductivityChangeHubTests: XCTestCase {
    private final class Listener: ProductivityChangeListener {
        let changeServerId: String?
        let watchedChanges: Set<GatewayProductivityChange>
        private(set) var received: [Set<GatewayProductivityChange>] = []

        init(serverId: String?, watches: Set<GatewayProductivityChange>) {
            changeServerId = serverId
            watchedChanges = watches
        }

        func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
            received.append(changed)
        }
    }

    private func settle() async {
        try? await Task.sleep(for: .milliseconds(300))
    }

    func testBatchCoalescesRepeatedKinds() {
        var batch = ProductivityChangeBatch()
        batch.add([.items])
        batch.add([.items, .rules])
        XCTAssertEqual(batch.take(), [.items, .rules])
        XCTAssertTrue(batch.take().isEmpty, "a taken batch starts empty")
    }

    func testBurstIsOneDelivery() async {
        let hub = ProductivityChangeHub(delay: .milliseconds(30))
        let listener = Listener(serverId: "srv", watches: [.items, .proposals])
        hub.register(listener)
        hub.deliver([.items], serverId: "srv")
        hub.deliver([.items], serverId: "srv")
        hub.deliver([.proposals], serverId: "srv")
        await settle()
        XCTAssertEqual(listener.received, [[.items, .proposals]])
    }

    func testOtherServerIsNotTold() async {
        let hub = ProductivityChangeHub(delay: .milliseconds(10))
        let listener = Listener(serverId: "srv-a", watches: [.items])
        hub.register(listener)
        hub.deliver([.items], serverId: "srv-b")
        await settle()
        XCTAssertTrue(listener.received.isEmpty)
    }

    func testListenerGetsOnlyTheKindsItWatches() async {
        let hub = ProductivityChangeHub(delay: .milliseconds(10))
        let routines = Listener(serverId: nil, watches: [.routines])
        hub.register(routines)
        hub.deliver([.items], serverId: "srv")
        await settle()
        XCTAssertTrue(routines.received.isEmpty)
    }

    func testListenerWithoutServerGetsAnyServer() async {
        let hub = ProductivityChangeHub(delay: .milliseconds(10))
        let rules = Listener(serverId: nil, watches: [.rules])
        hub.register(rules)
        hub.deliver([.rules], serverId: "srv")
        await settle()
        XCTAssertEqual(rules.received, [[.rules]])
    }

    func testReleasedListenerIsForgotten() async {
        let hub = ProductivityChangeHub(delay: .milliseconds(10))
        var gone: Listener? = Listener(serverId: nil, watches: [.items])
        hub.register(gone!)
        gone = nil
        hub.deliver([.items], serverId: "srv")
        await settle()
        XCTAssertEqual(hub.liveListenerCount, 0)
    }

    func testUnknownKindsNeverReachTheHub() {
        XCTAssertNil(GatewayProductivityChange.parse(.object(["what": .string("calendar")])))
    }
}
