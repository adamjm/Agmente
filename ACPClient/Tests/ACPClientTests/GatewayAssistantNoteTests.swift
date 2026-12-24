import XCTest
import ACP
@testable import ACPClient

/// `assistantNote` on an agenda event or task (gateway run_note.go, agenda_api.go). The note is model output that
/// mail can influence, so it is kept only when it is marked as the assistant's and has text. Anything else is dropped,
/// and the row still decodes.
final class GatewayAssistantNoteTests: XCTestCase {
    private func note(text: ACP.Value? = .string("Bring the signed form"), by: String? = "assistant") -> ACP.Value {
        var row: [String: ACP.Value] = [
            "runId": .string("run-1"), "created": .string("2026-12-24T07:02:00+00:00"),
        ]
        if let text { row["text"] = text }
        if let by { row["by"] = .string(by) }
        return .object(row)
    }

    private func event(note: ACP.Value?) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "serverId": .string("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), "id": .string("ev1"), "title": .string("Dentist"),
            "start": .string("2026-12-24T09:00:00+00:00"), "end": .string("2026-12-24T09:30:00+00:00"),
            "allDay": .bool(false), "flags": .array([]),
        ]
        if let note { row["assistantNote"] = note }
        return .object(row)
    }

    private func task(note: ACP.Value?) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "serverId": .string("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), "id": .string("t1"), "title": .string("Send invoice"),
            "done": .bool(false), "canComplete": .bool(true), "flags": .array([]),
        ]
        if let note { row["assistantNote"] = note }
        return .object(row)
    }

    func testEventCarriesAssistantNote() throws {
        let decoded = try GatewayAgendaEvent(gatewayValue: event(note: note()))
        XCTAssertEqual(decoded.assistantNote?.text, "Bring the signed form")
        XCTAssertEqual(decoded.assistantNote?.runId, "run-1")
        XCTAssertEqual(decoded.assistantNote?.created, "2026-12-24T07:02:00+00:00")
    }

    func testTaskCarriesAssistantNote() throws {
        let decoded = try GatewayAgendaTask(gatewayValue: task(note: note()))
        XCTAssertEqual(decoded.assistantNote?.text, "Bring the signed form")
    }

    func testRowWithoutNoteHasNone() throws {
        XCTAssertNil(try GatewayAgendaEvent(gatewayValue: event(note: nil)).assistantNote)
        XCTAssertNil(try GatewayAgendaTask(gatewayValue: task(note: nil)).assistantNote)
    }

    func testNoteNotMarkedAsAssistantIsDropped() throws {
        XCTAssertNil(try GatewayAgendaEvent(gatewayValue: event(note: note(by: "user"))).assistantNote)
        XCTAssertNil(try GatewayAgendaTask(gatewayValue: task(note: note(by: nil))).assistantNote)
    }

    func testNoteWithoutUsableTextIsDropped() throws {
        XCTAssertNil(try GatewayAgendaEvent(gatewayValue: event(note: note(text: nil))).assistantNote)
        XCTAssertNil(try GatewayAgendaEvent(gatewayValue: event(note: note(text: .int(4)))).assistantNote)
        XCTAssertNil(try GatewayAgendaEvent(gatewayValue: event(note: note(text: .string("")))).assistantNote)
    }

    func testNoteThatIsNotAnObjectIsDroppedAndRowStillDecodes() throws {
        let decoded = try GatewayAgendaEvent(gatewayValue: event(note: .string("loose text")))
        XCTAssertNil(decoded.assistantNote)
        XCTAssertEqual(decoded.title, "Dentist")
    }

    func testNoteKeepsItsTextUnchanged() throws {
        let text = "Line one\nLine two with *markdown* and https://example.com"
        let decoded = try GatewayAgendaTask(gatewayValue: task(note: note(text: .string(text))))
        XCTAssertEqual(decoded.assistantNote?.text, text)
    }
}
