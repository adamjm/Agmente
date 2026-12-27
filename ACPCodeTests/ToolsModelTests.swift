import Foundation
import Testing
import ACPClient
@testable import ACPCode

/// Tests for the merged Tools screens (simplify 4.2): the Allow question, the plain description, search, the save
/// gate, and the copy the project screen and Settings show.
@MainActor
struct ToolsModelTests {
    /// Runs `during` while the Face ID sheet would be up, then says yes.
    private final class Interrupting: ProductivityGate {
        var during: (@MainActor () async -> Void)?
        func confirm(reason: String) async -> Bool {
            await during?()
            return true
        }
    }

    private func mailModel(_ service: ToolsTestService, gate: any ProductivityGate = OpenProductivityGate()) async -> ToolServerModel {
        let model = ToolServerModel(service: service, gate: gate, serverId: "mail")
        await model.load()
        return model
    }

    private func tool(_ model: ToolServerModel, _ name: String) -> ProdTool? {
        model.tools.first { $0.name == name }
    }

    /// Gives one Mail tool a new definition, as a server update would.
    private func redefine(_ name: String, hash: String) -> (ProdServer) -> ProdServer {
        { server in
            var copy = server
            copy.tools = server.tools.map { tool in
                guard server.id == "mail", tool.name == name else { return tool }
                var changed = tool
                changed.schemaHash = hash
                return changed
            }
            return copy
        }
    }

    // MARK: The switch for new sessions

    @Test func theSwitchForNewSessionsAsksTheGatewayOnlyForTheSwitch() async {
        let service = ToolsTestService()
        let model = ToolsModel(service: service)
        await model.load()
        #expect(model.isOnForNewSessions("notes") == false)
        await model.setOnForNewSessions(true, serverId: "notes")
        #expect(service.defaultCalls.map(\.serverId) == ["notes"])
        #expect(service.defaultCalls.map(\.enabled) == [true])
        #expect(model.isOnForNewSessions("notes") == true)
        #expect(service.savedCalls.isEmpty)
    }

    @Test func aSwitchTheGatewayRefusesGoesBackAndSaysWhy() async {
        let service = ToolsTestService()
        service.defaultError = .refused("That MCP server is no longer on the gateway.")
        let model = ToolsModel(service: service)
        await model.load()
        await model.setOnForNewSessions(true, serverId: "notes")
        #expect(model.isOnForNewSessions("notes") == false)
        #expect(model.switchFailures["notes"] == "That MCP server is no longer on the gateway.")
    }

    // MARK: Choices while the gateway changes

    @Test func aReloadKeepsAnUnsavedChoiceForAnUnchangedTool() async {
        let service = ToolsTestService()
        let model = await mailModel(service)
        model.choose(.off, for: "search_messages")
        await model.load()
        #expect(tool(model, "search_messages")?.rule == .off)
        #expect(model.isEdited("search_messages"))
        #expect(model.errorMessage == nil)
    }

    @Test func aChoiceMadeWhileAReloadIsOnItsWayIsKept() async {
        let service = ToolsTestService()
        let model = await mailModel(service)
        service.beforeServersReturn = { model.choose(.off, for: "search_messages") }
        await model.productivityChanged([.rules])
        #expect(tool(model, "search_messages")?.rule == .off, "the late answer must not overwrite the choice")
        #expect(!model.isLoading)
    }

    @Test func aReloadDropsAnUnsavedAllowWhenTheDefinitionChanged() async {
        let service = ToolsTestService()
        let model = await mailModel(service)
        model.answerAllow(.reads, for: "create_draft", shownHash: "")
        #expect(tool(model, "create_draft")?.rule == .runs)
        service.change = redefine("create_draft", hash: "new")
        await model.load()
        #expect(tool(model, "create_draft")?.rule == .asks, "the Allow was for another definition")
        #expect(tool(model, "create_draft")?.allowReason == nil)
        #expect(!model.canSave)
        #expect(model.errorMessage == ToolServerModel.droppedMessage(["Save a draft"]))
    }

