import XCTest
import ACP
@testable import ACPClient

/// The tail replay's request and answer (goals plan 23.5, part D).
final class GatewayTailTests: XCTestCase {
    private final class TailFakeGateway: GatewayCalling, @unchecked Sendable {
        var params: ACP.Value?
        var answer: ACP.Value = .object([:])

        func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
            self.params = params
            return answer
        }
    }

    func testTailTurnsGoIntoTheRequest() async throws {
        let fake = TailFakeGateway()
        fake.answer = .object(["headSeq": .int(90), "fromSeq": .int(41), "turnsBefore": .int(7),
                               "state": .array([.object(["method": .string("session/update")])])])
        let result = try await GatewayClient(fake).subscribe(sessionId: "s1", afterSeq: 0, tailTurns: 5)
        XCTAssertEqual(fake.params, .object(["sessionId": .string("s1"), "afterSeq": .int(0), "tailTurns": .int(5)]))
        XCTAssertEqual(result.headSeq, 90)
        XCTAssertEqual(result.fromSeq, 41)
        XCTAssertEqual(result.turnsBefore, 7)
        XCTAssertEqual(result.state.count, 1)
    }

    func testWithoutTailTurnsTheKeyIsLeftOut() async throws {
        let fake = TailFakeGateway()
        fake.answer = .object(["headSeq": .int(12)])
        let result = try await GatewayClient(fake).subscribe(sessionId: "s1", afterSeq: 0, tailTurns: nil)
        XCTAssertEqual(fake.params, .object(["sessionId": .string("s1"), "afterSeq": .int(0)]))
        XCTAssertEqual(result, GatewaySubscription(headSeq: 12))
    }

    func testAnAnswerWithoutAHeadIsInvalid() async {
        let fake = TailFakeGateway()
        fake.answer = .object(["fromSeq": .int(1)])
        do {
            _ = try await GatewayClient(fake).subscribe(sessionId: "s1", afterSeq: 0, tailTurns: 5)
            XCTFail("expected an error")
        } catch {
            XCTAssertEqual(error as? GatewayError, .invalidResponse("headSeq"))
        }
    }

    func testMissingTailFieldsDefaultToTheWholeLog() throws {
        let plain = try GatewaySubscription(gatewayValue: .object(["headSeq": .int(3)]))
        XCTAssertEqual(plain.fromSeq, 1)
        XCTAssertEqual(plain.turnsBefore, 0)
        XCTAssertEqual(plain.state, [])
    }
}
