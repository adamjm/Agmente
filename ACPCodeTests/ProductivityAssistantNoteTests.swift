import XCTest
import ACPClient
@testable import ACPCode

/// The assistant's note under an event or task (gateway run_note.go). The note is model output that mail can
/// influence: it is shown as plain text, hidden characters are marked, and its label says whose it is. It is kept
/// in the offline copy.
@MainActor
final class ProductivityAssistantNoteTests: XCTestCase {
    private let serverId = "0123456789abcdef0123456789abcdef"
    private let zone = TimeZone(identifier: "Europe/London")!
    private var directory: URL!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("prod-note-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private func note(_ text: String) -> GatewayAssistantNote {
        GatewayAssistantNote(text: text, runId: "run-1", created: "2026-12-24T07:02:00+00:00")
    }

    private func gatewayEvent(note: GatewayAssistantNote?) -> GatewayAgendaEvent {
        GatewayAgendaEvent(serverId: serverId, id: "ev1", title: "Dentist",
                           start: "2026-12-24T09:00:00+00:00", end: "2026-12-24T09:30:00+00:00",
                           allDay: false, location: nil, people: [], video: nil, flags: [],
                           assistantNote: note)
    }

    private func gatewayTask(note: GatewayAssistantNote?) -> GatewayAgendaTask {
        GatewayAgendaTask(serverId: serverId, id: "t1", title: "Send invoice", due: "2026-12-24", dueAllDay: true,
                          note: "Quarter two", origin: nil, done: false, doneAt: nil, canComplete: true,
                          flags: [], assistantNote: note)
    }

    func testEventNoteMapsAsPlainText() {
        let event = GatewayAgendaMapping.event(gatewayEvent(note: note("Bring the signed form")), zone: zone)
        XCTAssertEqual(event?.assistantNote?.text, "Bring the signed form")
        XCTAssertNotNil(event?.assistantNote?.created)
    }

    func testTaskNoteMapsAsPlainText() {
        let task = GatewayAgendaMapping.task(gatewayTask(note: note("Use the **new** template")),
                                             section: .today, zone: zone, now: Date())
        XCTAssertEqual(task.assistantNote?.text, "Use the **new** template", "markdown syntax is kept as typed")
    }

    func testHiddenCharactersInNoteAreMarked() {
        let hidden = "Pay\u{202E}gnol\u{200B} now"
        let event = GatewayAgendaMapping.event(gatewayEvent(note: note(hidden)), zone: zone)
        let shown = event?.assistantNote?.text ?? ""
        XCTAssertFalse(shown.unicodeScalars.contains { $0.value == 0x202E })
        XCTAssertFalse(shown.unicodeScalars.contains { $0.value == 0x200B })
        XCTAssertTrue(shown.contains("⟨U+202E⟩"))
        XCTAssertTrue(shown.contains("⟨U+200B⟩"))
    }

    func testRowWithoutNoteHasNoNote() {
        XCTAssertNil(GatewayAgendaMapping.event(gatewayEvent(note: nil), zone: zone)?.assistantNote)
        XCTAssertNil(GatewayAgendaMapping.task(gatewayTask(note: nil), section: .today, zone: zone, now: Date()).assistantNote)
    }

    func testEventLabelNamesTheAssistantsNote() throws {
        let event = try XCTUnwrap(GatewayAgendaMapping.event(gatewayEvent(note: note("Bring the signed form")), zone: zone))
        XCTAssertTrue(TodayRows.eventLabel(event).contains("Assistant's note, Bring the signed form"))
    }

    func testTaskLabelNamesTheAssistantsNote() {
        let task = GatewayAgendaMapping.task(gatewayTask(note: note("Use the new template")),
                                             section: .today, zone: zone, now: Date())
        XCTAssertTrue(TodayRows.taskLabel(task).contains("Assistant's note, Use the new template"))
    }

    func testLabelsWithoutNoteAreUnchanged() {
        let event = GatewayAgendaMapping.event(gatewayEvent(note: nil), zone: zone)!
        XCTAssertFalse(TodayRows.eventLabel(event).contains("Assistant"))
        let task = GatewayAgendaMapping.task(gatewayTask(note: nil), section: .today, zone: zone, now: Date())
        XCTAssertFalse(TodayRows.taskLabel(task).contains("Assistant"))
    }

    func testOfflineCopyKeepsTheNotes() throws {
        let cache = ProductivityCache(directory: directory)
        let event = try XCTUnwrap(GatewayAgendaMapping.event(gatewayEvent(note: note("Bring the form")), zone: zone))
        let task = GatewayAgendaMapping.task(gatewayTask(note: note("Use the new template")),
                                             section: .today, zone: zone, now: Date())
        let today = ProdToday(date: Date(), checkedAt: Date(), proposals: [], events: [event], tasks: [task])
        let day = ProdDay(date: Date(), events: [event], due: [task], routines: [])
        let content = ProductivityCacheContent(savedAt: Date(), lastAnswered: Date(), today: today,
                                               upcoming: [day], tasks: [task])
        try cache.save(content, serverId: serverId)

        let loaded = try XCTUnwrap(cache.load(serverId: serverId))
        XCTAssertEqual(loaded.today?.events.first?.assistantNote?.text, "Bring the form")
        XCTAssertEqual(loaded.today?.tasks.first?.assistantNote?.text, "Use the new template")
        XCTAssertEqual(loaded.upcoming.first?.events.first?.assistantNote?.text, "Bring the form")
        XCTAssertEqual(loaded.upcoming.first?.due.first?.assistantNote?.text, "Use the new template")
        XCTAssertEqual(loaded.tasks.first?.assistantNote?.text, "Use the new template")
        XCTAssertEqual(loaded.today?.events.first?.assistantNote?.created,
                       event.assistantNote?.created)
    }

    func testOfflineCopyKeepsTheMissingPreparationNotes() throws {
        let cache = ProductivityCache(directory: directory)
        let missing = ProdAssistantNote(text: "Needs a call time", created: nil)
        let task = ProdTask(id: "t1", title: "Vendor call", flags: [.missingPreparation], missingPreparation: missing)
        let event = ProdEvent(id: "e1", title: "Vendor call", start: Date(), end: Date(), detail: "", missingPreparation: missing)
        let content = ProductivityCacheContent(savedAt: Date(), lastAnswered: Date(),
                                               upcoming: [ProdDay(date: Date(), events: [event], due: [task], routines: [])],
                                               tasks: [task])
        try cache.save(content, serverId: serverId)

        let loaded = try XCTUnwrap(cache.load(serverId: serverId))
        XCTAssertEqual(loaded.tasks.first?.missingPreparation, missing)
        XCTAssertEqual(loaded.upcoming.first?.events.first?.missingPreparation, missing)
    }
}