    @Test func anAllowAnsweredForAnOlderDefinitionIsNotTaken() async {
        let service = ToolsTestService()
        let model = await mailModel(service)
        let asked = tool(model, "create_draft")?.schemaHash ?? "?"
        service.change = redefine("create_draft", hash: "new")
        await model.load() // the tool changes while the question is on screen
        model.answerAllow(.reads, for: "create_draft", shownHash: asked)
        #expect(tool(model, "create_draft")?.rule == .asks)
        #expect(!model.canSave)
        #expect(model.errorMessage == ToolServerModel.droppedMessage(["Save a draft"]))
    }

    @Test func whatIsSavedIsWhatWasOnScreenWhenFaceIDWasAsked() async {
        let service = ToolsTestService()
        let gate = Interrupting()
        let model = await mailModel(service, gate: gate)
        model.choose(.off, for: "search_messages")
        gate.during = { [redefine] in
            // The definition changes and the screen reads again behind the Face ID sheet.
            service.change = redefine("search_messages", "new")
            await model.load()
            model.choose(.off, for: "list_folders") // a tap behind the sheet is not part of this save
        }
        _ = await model.save()
        let sent = service.savedCalls.first?.tools ?? []
        #expect(sent.first { $0.name == "search_messages" }?.schemaHash == "", "the hash the owner saw, so the gateway can refuse it")
        #expect(sent.first { $0.name == "search_messages" }?.rule == .off)
        #expect(sent.first { $0.name == "list_folders" }?.rule == .runs)
    }

    @Test func aStaleSaveReadsAgainAndKeepsItsMessage() async {
        for error in [ProductivityError.staleVersion, .changed] {
            let service = ToolsTestService()
            service.saveError = error
            let model = await mailModel(service)
            model.choose(.off, for: "search_messages")
            var reads = 0
            service.beforeServersReturn = { reads += 1 }
            let saved = await model.save()
            #expect(!saved)
            #expect(reads == 1, "\(error)")
            #expect(model.errorMessage == ToolServerModel.staleMessage, "\(error)")
        }
    }

    @Test func aRulesNoticeReachesTheOpenServer() async {
        let service = ToolsTestService()
        let model = await mailModel(service)
        #expect(model.changeServerId == nil)
        #expect(model.watchedChanges == [.rules])
        #expect(model.reloadsWhileHeld, "its own screen holds the hub, and it guards its own edits")
        service.change = redefine("create_draft", hash: "new")
        await model.productivityChanged([.rules])
        #expect(tool(model, "create_draft")?.schemaHash == "new")
    }

    // MARK: Text a server wrote

    @Test func aToolTitleIsOneShortLineWithNothingHidden() {
        let title = ToolText.line("Read\nmail\u{202E}gpj.exe " + String(repeating: "x", count: 10_000))
        #expect(!title.contains("\n"))
        #expect(!title.contains("\u{202E}"))
        #expect(title.contains("⟨U+202E⟩"))
        #expect(title.count <= ToolText.lineLimit + 1)
    }

    @Test func aDescriptionHidesNothingAndDoesNotGrowByBlankLines() {
        let text = ToolText.block("a" + String(repeating: "\n", count: 500) + "b\u{202E}[x](https://example.com)")
        #expect(text == "a\n\nb⟨U+202E⟩[x](https://example.com)")
        let lines = ToolDescriptionText.shortened((0..<40).map(String.init).joined(separator: "\n"))
        #expect(lines.isCut)
        #expect(lines.text.split(separator: "\n").count <= ToolDescriptionText.lineLimit)
    }

    private struct Refuse: ProductivityGate {
        func confirm(reason: String) async -> Bool { false }
    }

