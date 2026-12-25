import XCTest
import ACP
@testable import ACPClient

/// The gateway's Productivity state read from `initialize` (28.3, contract section 5).
final class GatewayProductivityStateTests: XCTestCase {
    private func parse(meta: [String: ACP.Value]) -> GatewayInfo? {
        let result: ACP.Value = .object([
            "protocolVersion": .number(1),
            "_meta": .object(["acpcode/gateway": .object(meta)]),
        ])
        return ACPInitializeParser.parse(result: result)?.gateway
    }

    private func base(_ extra: [String: ACP.Value] = [:], extensions: [String] = ["projects", "sessions"]) -> [String: ACP.Value] {
        var object: [String: ACP.Value] = [
            "version": .string("0.4.0"),
            "extensions": .array(extensions.map { .string($0) }),
        ]
        for (key, value) in extra { object[key] = value }
        return object
    }

    func testTheFieldOnIsOn() {
        XCTAssertEqual(parse(meta: base(["productivity": .string("on")]))?.productivityState, .on)
    }

    func testTheFieldOffIsOff() {
        XCTAssertEqual(parse(meta: base(["productivity": .string("off")]))?.productivityState, .off)
    }

    func testAnOtherwiseUnknownFieldValueFallsBackToTheExtensions() {
        XCTAssertEqual(parse(meta: base(["productivity": .string("maybe")]))?.productivityState, .unknown)
        XCTAssertEqual(parse(meta: base(["productivity": .string("maybe")], extensions: ["productivity"]))?.productivityState, .on)
        XCTAssertEqual(parse(meta: base(["productivity": .number(1)]))?.productivityState, .unknown)
    }

    func testNoFieldAndNoExtensionIsUnknown() {
        XCTAssertEqual(parse(meta: base())?.productivityState, .unknown, "an older gateway is not told it is off")
    }

    func testNoFieldButTheExtensionIsOn() {
        XCTAssertEqual(parse(meta: base(extensions: ["productivity"]))?.productivityState, .on)
    }

    func testTheExtensionWinsOverAFieldThatSaysOff() {
        XCTAssertEqual(parse(meta: base(["productivity": .string("off")], extensions: ["productivity"]))?.productivityState, .on)
    }

    func testTheInitialiserKeepsItsOldShapeAndDerivesTheState() {
        let plain = GatewayInfo(version: "0.4.0", extensions: ["projects"])
        XCTAssertEqual(plain.productivityState, .unknown)
        let withExtension = GatewayInfo(version: "0.4.0", extensions: ["productivity"])
        XCTAssertEqual(withExtension.productivityState, .on)
        let off = GatewayInfo(version: "0.4.0", extensions: [], productivityState: .off)
        XCTAssertEqual(off.productivityState, .off)
        let offWithExtension = GatewayInfo(version: "0.4.0", extensions: ["productivity"], productivityState: .off)
        XCTAssertEqual(offWithExtension.productivityState, .on)
    }

    func testTheFieldHelperAcceptsOnlyOnAndOff() {
        XCTAssertEqual(GatewayProductivityState.field("on"), .on)
        XCTAssertEqual(GatewayProductivityState.field("off"), .off)
        XCTAssertNil(GatewayProductivityState.field("unknown"))
        XCTAssertNil(GatewayProductivityState.field(""))
        XCTAssertNil(GatewayProductivityState.field(nil))
    }
}
