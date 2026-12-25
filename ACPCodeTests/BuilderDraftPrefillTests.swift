import XCTest
import ACPClient
@testable import ACPCode

/// The first message of a new agent lands in the composer once, never is sent, and never reaches another session.
@MainActor
final class BuilderDraftPrefillTests: XCTestCase {
    private let server = UUID()

    func testTheTextLandsOnceInAnEmptyDraft() {
        let draft = ComposerDraft()
        var pending: PendingBuilderMessage? = PendingBuilderMessage(text: "Sort my mail", slug: "mail", serverId: server)
        let placed = BuilderDraftPrefill.place(&pending, serverId: server, into: draft)
        XCTAssertEqual(placed?.slug, "mail")
        XCTAssertEqual(draft.text, "Sort my mail")
        XCTAssertNil(pending, "the message is consumed when it lands")
        XCTAssertNil(BuilderDraftPrefill.place(&pending, serverId: server, into: ComposerDraft()))
    }

    func testAFilledDraftIsKeptAsItIs() {
        let draft = ComposerDraft()
        draft.text = "already typing"
        var pending: PendingBuilderMessage? = PendingBuilderMessage(text: "Sort my mail", slug: "mail", serverId: server)
        _ = BuilderDraftPrefill.place(&pending, serverId: server, into: draft)
        XCTAssertEqual(draft.text, "already typing")
    }

    func testAnotherServerDoesNotTakeTheMessage() {
        let draft = ComposerDraft()
        var pending: PendingBuilderMessage? = PendingBuilderMessage(text: "Sort my mail", slug: "mail", serverId: server)
        XCTAssertNil(BuilderDraftPrefill.place(&pending, serverId: UUID(), into: draft))
        XCTAssertEqual(draft.text, "")
        XCTAssertNotNil(pending, "the message waits for its own server")
    }
}
