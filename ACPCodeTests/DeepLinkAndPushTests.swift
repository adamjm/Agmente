import XCTest
import ACP
import ACPClient
@testable import ACPCode

final class DeepLinkTests: XCTestCase {
    private let server = UUID(uuidString: "2F0C6E4A-1B7D-4C8E-9A55-0123456789AB")!

    func testAValidLinkNamesAServerAndASession() {
        let url = URL(string: "acpcode://session/\(server.uuidString)/sess-7f3af01c45066fe9")!
        XCTAssertEqual(DeepLink.parse(url), .session(serverId: server, sessionId: "sess-7f3af01c45066fe9"))
    }

    func testSchemeAndHostAreCaseInsensitive() {
        let url = URL(string: "ACPCODE://Session/\(server.uuidString.lowercased())/abc")!
        XCTAssertEqual(DeepLink.parse(url), .session(serverId: server, sessionId: "abc"))
    }

    func testALinkSurvivesTheRoundTripEvenWithAwkwardSessionIds() {
        for id in ["sess-1", "with space", "a+b=c&d", "ünï-çødé", "%41", "emoji-🚀", "dots..and--dashes", String(repeating: "x", count: 200)] {
            let link = DeepLink.session(serverId: server, sessionId: id)
            XCTAssertEqual(DeepLink.parse(link.url), link, id)
        }
    }

    func testAnythingElseIsRefused() {
        let id = server.uuidString
        let refused = [
            "https://session/\(id)/abc",                  // wrong scheme
            "acpcode://sessions/\(id)/abc",               // wrong host
            "acpcode://session/\(id)",                    // no session
            "acpcode://session/\(id)/",                   // empty session
            "acpcode://session/\(id)/a/b",                // extra part
            "acpcode://session/not-a-uuid/abc",           // bad server id
            "acpcode://session//abc",                     // no server id
            "acpcode://\(id)/abc",                        // no host
            "acpcode:session/\(id)/abc",                  // no authority
            "acpcode://evil.example/session/\(id)/abc",   // another host
            "acpcode://session/\(id)/%2F",                // an encoded slash in the id
            "acpcode://session/\(id)/%00",                // a control character
            "acpcode://session/\(id)/\(String(repeating: "x", count: 201))", // too long
            "acpcode://user@session/\(id)/abc",           // userinfo
            "acpcode://session:8080/\(id)/abc",           // a port
        ]
        for text in refused {
            guard let url = URL(string: text) else { continue }
            XCTAssertNil(DeepLink.parse(url), text)
        }
    }

    func testAQueryOrFragmentChangesNothing() {
        let url = URL(string: "acpcode://session/\(server.uuidString)/abc?action=approve&answer=allow#send")!
        XCTAssertEqual(DeepLink.parse(url), .session(serverId: server, sessionId: "abc"), "extra parts are ignored, never acted on")
    }

    func testProductivityLinksParseOnlyTheTwoPages() {
        XCTAssertEqual(DeepLink.parse(URL(string: "acpcode://productivity/approvals")!), .productivity(.approvals))
        XCTAssertEqual(DeepLink.parse(URL(string: "acpcode://productivity/routines")!), .productivity(.routines))
        for page in DeepLink.ProductivityLink.allCases {
            let link = DeepLink.productivity(page)
            XCTAssertEqual(DeepLink.parse(link.url), link)
        }
    }

    func testProductivityLinksAreRefusedUnlessTheyNameAKnownPage() {
        let refused = [
            "acpcode://productivity",                   // no page
            "acpcode://productivity/",                  // empty page
            "acpcode://productivity/Approvals",         // case-sensitive page name
            "acpcode://productivity/today",             // not a link target
            "acpcode://productivity/send",              // no action is ever named
            "acpcode://productivity/approvals/extra",   // extra part
            "acpcode://user@productivity/approvals",    // userinfo
            "acpcode://productivity:8080/approvals",    // a port
            "acpcode://session/approvals",              // wrong host for a page
        ]
        for text in refused {
            guard let url = URL(string: text) else { continue }
            XCTAssertNil(DeepLink.parse(url), text)
        }
    }

