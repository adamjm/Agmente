import ACPCodeTransport
import Foundation
import XCTest
@testable import ACPClient

/// The phone side of pairing (stage 3 of the simplification plan, D-177). The digit vector below is computed
/// independently with Python's hashlib (`SHA-256` of the joined lines, first four bytes, modulo 1,000,000). The
/// gateway's Go test must reproduce it.
final class GatewayPairingTests: XCTestCase {
    // Fixed inputs for the vector. The key is a P-256 SubjectPublicKeyInfo header and the point 04 00 01 .. 3f.
    static let spkiHeader: [UInt8] = [
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01,
        0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
    ]
    static let vectorGatewayID = "0123456789abcdef0123456789abcdef"
    static let vectorNonce = "00112233445566778899aabbccddeeff"
    static let vectorSecret = "Ab3_-" + String(repeating: "x", count: 38)
    static let vectorDigits = "451904"
    /// The commitment the Mac sends first, for the gateway id and nonce above (contract, simplify-build-plan 3).
    static let vectorCommit = "293612cff56eb91c9ffd703618c797281b52858720265f27c116fba5fbcaae4b"

    static var vectorSPKI: Data { Data(spkiHeader + [0x04] + (0..<64).map { UInt8($0) }) }

    private func request(secret: String = vectorSecret, name: String = "Adam's iPhone") -> GatewayPairingClient.Request {
        GatewayPairingClient.Request(
            url: URL(string: "wss://gateway.example.net:8443/pair")!,
            secret: secret,
            publicKeySPKI: Self.vectorSPKI,
            publicKeyPEM: "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n",
            name: name
        )
    }

    // MARK: Digits

