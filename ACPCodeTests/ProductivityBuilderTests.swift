import Foundation
import XCTest
@testable import ACPCode

/// Builder screens (plan 6.9 to 6.12): the describe, review, rehearsal and files models, tested
/// against `SampleProductivityService`. The gate is `OpenProductivityGate`, so no Face ID runs.
@MainActor
final class ProductivityBuilderTests: XCTestCase {

    private func makeService() -> SampleProductivityService {
        SampleProductivityService(now: Date(timeIntervalSince1970: 1_800_000_000))
    }

    // MARK: 6.9 describe

    func testEmptyOrBlankDescriptionCannotBeDrafted() {
        XCTAssertFalse(RoutineDescriptionRules.canDraft(""))
        XCTAssertFalse(RoutineDescriptionRules.canDraft("   \n  "))
        XCTAssertTrue(RoutineDescriptionRules.canDraft("Every day at 7"))
    }

    func testDescriptionLimitIsFourThousandCharacters() {
        XCTAssertTrue(RoutineDescriptionRules.canDraft(String(repeating: "a", count: 4_000)))
        XCTAssertFalse(RoutineDescriptionRules.canDraft(String(repeating: "a", count: 4_001)))
    }

    func testBlankDraftSendsNothing() async {
        let service = makeService()
        let before = try? await service.routines().count
        let model = RoutineBuilderModel(service: service)
        model.text = "   "
        await model.draft()
        let after = try? await service.routines().count
        XCTAssertEqual(before, after)
        XCTAssertNil(model.draftedRoutineId)
    }

    func testDraftCreatesARoutineAndNamesIt() async throws {
        let service = makeService()
        let before = try await service.routines().count
        let model = RoutineBuilderModel(service: service)
        model.text = "Every weekday at 7, go through new mail and today's calendar."
        await model.draft()
        let routines = try await service.routines()
        XCTAssertEqual(routines.count, before + 1)
        XCTAssertEqual(model.draftedRoutineId, routines.last?.id)
        XCTAssertEqual(model.phase, .idle)
        XCTAssertFalse(routines.last?.isEnabled ?? true, "A draft is never enabled")
    }

    func testTemplatesLoadAndFillTheField() async {
        let model = RoutineBuilderModel(service: makeService())
        await model.loadTemplates()
        XCTAssertEqual(model.templates.count, 3)
        guard let morning = model.templates.first else { return XCTFail("no templates") }
        model.choose(morning)
        XCTAssertTrue(model.text.hasPrefix(morning.name))
        XCTAssertTrue(model.canDraft)
    }

    // MARK: 6.10 review: narrowing only

    func testRoutineRuleCanOnlyBeStricter() {
        XCTAssertEqual(RoutineToolRules.effective(global: .runs, narrowed: .asks), .asks)
        XCTAssertEqual(RoutineToolRules.effective(global: .runs, narrowed: .off), .off)
        XCTAssertEqual(RoutineToolRules.effective(global: .asks, narrowed: .runs), .asks, "a looser routine rule is ignored")
        XCTAssertEqual(RoutineToolRules.effective(global: .off, narrowed: .asks), .off, "Off cannot be widened")
        XCTAssertEqual(RoutineToolRules.effective(global: .runs, narrowed: nil), .runs)
    }

    func testStricterChoicesOffer() {
        XCTAssertEqual(RoutineToolRules.stricterChoices(global: .runs), [.asks, .off])
        XCTAssertEqual(RoutineToolRules.stricterChoices(global: .asks), [.off])
        XCTAssertEqual(RoutineToolRules.stricterChoices(global: .off), [])
    }

    func testReviewRefusesAWideningNarrowing() async {
        let model = RoutineReviewModel(service: makeService(), routineId: "r1", gate: OpenProductivityGate())
        await model.load()
        guard let row = model.toolRows.first(where: { $0.tool.rule == .asks }) else {
            return XCTFail("sample has no Asks tool on r1's servers")
        }
        let widened = await model.narrow(row, to: .runs)
        XCTAssertFalse(widened, "Asks cannot be narrowed to Runs")
        XCTAssertEqual(model.toolRows.first(where: { $0.id == row.id })?.effective, .asks)
        let narrowed = await model.narrow(row, to: .off)
        XCTAssertTrue(narrowed)
        XCTAssertEqual(model.toolRows.first(where: { $0.id == row.id })?.effective, .off)
    }

