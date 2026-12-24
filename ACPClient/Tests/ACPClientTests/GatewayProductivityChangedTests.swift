import XCTest
import ACP
@testable import ACPClient

/// `_acpcode/productivity/changed {what}` (gateway productivity_changed.go). The notification carries no content;
/// an unknown kind is ignored, so a newer gateway cannot break an older app.
final class GatewayProductivityChangedTests: XCTestCase {
    func testMethodName() {
        XCTAssertEqual(GatewayProductivityChange.method, "_acpcode/productivity/changed")
    }

    func testEachKnownKindParses() {
        let pairs: [(String, GatewayProductivityChange)] = [
            ("items", .items), ("proposals", .proposals), ("routines", .routines), ("rules", .rules),
        ]
        for (wire, kind) in pairs {
            XCTAssertEqual(GatewayProductivityChange.parse(.object(["what": .string(wire)])), kind, wire)
        }
    }

    func testUnknownKindIsIgnored() {
        XCTAssertNil(GatewayProductivityChange.parse(.object(["what": .string("calendar")])))
        XCTAssertNil(GatewayProductivityChange.parse(.object(["what": .string("")])))
    }

    func testMissingOrNonStringKindIsIgnored() {
        XCTAssertNil(GatewayProductivityChange.parse(nil))
        XCTAssertNil(GatewayProductivityChange.parse(.object([:])))
        XCTAssertNil(GatewayProductivityChange.parse(.object(["what": .int(1)])))
    }

    func testExtraFieldsAreIgnored() {
        let params: ACP.Value = .object(["what": .string("items"), "count": .int(3), "other": .string("x")])
        XCTAssertEqual(GatewayProductivityChange.parse(params), .items)
    }
}