    func testTheDigitsMatchTheIndependentVector() {
        let digits = GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: Self.vectorNonce,
                                           publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret)
        XCTAssertEqual(digits, Self.vectorDigits)
    }

    func testAChangedInputChangesTheDigits() {
        let base = GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: Self.vectorNonce,
                                         publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret)
        var other = Self.vectorSPKI
        other[other.count - 1] ^= 0x01
        let changedKey = GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: Self.vectorNonce,
                                               publicKeySPKI: other, secret: Self.vectorSecret)
        XCTAssertNotEqual(changedKey, base, "a swapped key must change the digits")
        XCTAssertNotEqual(GatewayPairing.digits(gatewayId: "ffffffffffffffffffffffffffffffff", nonce: Self.vectorNonce,
                                                publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret), base)
        XCTAssertNotEqual(GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: "ffffffffffffffffffffffffffffffff",
                                                publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret), base)
        XCTAssertNotEqual(GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: Self.vectorNonce,
                                                publicKeySPKI: Self.vectorSPKI, secret: "Ab3_-" + String(repeating: "y", count: 38)), base)
    }

    func testTheDigitsAreAlwaysSixDigitsWithLeadingZeros() {
        for index in 0..<300 {
            let nonce = String(format: "%032ld", index)
            let digits = GatewayPairing.digits(gatewayId: Self.vectorGatewayID, nonce: nonce,
                                               publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret)
            XCTAssertEqual(digits.count, 6)
            XCTAssertTrue(digits.allSatisfy(\.isASCII) && digits.allSatisfy(\.isNumber), digits)
        }
    }

    // MARK: Offer and name

    func testTheOfferHasExactlyTheContractsKeys() throws {
        let text = try GatewayPairing.offerJSON(name: "Adam's iPhone", publicKeyPEM: "PEM")
        let object = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(text.utf8)) as? [String: Any])
        XCTAssertEqual(Set(object.keys), ["type", "version", "name", "publicKey"])
        XCTAssertEqual(object["type"] as? String, "offer")
        XCTAssertEqual(object["version"] as? Int, 1)
        XCTAssertEqual(object["name"] as? String, "Adam's iPhone")
        XCTAssertEqual(object["publicKey"] as? String, "PEM")
    }

    func testTheNameIsCleanedAndCut() {
        XCTAssertEqual(GatewayPairing.cleanName("  Ada\nlove\u{202E}lace  "), "Adalovelace")
        XCTAssertEqual(GatewayPairing.cleanName("\u{200B}\n"), "iPhone")
        XCTAssertEqual(GatewayPairing.cleanName(""), "iPhone")
        let long = GatewayPairing.cleanName(String(repeating: "é", count: 40))
        XCTAssertLessThanOrEqual(long.utf8.count, 64)
        XCTAssertEqual(long, String(repeating: "é", count: 32), "cut on a character boundary")
    }

    // MARK: Messages

    private let gateway = "0123456789abcdef0123456789abcdef"
    private let nonce = "00112233445566778899aabbccddeeff"
    private let token = String(repeating: "T", count: 43)

    func testACheckIsRead() {
        let text = #"{"type":"check","nonce":"\#(nonce)","gatewayId":"\#(gateway)"}"#
        XCTAssertEqual(GatewayPairingMessage.decode(text), .check(nonce: nonce, gatewayId: gateway))
    }

    func testAPairedIsRead() {
        let text = #"{"type":"paired","token":"\#(token)","device":"work-1a2b","identity":"owner","gatewayId":"\#(gateway)"}"#
        XCTAssertEqual(GatewayPairingMessage.decode(text),
                       .paired(GatewayPairedDevice(token: token, device: "work-1a2b", identity: "owner", gatewayId: gateway)))
    }

    func testARefusedIsRead() {
        XCTAssertEqual(GatewayPairingMessage.decode(#"{"type":"refused","reason":"declined"}"#), .refused(reason: "declined"))
    }

    func testBadMessagesAreNotRead() {
        let bad = [
            #"{"type":"check","nonce":"ABC","gatewayId":"\#(gateway)"}"#,                // nonce not 32 lowercase hex
            #"{"type":"check","nonce":"\#(nonce)","gatewayId":"short"}"#,
            #"{"type":"paired","token":"has space","device":"d","identity":"owner","gatewayId":"\#(gateway)"}"#,
            #"{"type":"paired","token":"\#(token)","device":"bad id!","identity":"owner","gatewayId":"\#(gateway)"}"#,
            #"{"type":"paired","token":"\#(token)","device":"d","identity":"","gatewayId":"\#(gateway)"}"#,
            #"{"type":"other"}"#,
            #"not json"#,
            #"[1,2]"#,
        ]
        for text in bad {
            XCTAssertNil(GatewayPairingMessage.decode(text), text)
        }
        let big = #"{"type":"refused","reason":"declined","pad":""# + String(repeating: "a", count: 9000) + #""}"#
        XCTAssertNil(GatewayPairingMessage.decode(big), "a message over 8 KiB is refused")
    }

    // MARK: Commitment

    func testTheCommitmentMatchesTheIndependentVector() {
        XCTAssertEqual(GatewayPairing.commitment(gatewayId: Self.vectorGatewayID, nonce: Self.vectorNonce), Self.vectorCommit)
    }

    func testAChangedGatewayIdOrNonceChangesTheCommitment() {
        XCTAssertNotEqual(GatewayPairing.commitment(gatewayId: "fedcba9876543210fedcba9876543210", nonce: Self.vectorNonce), Self.vectorCommit)
        XCTAssertNotEqual(GatewayPairing.commitment(gatewayId: Self.vectorGatewayID, nonce: "ffeeddccbbaa99887766554433221100"), Self.vectorCommit)
    }

    func testAHelloIsRead() {
        XCTAssertEqual(GatewayPairingMessage.decode(#"{"type":"hello","commit":"\#(Self.vectorCommit)"}"#), .hello(commit: Self.vectorCommit))
    }

    func testBadHellosAreNotRead() {
        for text in [
            #"{"type":"hello","commit":"ABC"}"#,                                   // too short
            #"{"type":"hello","commit":"\#(Self.vectorCommit.uppercased())"}"#,    // not lowercase hex
            #"{"type":"hello"}"#,                                                   // no commitment
            #"{"type":42,"commit":"\#(Self.vectorCommit)"}"#,                      // type is not text
        ] {
            XCTAssertNil(GatewayPairingMessage.decode(text), text)
        }
    }

    // MARK: Machine

    private func machine() -> GatewayPairingMachine {
        GatewayPairingMachine(publicKeySPKI: Self.vectorSPKI, secret: Self.vectorSecret)
    }

    private func paired(gatewayId: String) -> GatewayPairingMessage {
        .paired(GatewayPairedDevice(token: token, device: "work-1a2b", identity: "owner", gatewayId: gatewayId))
    }

    /// The machine after the Mac's hello and the phone's offer, in the order the client drives it.
    private func offered(commit: String? = nil) -> GatewayPairingMachine {
        var state = machine()
        state.receive(.hello(commit: commit ?? Self.vectorCommit))
        XCTAssertTrue(state.offerAllowed)
        state.offerSent()
        return state
    }

    func testNoOfferIsAllowedBeforeTheHello() {
        var state = machine()
        XCTAssertFalse(state.offerAllowed)
        state.offerSent()
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testOneOfferIsAllowedAfterTheHello() {
        var state = machine()
        state.receive(.hello(commit: Self.vectorCommit))
        state.offerSent()
        XCTAssertFalse(state.offerAllowed)
        XCTAssertEqual(state.state, .connecting)
        state.offerSent()
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testCheckBeforeTheHelloIsAProtocolError() {
        var state = machine()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testCheckBeforeTheOfferIsAProtocolError() {
        var state = machine()
        state.receive(.hello(commit: Self.vectorCommit))
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testASecondHelloIsAProtocolError() {
        var state = offered()
        state.receive(.hello(commit: Self.vectorCommit))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    /// The attack the commitment stops: after the key has arrived, a new commitment and a check that matches it. The
    /// phone keeps the first commitment, so no digits are ever shown for the second.
    func testASecondCommitmentNeverReplacesTheFirst() {
        let nonce = "ffeeddccbbaa99887766554433221100"
        var state = offered()
        state.receive(.hello(commit: GatewayPairing.commitment(gatewayId: Self.vectorGatewayID, nonce: nonce)))
        XCTAssertEqual(state.state, .failed(.protocolError))
        state.receive(.check(nonce: nonce, gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testAChangedNonceIsRefusedBeforeAnyDigitsAreShown() {
        var state = offered()
        state.receive(.check(nonce: "ffeeddccbbaa99887766554433221100", gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.commitMismatch))
    }

    func testAChangedGatewayIdIsRefusedBeforeAnyDigitsAreShown() {
        var state = offered()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: "fedcba9876543210fedcba9876543210"))
        XCTAssertEqual(state.state, .failed(.commitMismatch))
    }

    func testAPairedAfterACommitmentMismatchIsNotTaken() {
        var state = offered()
        state.receive(.check(nonce: "ffeeddccbbaa99887766554433221100", gatewayId: Self.vectorGatewayID))
        state.receive(paired(gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.commitMismatch))
    }

    func testTheHappyPathShowsDigitsThenPairs() {
        var state = offered()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .waiting(digits: Self.vectorDigits))
        state.receive(paired(gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .paired(GatewayPairedDevice(token: token, device: "work-1a2b", identity: "owner", gatewayId: Self.vectorGatewayID)))
    }

    func testPairedBeforeTheCheckIsAProtocolError() {
        var state = machine()
        state.receive(paired(gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testPairedForAnotherGatewayIsAProtocolError() {
        var state = offered()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        state.receive(paired(gatewayId: "ffffffffffffffffffffffffffffffff"))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testASecondCheckIsAProtocolError() {
        var state = offered()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.protocolError))
    }

    func testRefusalsMapToTheirFailures() {
        let cases: [(String, GatewayPairingFailure)] = [
            ("declined", .declined), ("expired", .expired), ("used", .used),
            ("bad_key", .badKey), ("bad_offer", .badOffer), ("something_new", .protocolError),
        ]
        for (reason, failure) in cases {
            var state = machine()
            state.receive(.refused(reason: reason))
            XCTAssertEqual(state.state, .failed(failure), reason)
        }
    }

    func testAHandshakeStatusMapsToItsFailure() {
        var used = machine()
        used.handshakeRefused(status: 401)
        XCTAssertEqual(used.state, .failed(.used))
        var limited = machine()
        limited.handshakeRefused(status: 429)
        XCTAssertEqual(limited.state, .failed(.rateLimited))
        var other = machine()
        other.handshakeRefused(status: 403)
        XCTAssertEqual(other.state, .failed(.unreachable))
    }

    func testTheFirstFailureIsKept() {
        var state = offered()
        state.receive(.check(nonce: Self.vectorNonce, gatewayId: Self.vectorGatewayID))
        state.receive(.refused(reason: "declined"))
        state.socketClosed()
        state.receive(paired(gatewayId: Self.vectorGatewayID))
        XCTAssertEqual(state.state, .failed(.declined))
    }

    func testEveryFailureIsOnePlainSentenceAndNeverShowsTheSecret() {
        let all: [GatewayPairingFailure] = [.declined, .expired, .used, .badKey, .badOffer, .rateLimited, .unreachable,
                                            .closed, .protocolError, .timedOut, .cancelled, .commitMismatch]
        for failure in all {
            XCTAssertTrue(failure.message.hasSuffix("."), failure.message)
            // Two short sentences at most: some texts are the contract's own two-sentence wording.
            XCTAssertLessThanOrEqual(failure.message.filter { $0 == "." }.count, 2, failure.message)
            XCTAssertFalse(failure.message.contains("\n"), failure.message)
            XCTAssertFalse(failure.message.contains(Self.vectorSecret))
        }
        XCTAssertEqual(GatewayPairingFailure.used.message, "This code has expired or was already used. Run pair again on your Mac.")
    }

    // MARK: Client, with a scripted socket

    /// A socket that returns the events a test pushes, in order, and ends when the client closes it.
    private final class ScriptedSocket: WebSocketConnection, @unchecked Sendable {
        private let connectError: Error?
        private let stream: AsyncStream<WebSocketEvent>
        private let continuation: AsyncStream<WebSocketEvent>.Continuation
        private let lock = NSLock()
        private var iterator: AsyncStream<WebSocketEvent>.AsyncIterator
        private(set) var headers: [String: String] = [:]
        private(set) var sent: [String] = []
        private(set) var closeCount = 0

        init(connectError: Error? = nil) {
            self.connectError = connectError
            var continuation: AsyncStream<WebSocketEvent>.Continuation!
            stream = AsyncStream { continuation = $0 }
            self.continuation = continuation
            iterator = stream.makeAsyncIterator()
        }

        func push(_ event: WebSocketEvent) { continuation.yield(event) }

        func connect(headers: [String: String]) async throws {
            lock.withLock { self.headers = headers }
            if let connectError { throw connectError }
        }

        func send(text: String) async throws { lock.withLock { sent.append(text) } }

        func receive() async throws -> WebSocketEvent {
            // The client reads one message at a time, so only one caller iterates.
            guard let event = await iterator.next() else { throw WebSocketError.notConnected }
            return event
        }

        func close() async {
            lock.withLock { closeCount += 1 }
            continuation.finish()
        }

        func ping() async throws {}
    }

    private struct OneSocketProvider: WebSocketProviding {
        let socket: ScriptedSocket
        func makeConnection(url: URL) -> WebSocketConnection { socket }
    }

    private final class Box<Value>: @unchecked Sendable {
        var value: Value?
        init() {}
    }

    private func check() -> WebSocketEvent {
        .text(#"{"type":"check","nonce":"\#(nonce)","gatewayId":"\#(gateway)"}"#)
    }

    private func hello(_ commit: String? = nil) -> WebSocketEvent {
        .text(#"{"type":"hello","commit":"\#(commit ?? Self.vectorCommit)"}"#)
    }

    func testTheClientPairsWhenTheMacConfirms() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(check())
        socket.push(.text(#"{"type":"paired","token":"\#(token)","device":"work-1a2b","identity":"owner","gatewayId":"\#(gateway)"}"#))
        socket.push(.closed(WebSocketCloseReason(code: 1000)))
        let digits = Box<String>()
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { value in
            digits.value = value
        }

        XCTAssertEqual(result, .paired(GatewayPairedDevice(token: token, device: "work-1a2b", identity: "owner", gatewayId: gateway)))
        XCTAssertEqual(digits.value, Self.vectorDigits)
        XCTAssertEqual(socket.headers["Authorization"], "Bearer \(Self.vectorSecret)")
        XCTAssertEqual(socket.sent.count, 1, "one offer")
        let offer = try? XCTUnwrap(JSONSerialization.jsonObject(with: Data((socket.sent.first ?? "").utf8)) as? [String: Any])
        XCTAssertEqual(offer?["type"] as? String, "offer")
        XCTAssertEqual(offer?["publicKey"] as? String, "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n")
        XCTAssertGreaterThanOrEqual(socket.closeCount, 1)
    }

    func testACheckBeforeTheHelloSendsNoOffer() async {
        let socket = ScriptedSocket()
        socket.push(check())
        socket.push(.closed(WebSocketCloseReason(code: 1000)))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in
            XCTFail("no digits before the hello")
        }
        XCTAssertEqual(result, .failed(.protocolError))
        XCTAssertEqual(socket.sent, [], "the key was sent before the Mac said hello")
    }

    func testASecondHelloIsAProtocolError() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(hello())
        socket.push(.closed(WebSocketCloseReason(code: 1000)))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in
            XCTFail("no digits after a second hello")
        }
        XCTAssertEqual(result, .failed(.protocolError))
        XCTAssertEqual(socket.sent.count, 1, "one offer, after the first hello")
    }

    /// A man in the middle who changes the nonce: the phone sees the Mac's commitment first, so it refuses the
    /// changed check before it shows any digit.
    func testAMiddlemanWhoChangesTheNonceNeverShowsDigits() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(.text(#"{"type":"check","nonce":"ffeeddccbbaa99887766554433221100","gatewayId":"\#(gateway)"}"#))
        socket.push(.text(#"{"type":"paired","token":"\#(token)","device":"work-1a2b","identity":"owner","gatewayId":"\#(gateway)"}"#))
        socket.push(.closed(WebSocketCloseReason(code: 1000)))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in
            XCTFail("digits were shown for a changed nonce")
        }
        XCTAssertEqual(result, .failed(.commitMismatch))
    }

    /// A man in the middle who changes the gateway id: the commitment covers it too.
    func testAMiddlemanWhoChangesTheGatewayIdNeverShowsDigits() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(.text(#"{"type":"check","nonce":"\#(nonce)","gatewayId":"fedcba9876543210fedcba9876543210"}"#))
        socket.push(.closed(WebSocketCloseReason(code: 1000)))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in
            XCTFail("digits were shown for a changed gateway id")
        }
        XCTAssertEqual(result, .failed(.commitMismatch))
    }

    func testAnExpiredCodeIsReportedAsUsed() async {
        let socket = ScriptedSocket(connectError: NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(401))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in
            XCTFail("no digits without a check")
        }
        XCTAssertEqual(result, .failed(.used))
    }

    func testAClosedSocketBeforeTheAnswerIsAFailure() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(check())
        socket.push(.closed(WebSocketCloseReason(code: 1008)))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in }
        XCTAssertEqual(result, .failed(.closed))
    }

    func testABinaryMessageIsAProtocolError() async {
        let socket = ScriptedSocket()
        socket.push(.binary(Data([1, 2, 3])))
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in }
        XCTAssertEqual(result, .failed(.protocolError))
    }

    func testCancellingTheTaskClosesTheSocketAndSaysCancelled() async {
        let socket = ScriptedSocket()
        socket.push(hello())
        socket.push(check())
        let pairing = request()
        let provider = OneSocketProvider(socket: socket)
        let task = Task {
            await GatewayPairingClient.run(pairing, provider: provider) { _ in }
        }
        // Give the client time to read the check and wait for the next message.
        try? await Task.sleep(for: .milliseconds(200))
        task.cancel()
        let result = await task.value
        XCTAssertEqual(result, .failed(.cancelled))
        XCTAssertGreaterThanOrEqual(socket.closeCount, 1)
    }

    // MARK: A cancel that races the connection

    /// Behaves as the real socket does: `close()` before the socket exists does nothing, and `receive()` then
    /// waits until a `close()` that comes after the connect.
    private final class SlowConnectSocket: WebSocketConnection, @unchecked Sendable {
        private let lock = NSLock()
        private var connected = false
        private var closed = false
        private var gateOpen = false

        func openGate() { lock.withLock { gateOpen = true } }
        var isClosed: Bool { lock.withLock { closed } }

        func connect(headers: [String: String]) async throws {
            while !lock.withLock({ gateOpen }) { await Self.pause() }
            lock.withLock { connected = true }
        }

        func send(text: String) async throws {}

        func receive() async throws -> WebSocketEvent {
            while !lock.withLock({ closed }) { await Self.pause() }
            throw WebSocketError.notConnected
        }

        func close() async { lock.withLock { if connected { closed = true } } }
        func ping() async throws {}

        /// A wait that a task cancel does not end early.
        private static func pause() async {
            await withCheckedContinuation { continuation in
                DispatchQueue.global().asyncAfter(deadline: .now() + .milliseconds(5)) { continuation.resume() }
            }
        }
    }

    private struct SlowProvider: WebSocketProviding {
        let socket: SlowConnectSocket
        func makeConnection(url: URL) -> WebSocketConnection { socket }
    }

    func testACancelBeforeTheSocketExistsIsNotLost() async {
        let socket = SlowConnectSocket()
        let pairing = request()
        let finished = expectation(description: "the cancelled run returns")
        let result = Box<GatewayPairingState>()
        let task = Task {
            result.value = await GatewayPairingClient.run(pairing, provider: SlowProvider(socket: socket)) { _ in }
            finished.fulfill()
        }
        try? await Task.sleep(for: .milliseconds(50))
        task.cancel()                                  // the socket is not there yet: close() does nothing
        try? await Task.sleep(for: .milliseconds(50))
        socket.openGate()
        await fulfillment(of: [finished], timeout: 3)
        XCTAssertEqual(result.value, .failed(.cancelled))
        XCTAssertTrue(socket.isClosed, "the socket is closed, not left waiting for the Mac")
    }

    func testAFailedConnectStillClosesTheSocket() async {
        let socket = ScriptedSocket(connectError: WebSocketError.notConnected)
        let result = await GatewayPairingClient.run(request(), provider: OneSocketProvider(socket: socket)) { _ in }
        XCTAssertEqual(result, .failed(.unreachable))
        XCTAssertEqual(socket.closeCount, 1, "a socket that did not connect is not left open")
    }

    // MARK: Hostile values

    func testANonceWithACombiningMarkIsRefused() {
        let marked = "0\u{300}" + String(nonce.dropFirst())
        XCTAssertNil(GatewayPairingMessage.decode(#"{"type":"check","nonce":"\#(marked)","gatewayId":"\#(gateway)"}"#))
    }

    func testTheTokenIsNeverInADescription() {
        let device = GatewayPairedDevice(token: token, device: "work-1a2b", identity: "owner", gatewayId: gateway)
        var dumped = ""
        dump(device, to: &dumped)
        for text in ["\(device)", String(describing: GatewayPairingState.paired(device)),
                     String(reflecting: GatewayPairingMessage.paired(device)), dumped] {
            XCTAssertFalse(text.contains(token), text)
        }
    }

    func testTheSecretIsNeverInADescription() {
        let pairing = request()
        var machine = GatewayPairingMachine(publicKeySPKI: pairing.publicKeySPKI, secret: pairing.secret)
        machine.receive(.hello(commit: Self.vectorCommit))
        machine.offerSent()
        machine.receive(.check(nonce: nonce, gatewayId: gateway))
        var dumped = ""
        dump(pairing, to: &dumped)
        dump(machine, to: &dumped)
        XCTAssertFalse("\(pairing) \(machine) \(dumped)".contains(pairing.secret))
    }
}