    func testToolCountIsComputedFromTheRoutinesServers() async {
        let model = RoutineReviewModel(service: makeService(), routineId: "r1", gate: OpenProductivityGate())
        await model.load()
        let expected = model.routineServers.reduce(0) { $0 + $1.tools.count }
        XCTAssertEqual(model.toolCount, expected)
        XCTAssertEqual(model.toolRows.count, expected)
    }

    func testScheduleRejectsBadTimesAndDays() {
        XCTAssertTrue(RoutineScheduleRules.isValidTime("07:00"))
        XCTAssertFalse(RoutineScheduleRules.isValidTime("7:00"))
        XCTAssertFalse(RoutineScheduleRules.isValidTime("24:00"))
        XCTAssertFalse(RoutineScheduleRules.isValidTime("12:60"))
        XCTAssertFalse(RoutineScheduleRules.isValidTime("+7:00"))
        XCTAssertFalse(RoutineScheduleRules.isValid(days: [], times: ["07:00"]))
        XCTAssertFalse(RoutineScheduleRules.isValid(days: [8], times: ["07:00"]))
        XCTAssertFalse(RoutineScheduleRules.isValid(days: [1], times: ["07:00", "07:00"]))
        XCTAssertFalse(RoutineScheduleRules.isValid(days: [1], times: ["06:00", "07:00", "08:00", "09:00", "10:00"]))
        XCTAssertTrue(RoutineScheduleRules.isValid(days: [1, 2, 3, 4, 5], times: ["07:00"]))
    }

    func testScheduleTextUsesWeekdaysWhenItCan() {
        XCTAssertEqual(RoutineScheduleRules.text(days: [1, 2, 3, 4, 5], times: ["07:00"]), "Weekdays at 07:00")
        XCTAssertEqual(RoutineScheduleRules.text(days: Set(1...7), times: ["06:30", "12:00"]), "Every day at 06:30 and 12:00")
    }

    func testNextRunWording() {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        let now = calendar.date(from: DateComponents(year: 2026, month: 12, day: 23, hour: 9))!
        let tomorrow = calendar.date(byAdding: .day, value: 1, to: now)!
        let utc = TimeZone(identifier: "UTC")!
        let suffix = ProdFormat.isPhoneZone(utc) ? "" : ", in \(ProdFormat.zoneName(utc)) time"
        XCTAssertEqual(RoutineScheduleRules.nextRunText(tomorrow, now: now, zone: utc),
                       "Next run tomorrow\(suffix)")
        XCTAssertEqual(RoutineScheduleRules.nextRunText(nil, now: now, zone: utc), "No next run set")
    }

    func testSaveScheduleWritesTheRoutine() async throws {
        let service = makeService()
        let model = RoutineReviewModel(service: service, routineId: "r2", gate: OpenProductivityGate())
        await model.load()
        let refused = await model.saveSchedule(days: [], times: ["07:00"])
        XCTAssertFalse(refused)
        let saved = await model.saveSchedule(days: [1, 2, 3, 4, 5], times: ["08:15", "07:00"])
        XCTAssertTrue(saved)
        let stored = try await service.routine(id: "r2")
        XCTAssertEqual(stored.days, [1, 2, 3, 4, 5])
        XCTAssertEqual(stored.times, ["07:00", "08:15"])
        XCTAssertEqual(stored.scheduleText, "Weekdays at 07:00 and 08:15")
    }

    func testLimitsOutsideTheBoundsAreRefused() async {
        let model = RoutineReviewModel(service: makeService(), routineId: "r1", gate: OpenProductivityGate())
        await model.load()
        let refused = await model.saveLimits(expiryHours: 0, runMinutes: 10, maxActions: 15)
        XCTAssertFalse(refused)
        let accepted = await model.saveLimits(expiryHours: 12, runMinutes: 10, maxActions: 15)
        XCTAssertTrue(accepted)
    }

    // MARK: 6.11 rehearsal

    func testRehearsalChangesNothingAndShowsTheSummary() async throws {
        let service = makeService()
        let model = RehearsalModel(service: service, routineId: "r3")
        await model.run()
        XCTAssertEqual(model.phase, .done)
        XCTAssertNotNil(model.result)
        XCTAssertFalse(model.wouldAskNothing)
        XCTAssertTrue(model.stopped.isEmpty, "The Stopped list is usually empty")
        let stored = try await service.routine(id: "r3")
        XCTAssertFalse(stored.isEnabled, "Rehearsal does not turn the routine on")
    }