    func testARunPushOpensItsPageAndNamesNoSession() {
        // The gateway's own payloads (push.BuildRun): aps and event, no sessionId.
        let waiting: [AnyHashable: Any] = ["aps": ["alert": ["title": "Assistant", "body": "2 actions need approval"]], "event": "actions_waiting"]
        let failed: [AnyHashable: Any] = ["aps": ["alert": ["title": "Assistant", "body": "Routine didn't run"]], "event": "run_failed"]
        XCTAssertEqual(DeepLink.fromProductivityPush(userInfo: waiting), .productivity(.approvals))
        XCTAssertEqual(DeepLink.fromProductivityPush(userInfo: failed), .productivity(.routines))
        XCTAssertNil(DeepLink.fromPush(userInfo: waiting, serverId: server), "a run push has no session to open")
    }

    func testOtherPushesAreNotProductivityPushes() {
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: ["event": "turn_ended", "sessionId": "s1"]))
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: ["event": "approval_needed", "sessionId": "s1"]))
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: ["event": "today"]), "there is no today push")
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: ["event": "Actions_Waiting"]), "the event is matched exactly")
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: ["event": 1]))
        XCTAssertNil(DeepLink.fromProductivityPush(userInfo: [:]))
    }

    func testAPushPayloadGivesTheSessionOnTheCallersServer() {
        let payload: [AnyHashable: Any] = ["aps": ["alert": ["title": "Site", "body": "Turn finished"]], "sessionId": "sess-9", "event": "turn_ended"]
        XCTAssertEqual(DeepLink.fromPush(userInfo: payload, serverId: server), .session(serverId: server, sessionId: "sess-9"))
        XCTAssertNil(DeepLink.fromPush(userInfo: ["event": "turn_ended"], serverId: server))
        XCTAssertNil(DeepLink.fromPush(userInfo: ["sessionId": 7], serverId: server))
        XCTAssertNil(DeepLink.fromPush(userInfo: ["sessionId": "a/b"], serverId: server))
        XCTAssertNil(DeepLink.fromPush(userInfo: ["sessionId": ""], serverId: server))
    }
}

@MainActor
final class DeepLinkRoutingTests: XCTestCase {
    private var model: AppViewModel!