    @Test func theThreeAllowAnswersGiveTheirChoices() {
        let reads = ToolAllowQuestion.choice(for: .reads)
        #expect(reads.rule == .runs && reads.reason == .reads)
        let undoable = ToolAllowQuestion.choice(for: .undoable)
        #expect(undoable.rule == .runs && undoable.reason == .undoable)
        let neither = ToolAllowQuestion.choice(for: .neither)
        #expect(neither.rule == .asks && neither.reason == nil, "Neither keeps the tool on Ask with no reason")
        #expect(ToolAllowQuestion.question == "Does this tool only read, or can what it does be undone?")
    }

    @Test func aLongDescriptionIsCutAtAWordAndSaysSo() {
        let long = String(repeating: "word ", count: 80)
        let cut = ToolDescriptionText.shortened(long)
        #expect(cut.isCut)
        #expect(cut.text.hasSuffix("…"))
        #expect(cut.text.count <= ToolDescriptionText.limit + 1)
        #expect(!cut.text.dropLast().hasSuffix("wor"), "a word is not cut in half")
        let short = ToolDescriptionText.shortened("Lists the folders.")
        #expect(!short.isCut)
        #expect(short.text == "Lists the folders.")
    }

    @Test func searchAppearsOnlyAboveTenTools() {
        #expect(!ToolsSearch.shows(toolCount: 10))
        #expect(ToolsSearch.shows(toolCount: 11))
    }

    @Test func searchMatchesTitleNameAndDescription() {
        let tool = ProdTool(name: "search_messages", title: "Search mail", rule: .runs, definition: "Finds messages by sender")
        #expect(ToolsSearch.matches(tool, query: "  SEARCH "))
        #expect(ToolsSearch.matches(tool, query: "sender"))
        #expect(!ToolsSearch.matches(tool, query: "calendar"))
        #expect(ToolsSearch.matches(tool, query: ""))
    }

    @Test func aToolThatSendsOrDeletesCannotBeAllowed() async {
        let service = ToolsTestService()
        let model = ToolServerModel(service: service, gate: OpenProductivityGate(), serverId: "mail")
        await model.load()
        #expect(tool(model, "send_message")?.canAllow == false)
        model.answerAllow(.reads, for: "send_message", shownHash: "")
        #expect(model.tools.first { $0.name == "send_message" }?.rule == .asks, "Allow falls back to Ask")
    }

    @Test func aToolThatReadsCanBeAllowedWithItsReason() async {
        let service = ToolsTestService()
        let model = ToolServerModel(service: service, gate: OpenProductivityGate(), serverId: "mail")
        await model.load()
        model.choose(.off, for: "search_messages")
        model.answerAllow(.undoable, for: "search_messages", shownHash: "")
        let tool = model.tools.first { $0.name == "search_messages" }
        #expect(tool?.rule == .runs)
        #expect(tool?.allowReason == .undoable)
    }

    @Test func savingSendsOnlyTheRevisionTheOwnerRead() async {
        let service = ToolsTestService()
        let model = ToolServerModel(service: service, gate: OpenProductivityGate(), serverId: "mail")
        await model.load()
        model.choose(.off, for: "search_messages")
        #expect(model.canSave)
        let saved = await model.save()
        #expect(saved)
        #expect(service.savedCalls.count == 1)
        #expect(service.savedCalls.first?.tools.first { $0.name == "search_messages" }?.rule == .off)
        #expect(model.canSave == false, "nothing is left to save after a save")
    }

    @Test func noFaceIDMeansNothingIsSaved() async {
        let service = ToolsTestService()
        let model = ToolServerModel(service: service, gate: Refuse(), serverId: "mail")
        await model.load()
        model.choose(.off, for: "search_messages")
        let saved = await model.save()
        #expect(!saved)
        #expect(service.savedCalls.isEmpty)
        #expect(model.canSave, "the edit stays on screen")
    }

    @Test func anOlderGatewayIsNotAskedForChoices() {
        #expect(MCPEntryPoint.supportsToolChoice(nil) == false)
    }

    @Test func theProjectSaysItsOwnServersAreStartedByBob() {
        #expect(ProjectDetailCopy.ownMcp == "This project has its own MCP servers. Bob starts them itself.")
    }
}