    func testTurnOnNeedsTheGate() async throws {
        let service = makeService()
        let model = RehearsalModel(service: service, routineId: "r3")
        await model.run()
        await model.turnOn(gate: OpenProductivityGate(result: false))
        let refused = try await service.routine(id: "r3")
        XCTAssertFalse(refused.isEnabled, "No gate, no turn on")

        await model.turnOn(gate: OpenProductivityGate(result: true))
        let on = try await service.routine(id: "r3")
        XCTAssertTrue(on.isEnabled)
        XCTAssertTrue(model.isOn)
    }

    func testTurnOnRefusesAVersionThatWasNotRehearsedHere() async throws {
        let service = makeService()
        let model = RehearsalModel(service: service, routineId: "r3")
        await model.run()
        let current = try await service.files(routineId: "r3").versions.first(where: \.isCurrent)!.number
        _ = try await service.saveFiles(routineId: "r3", currentVersion: current, agent: "changed", skill: "changed")
        let routine = try await service.routine(id: "r3")
        // Rehearsed again elsewhere: the service would now allow it, but this screen shows the old result.
        _ = try await service.rehearse(routineId: "r3")
        await model.turnOn(gate: OpenProductivityGate())
        let stored = try await service.routine(id: "r3")
        XCTAssertEqual(stored.version, routine.version)
        XCTAssertFalse(stored.isEnabled)
        XCTAssertNil(model.result)
    }

    func testRehearsalIsKeptUntilTheVersionChanges() async throws {
        let service = makeService()
        let model = RehearsalModel(service: service, routineId: "r3")
        await model.run()
        var routine = try await service.routine(id: "r3")
        routine.rehearsedVersion = nil
        _ = try await service.saveRoutine(routine)
        await model.run()
        let kept = try await service.routine(id: "r3")
        XCTAssertNil(kept.rehearsedVersion, "Coming back did not rehearse again")

        routine.version += 1
        _ = try await service.saveRoutine(routine)
        await model.run()
        let again = try await service.routine(id: "r3")
        XCTAssertEqual(again.rehearsedVersion, routine.version, "A new version is rehearsed")
    }

    func testNarrowingIsSavedOnTheRoutine() async throws {
        let service = makeService()
        let model = RoutineReviewModel(service: service, routineId: "r1", gate: OpenProductivityGate())
        await model.load()
        guard let row = model.toolRows.first(where: { $0.tool.rule == .asks }) else {
            return XCTFail("sample has no Asks tool")
        }
        let saved = await model.narrow(row, to: .off)
        XCTAssertTrue(saved)
        let stored = try await service.routine(id: "r1")
        XCTAssertEqual(stored.narrow[row.id], .off)
        XCTAssertTrue(model.rows(.off).contains { $0.id == row.id })
    }

    func testRoutineChangesNeedTheGate() async throws {
        let service = makeService()
        let model = RoutineReviewModel(service: service, routineId: "r1", gate: OpenProductivityGate(result: false))
        await model.load()
        let before = try await service.routine(id: "r1")
        let row = try XCTUnwrap(model.toolRows.first { $0.tool.rule == .asks })
        let narrowed = await model.narrow(row, to: .off)
        let limits = await model.saveLimits(expiryHours: 6, runMinutes: 10, maxActions: 15)
        let schedule = await model.saveSchedule(days: [1], times: ["05:00"])
        XCTAssertFalse(narrowed)
        XCTAssertFalse(limits)
        XCTAssertFalse(schedule)
        let after = try await service.routine(id: "r1")
        XCTAssertEqual(after, before)
    }

    func testSavingALimitDoesNotTurnAPausedRoutineBackOn() async throws {
        let service = makeService()
        let model = RoutineReviewModel(service: service, routineId: "r1", gate: OpenProductivityGate())
        await model.load()
        _ = try await service.setRoutineEnabled(id: "r1", enabled: false)
        let saved = await model.saveLimits(expiryHours: 6, runMinutes: 10, maxActions: 15)
        XCTAssertTrue(saved)
        let stored = try await service.routine(id: "r1")
        XCTAssertFalse(stored.isEnabled)
        XCTAssertEqual(stored.expiryHours, 6)
    }

    func testSaveFromAnOlderVersionIsRefused() async throws {
        let service = makeService()
        let model = RoutineFilesModel(service: service, routineId: "r1")
        await model.load()
        let base = try XCTUnwrap(model.current)
        _ = try await service.saveFiles(routineId: "r1", currentVersion: base.number, agent: "elsewhere", skill: "elsewhere")
        await model.load()
        let saved = await model.save(kind: .agent, newText: "mine", base: base, gate: OpenProductivityGate())
        XCTAssertFalse(saved)
        XCTAssertEqual(model.message, ProductivityError.staleVersion.message)
        XCTAssertEqual(model.current?.agent, "elsewhere")
    }