    override func setUp() {
        super.setUp()
        model = AppViewModel(storage: .inMemory(), defaults: UserDefaults(suiteName: "DeepLinkRoutingTests.\(UUID().uuidString)")!,
                             shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(name: "First", scheme: "ws", host: "localhost:9001", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp")
        model.addServer(name: "Second", scheme: "ws", host: "localhost:9002", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp")
    }

    func testALinkSelectsItsServerAndNamesTheSession() throws {
        let first = try XCTUnwrap(model.servers.first { $0.name == "First" })
        let second = try XCTUnwrap(model.servers.first { $0.name == "Second" })
        XCTAssertEqual(model.selectedServerId, second.id, "the last server added is selected")
        let outcome = model.resolveDeepLink(DeepLink.session(serverId: first.id, sessionId: "sess-1").url)
        XCTAssertEqual(outcome, .open(sessionId: "sess-1"))
        XCTAssertEqual(model.selectedServerId, first.id)
    }

    func testALinkToTheSelectedServerDoesNotReselectIt() throws {
        let selected = try XCTUnwrap(model.selectedServerId)
        XCTAssertEqual(model.resolveDeepLink(DeepLink.session(serverId: selected, sessionId: "s").url), .open(sessionId: "s"))
        XCTAssertEqual(model.selectedServerId, selected)
    }

    func testALinkToAServerThisDeviceDoesNotHaveChangesNothing() throws {
        let before = model.selectedServerId
        let outcome = model.resolveDeepLink(DeepLink.session(serverId: UUID(), sessionId: "s").url)
        XCTAssertEqual(outcome, .unknownServer)
        XCTAssertEqual(model.selectedServerId, before)
    }

    func testAProductivityLinkWaitsWhileTheServerHasNotAnsweredInitialize() throws {
        // A cold launch from a push: nothing is known yet, so the link is neither opened nor refused.
        let before = model.selectedServerId
        XCTAssertEqual(model.selectedProductivityReadiness, .unknown)
        XCTAssertEqual(model.resolveDeepLink(DeepLink.productivity(.approvals).url), .productivityPending(.approvals))
        XCTAssertEqual(model.selectedServerId, before)
    }

    func testAProductivityLinkIsRefusedOnAServerWithoutTheWorkspace() throws {
        let server = try XCTUnwrap(model.selectedServerViewModel)
        server.updateGatewayInfo(nil) // initialize answered, and it is not a gateway
        XCTAssertEqual(model.selectedProductivityReadiness, .unavailable)
        let before = model.selectedServerId
        XCTAssertEqual(model.resolveDeepLink(DeepLink.productivity(.routines).url), .productivityUnavailable)
        XCTAssertEqual(model.selectedServerId, before)
    }

    func testAnInvalidLinkChangesNothing() throws {
        let before = model.selectedServerId
        XCTAssertEqual(model.resolveDeepLink(URL(string: "acpcode://session/nope")!), .invalid)
        XCTAssertEqual(model.resolveDeepLink(URL(string: "https://example.com")!), .invalid)
        XCTAssertEqual(model.selectedServerId, before)
    }
}

@MainActor
final class NotificationTapTests: XCTestCase {
    func testAPushNamesAPageOrASessionAndNothingElse() {
        XCTAssertEqual(NotificationTap.from(userInfo: ["event": "actions_waiting"]),
                       .link(DeepLink.productivity(.approvals).url))
        XCTAssertEqual(NotificationTap.from(userInfo: ["event": "run_failed"]),
                       .link(DeepLink.productivity(.routines).url))
        XCTAssertEqual(NotificationTap.from(userInfo: ["event": "turn_ended", "sessionId": "s1"]), .session("s1"))
        XCTAssertNil(NotificationTap.from(userInfo: ["event": "turn_ended"]))
        XCTAssertNil(NotificationTap.from(userInfo: ["sessionId": "a/b"]))
    }

    func testATapDeliveredBeforeAnyoneListensIsKeptAndTakenOnce() {
        let inbox = NotificationTapInbox(center: NotificationCenter())
        inbox.deliver(.session("s1"))
        XCTAssertEqual(inbox.take(), .session("s1"))
        XCTAssertNil(inbox.take())
    }

    func testAnAreaSwitchKeepsAPageALinkOpened() {
        XCTAssertFalse(AreaRules.clearsMainArea(switchingTo: .productivity, showing: .approvals))
        XCTAssertTrue(AreaRules.clearsMainArea(switchingTo: .productivity, showing: nil))
        XCTAssertTrue(AreaRules.clearsMainArea(switchingTo: .code, showing: .routines))
        XCTAssertFalse(AreaRules.clearsMainArea(switchingTo: .code, showing: nil))
    }
}

private final class FakeCenter: NotificationAuthorizing {
    var status: PushAuthorization = .notDetermined
    var grant = true
    var error: Error?
    private(set) var requests = 0

    func authorizationStatus() async -> PushAuthorization { status }
    func requestAuthorization() async throws -> Bool {
        requests += 1
        if let error { throw error }
        status = grant ? .authorized : .denied
        return grant
    }
}

private final class FakeRegistrar: RemoteNotificationRegistrar {
    private(set) var registrations = 0
    @MainActor func registerForRemoteNotifications() { registrations += 1 }
}

@MainActor
final class PushRegistrationTests: XCTestCase {
    func testNothingIsAskedOrRegisteredUntilThePersonChooses() async {
        let center = FakeCenter(), registrar = FakeRegistrar()
        let push = PushRegistration(center: center, registrar: registrar)
        await push.refreshStatus()
        XCTAssertEqual(push.authorization, .notDetermined)
        XCTAssertEqual(center.requests, 0, "refreshing the status never asks")
        XCTAssertEqual(registrar.registrations, 0)
    }

    func testAllowingAsksOnceAndThenRegisters() async {
        let center = FakeCenter(), registrar = FakeRegistrar()
        let push = PushRegistration(center: center, registrar: registrar)
        await push.enable()
        XCTAssertEqual(center.requests, 1)
        XCTAssertEqual(push.authorization, .authorized)
        XCTAssertTrue(push.isAllowed)
        XCTAssertEqual(registrar.registrations, 1)
        XCTAssertNil(push.failure)
    }

    func testRefusingDoesNotRegister() async {
        let center = FakeCenter(), registrar = FakeRegistrar()
        center.grant = false
        let push = PushRegistration(center: center, registrar: registrar)
        await push.enable()
        XCTAssertEqual(push.authorization, .denied)
        XCTAssertFalse(push.isAllowed)
        XCTAssertEqual(registrar.registrations, 0)
    }

    func testAnErrorFromTheSystemIsShown() async {
        let center = FakeCenter(), registrar = FakeRegistrar()
        center.error = NSError(domain: "UNErrorDomain", code: 1, userInfo: [NSLocalizedDescriptionKey: "Notifications are not allowed"])
        let push = PushRegistration(center: center, registrar: registrar)
        await push.enable()
        XCTAssertEqual(push.failure, "Could not ask for permission: Notifications are not allowed")
        XCTAssertEqual(registrar.registrations, 0)
    }

    func testAnAllowedDeviceRegistersAgainEachLaunchBecauseTheTokenCanChange() async {
        let center = FakeCenter(), registrar = FakeRegistrar()
        center.status = .authorized
        let push = PushRegistration(center: center, registrar: registrar)
        await push.refreshStatus()
        XCTAssertEqual(registrar.registrations, 1)
        XCTAssertEqual(center.requests, 0)
    }

    func testTheTokenIsKeptAsHexAndAFailureClearsIt() {
        let push = PushRegistration(center: FakeCenter(), registrar: FakeRegistrar())
        push.didRegister(deviceToken: Data([0x00, 0x0a, 0xff, 0x10]))
        XCTAssertEqual(push.deviceToken, "000aff10")
        push.didFailToRegister(NSError(domain: "NSCocoaErrorDomain", code: 3000, userInfo: [NSLocalizedDescriptionKey: "no valid “aps-environment” entitlement string found for application"]))
        XCTAssertNil(push.deviceToken)
        XCTAssertNil(push.failure, "a missing entitlement is not shown as a failure")
        XCTAssertTrue(push.notAvailableInBuild)
        push.didRegister(deviceToken: Data([1]))
        XCTAssertFalse(push.notAvailableInBuild, "a later success clears the state")
        XCTAssertNil(push.failure)
    }

    func testAnyOtherRegistrationErrorIsStillShownAsAFailure() {
        let push = PushRegistration(center: FakeCenter(), registrar: FakeRegistrar())
        push.didFailToRegister(NSError(domain: "test", code: 1, userInfo: [NSLocalizedDescriptionKey: "network is down"]))
        XCTAssertEqual(push.failure, "Registration failed: network is down")
        XCTAssertFalse(push.notAvailableInBuild)
    }
}

private final class PushFakeCaller: GatewayCalling, @unchecked Sendable {
    var calls: [String] = []
    var params: ACP.Value?
    var error: Error?
    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append(method)
        self.params = params
        if let error { throw error }
        return .object([:])
    }
}

final class PushGatewaySyncTests: XCTestCase {
    private let withPush = GatewayInfo(version: "1", extensions: ["projects", "push"])
    private let withoutPush = GatewayInfo(version: "1", extensions: ["projects"])

    func testSendsTheTokenToAGatewayThatOffersPush() async {
        let fake = PushFakeCaller()
        let outcome = await PushGatewaySync.sync(token: "ab12", allowed: true, info: withPush, client: GatewayClient(fake), environment: .sandbox)
        XCTAssertEqual(outcome, .sent)
        XCTAssertEqual(fake.calls, ["_acpcode/push/register"])
        XCTAssertEqual(fake.params, .object(["deviceToken": .string("ab12"), "environment": .string("sandbox")]))
    }

    func testSendsNothingWhenAnyConditionFails() async {
        let cases: [(String?, Bool, GatewayInfo?, PushGatewaySync.Outcome)] = [
            (nil, true, withPush, .skippedNoToken),
            ("", true, withPush, .skippedNoToken),
            ("ab12", false, withPush, .skippedNotAllowed),
            ("ab12", true, withoutPush, .skippedNoPush),
            ("ab12", true, nil, .skippedNoPush),
        ]
        for (token, allowed, info, expected) in cases {
            let fake = PushFakeCaller()
            let outcome = await PushGatewaySync.sync(token: token, allowed: allowed, info: info, client: GatewayClient(fake))
            XCTAssertEqual(outcome, expected)
            XCTAssertTrue(fake.calls.isEmpty, "no call for \(expected)")
        }
    }

    func testAGatewayRefusalIsReportedWithoutTheToken() async {
        let fake = PushFakeCaller()
        fake.error = GatewayError.rpc(code: -32602, message: "deviceToken must be 64 to 200 hex digits")
        let outcome = await PushGatewaySync.sync(token: "secret-token-value", allowed: true, info: withPush, client: GatewayClient(fake))
        XCTAssertEqual(outcome, .failed("deviceToken must be 64 to 200 hex digits"))
        if case .failed(let message) = outcome { XCTAssertFalse(message.contains("secret-token-value")) }
    }
}