    func testATemplateKeepsTypedText() async {
        let model = RoutineBuilderModel(service: makeService())
        await model.loadTemplates()
        model.text = "My own words"
        model.choose(model.templates[0])
        XCTAssertTrue(model.text.hasPrefix("My own words\n"))
    }

    func testASecondTapWhileDraftingStartsNoSecondDraft() async throws {
        let service = makeService()
        let before = try await service.routines().count
        let model = RoutineBuilderModel(service: service)
        model.text = "Every day"
        model.startDraft()
        XCTAssertFalse(model.canDraft)
        model.startDraft()
        for _ in 0..<200 where model.draftedRoutineId == nil {
            try await Task.sleep(nanoseconds: 5_000_000)
        }
        let after = try await service.routines().count
        XCTAssertEqual(after, before + 1)
    }

    func testProposalKeyArgumentIsOneLine() {
        let proposal = ProdProposal(
            id: "x", kind: "email", title: "Long", summary: "", toolName: "send_message", verb: .sendReply,
            arguments: [.init(key: "Body", value: String(repeating: "word\n", count: 30))],
            argsHash: "h", whatRuns: "", expires: Date()
        )
        let line = RehearsalModel.keyArgument(proposal)
        XCTAssertFalse(line.contains("\n"))
        XCTAssertTrue(line.hasPrefix("send_message Body="))
        XCTAssertTrue(line.hasSuffix("…"))
    }

    // MARK: 6.12 files

    func testLineDiffMarksChangedLines() throws {
        let lines = try XCTUnwrap(RoutineLineDiff.diff(old: "a\nb\nc", new: "a\nx\nc"))
        XCTAssertTrue(lines.contains(RoutineLineDiff.Line(kind: .removed, text: "b")))
        XCTAssertTrue(lines.contains(RoutineLineDiff.Line(kind: .added, text: "x")))
        XCTAssertEqual(lines.filter { $0.kind == RoutineLineDiff.Kind.same }.map { $0.text }, ["a", "c"])
    }

    func testLineDiffOfIdenticalTextIsAllSame() throws {
        let lines = try XCTUnwrap(RoutineLineDiff.diff(old: "one\ntwo", new: "one\ntwo"))
        XCTAssertTrue(lines.allSatisfy { $0.kind == RoutineLineDiff.Kind.same })
    }

    func testLineDiffRefusesVeryLongFiles() {
        let long = Array(repeating: "x", count: RoutineLineDiff.maxLines + 1).joined(separator: "\n")
        XCTAssertNil(RoutineLineDiff.diff(old: long, new: "short"))
    }

    func testFileOver64KiBIsNotSaved() async throws {
        let service = makeService()
        let model = RoutineFilesModel(service: service, routineId: "r1")
        await model.load()
        let before = try await service.files(routineId: "r1").versions.first(where: \.isCurrent)?.number
        let saved = await model.save(kind: .agent, newText: String(repeating: "a", count: RoutineFileRules.maxBytes + 1),
                                     gate: OpenProductivityGate())
        XCTAssertFalse(saved)
        let after = try await service.files(routineId: "r1").versions.first(where: \.isCurrent)?.number
        XCTAssertEqual(before, after)
    }

    func testFileSaveNeedsTheGate() async throws {
        let service = makeService()
        let model = RoutineFilesModel(service: service, routineId: "r1")
        await model.load()
        let before = try await service.files(routineId: "r1").versions.first(where: \.isCurrent)?.number
        let refused = await model.save(kind: .skill, newText: "name: edited", gate: OpenProductivityGate(result: false))
        XCTAssertFalse(refused)
        let after = try await service.files(routineId: "r1").versions.first(where: \.isCurrent)?.number
        XCTAssertEqual(before, after, "No gate, no new version")
    }

    func testSavingAFilePausesTheRoutine() async throws {
        let service = makeService()
        let model = RoutineFilesModel(service: service, routineId: "r1")
        await model.load()
        let saved = await model.save(kind: .agent, newText: "Read new mail.", gate: OpenProductivityGate())
        XCTAssertTrue(saved)
        let routine = try await service.routine(id: "r1")
        XCTAssertFalse(routine.isEnabled)
        XCTAssertEqual(routine.pausedReason, "Paused until rehearsed")
        XCTAssertEqual(model.versions.first?.agent, "Read new mail.")
    }
}
