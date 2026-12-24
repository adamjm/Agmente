import Foundation
import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// Routines on the live gateway (plan 14.4 to 14.7): what reaches the gateway, and what the screens get back.
/// Uses the fake caller from GatewayProductivityServiceTests.swift.
@MainActor
final class GatewayRoutinesServiceTests: XCTestCase {
    private let hexA = "0123456789abcdef0123456789abcdef"

    private final class Counter { var n = 0 }

    private func makeService(_ caller: FakeWorkspaceCaller, isCurrent: @escaping () -> Bool = { true }) -> GatewayProductivityService {
        let service = GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: isCurrent, startSession: { _ in "s" })
        service.runPollNanoseconds = 1_000_000
        return service
    }

    private func routineValue(
        id: String = "a1b2c3d4e5f6",
        name: String = "Morning brief",
        enabled: Bool = false,
        pausedReason: String? = nil,
        nextRun: String? = nil,
        currentVersion: Int = 2,
        rehearsedVersion: Int = 0,
        lastRuns: [ACP.Value] = [],
        problem: String? = nil,
        narrow: [String: ACP.Value] = [:],
        timezone: String = "Europe/London"
    ) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "id": .string(id),
            "name": .string(name),
            "enabled": .bool(enabled),
            "schedule": .object([
                "days": .array([.int(1), .int(2), .int(3), .int(4), .int(5)]),
                "times": .array([.string("07:00")]),
            ]),
            "timezone": .string(timezone),
            "currentVersion": .int(currentVersion),
            "rehearsedVersion": .int(rehearsedVersion),
            "rehearsed": .bool(rehearsedVersion > 0 && rehearsedVersion == currentVersion),
            "serverIds": .array([.string(hexA)]),
            "narrow": .object(narrow),
            "limits": .object(["expiryHours": .int(12), "runMinutes": .int(10), "maxActions": .int(15)]),
            "created": .string("2026-12-01T00:00:00Z"),
            "updated": .string("2026-12-01T00:00:00Z"),
            "lastRuns": .array(lastRuns),
        ]
        if let pausedReason { row["pausedReason"] = .string(pausedReason) }
        if let nextRun { row["nextRun"] = .string(nextRun) }
        if let problem { row["problem"] = .string(problem) }
        return .object(row)
    }

    private func runValue(id: String = "run000000001", state: String, errorCode: String? = nil, proposals: [ACP.Value] = [], stopped: Bool = false) -> ACP.Value {
        var run: [String: ACP.Value] = [
            "id": .string(id), "state": .string(state), "trigger": .string("rehearsal"),
            "started": .string("2026-12-23T07:00:00Z"),
        ]
        if let errorCode { run["errorCode"] = .string(errorCode) }
        return .object(["run": .object(run), "proposals": .array(proposals), "stopped": .bool(stopped)])
    }

    private func rehearsalProposal(id: String = "p1") -> ACP.Value {
        .object([
            "id": .string(id), "state": .string("pending"), "runId": .string("run000000001"),
            "routineId": .string("a1b2c3d4e5f6"), "sessionId": .string("s1"), "serverId": .string(hexA),
            "tool": .string("send_message"), "revision": .int(1), "argsHash": .string("h1"),
            "summary": .string("Would reply"), "rehearsal": .bool(true),
            "created": .string("2026-12-23T07:00:00Z"), "expires": .string("2099-01-01T00:00:00Z"),
            "args": .object(["to": .string("priya@example.com")]),
        ])
    }

    private func routineDetail(versions: [ACP.Value]) -> ACP.Value {
        .object([
            "routine": routineValue(currentVersion: 2),
            "files": .object(["agent": .string("agent two"), "skill": .string("skill two")]),
            "versions": .array(versions),
            "weekRuns": .object(["done": .int(3), "failed": .int(1)]),
        ])
    }

    private func assertRefused(_ check: (ProductivityError?) -> Bool, _ body: () async throws -> Void,
                               file: StaticString = #filePath, line: UInt = #line) async {
        do {
            try await body()
            XCTFail("expected the call to fail", file: file, line: line)
        } catch {
            XCTAssertTrue(check(error as? ProductivityError), "unexpected error \(error)", file: file, line: line)
        }
    }

    // MARK: Reading

    func testListShowsOnlyWhatTheGatewaySent() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/list") { _ in .object(["routines": .array([self.routineValue(enabled: false, pausedReason: "owner")])]) }
        let list = try await makeService(caller).routines()
        let routine = try XCTUnwrap(list.first)
        XCTAssertEqual(routine.scheduleText, "Weekdays at 07:00")
        XCTAssertEqual(routine.days, [1, 2, 3, 4, 5])
        XCTAssertFalse(routine.isEnabled)
        XCTAssertEqual(routine.pausedReason, "Off. You turned it off.")
        XCTAssertNil(routine.nextRun, "a routine that is off has no next run")
        XCTAssertEqual(routine.modelText, "", "the gateway sends no model name, so none is shown")
        XCTAssertNil(routine.rehearsedVersion)
        XCTAssertEqual(routine.version, 2)
        XCTAssertNil(routine.signInHelp)
    }

    func testAnOnRoutineShowsTheGatewaysNextRunAndRehearsal() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/list") { _ in
            .object(["routines": .array([self.routineValue(enabled: true, nextRun: "2026-12-24T07:00:00Z", rehearsedVersion: 2)])])
        }
        let listed = try await makeService(caller).routines()
        let routine = try XCTUnwrap(listed.first)
        XCTAssertNotNil(routine.nextRun)
        XCTAssertNil(routine.pausedReason)
        XCTAssertEqual(routine.rehearsedVersion, 2)
    }

    func testTheRoutineCarriesTheGatewaysZone() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/list") { _ in
            .object(["routines": .array([self.routineValue(timezone: "Pacific/Auckland"),
                                         self.routineValue(id: "b1b2c3d4e5f6", timezone: "Not/AZone")])])
        }
        let listed = try await makeService(caller).routines()
        XCTAssertEqual(listed.first?.timeZone.identifier, "Pacific/Auckland")
        XCTAssertEqual(listed.last?.timeZone, ProdFormat.timeZone, "an unknown name falls back to the gateway zone")
    }

    func testAnUnknownRunStateIsNeverShownAsDone() async throws {
        let caller = FakeWorkspaceCaller()
        let runs: [ACP.Value] = [
            .object(["id": .string("r1"), "state": .string("weird")]),
            .object(["id": .string("r2"), "state": .string("done")]),
            .object(["id": .string("r3"), "state": .string("skipped")]),
        ]
        caller.on("_acpcode/routines/list") { _ in .object(["routines": .array([self.routineValue(lastRuns: runs)])]) }
        let listed = try await makeService(caller).routines()
        let routine = try XCTUnwrap(listed.first)
        XCTAssertEqual(routine.lastRuns, [.done])
    }

    func testTemplatesKeepTheGatewaysIds() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/templates") { _ in
            .object(["templates": .array([.object(["id": .string("morning-brief"), "name": .string("Morning brief"), "detail": .string("Mail first")])])])
        }
        let templates = try await makeService(caller).templates()
        XCTAssertEqual(templates, [ProdTemplate(id: "morning-brief", name: "Morning brief", detail: "Mail first")])
    }

    // MARK: Changing

    func testASaveSendsTheVersionItReadAndNoTextFields() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/get") { _ in self.routineDetail(versions: []) }
        caller.on("_acpcode/routines/save") { _ in .object(["routine": self.routineValue(currentVersion: 2)]) }
        let service = makeService(caller)
        var routine = try await service.routine(id: "a1b2c3d4e5f6")
        routine.times = ["08:00"]
        routine.days = [1]
        _ = try await service.saveRoutine(routine)

        let sent = try XCTUnwrap(caller.params(of: "_acpcode/routines/save").first ?? nil).objectValue
        XCTAssertEqual(sent?["id"]?.stringValue, "a1b2c3d4e5f6")
        XCTAssertEqual(sent?["currentVersion"]?.intValue, 2)
        XCTAssertEqual(sent?["schedule"]?.objectValue?["times"]?.arrayValue?.first?.stringValue, "08:00")
        XCTAssertEqual(sent?["limits"]?.objectValue?["runMinutes"]?.intValue, 10, "limits the screen did not edit are sent as read")
        XCTAssertNil(sent?["timezone"], "no zone is sent, so the gateway keeps the routine's own")
        XCTAssertNil(sent?["agent"], "the agent text is not sent, so the gateway keeps it")
        XCTAssertNil(sent?["skill"], "the skill text is not sent, so the gateway keeps it")
    }

    func testAStaleVersionIsReportedAsStale() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/get") { _ in self.routineDetail(versions: []) }
        caller.on("_acpcode/routines/save") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "changed", reason: "stale_version")
        }
        let service = makeService(caller)
        let routine = try await service.routine(id: "a1b2c3d4e5f6")
        await assertRefused({ $0 == .staleVersion }) { _ = try await service.saveRoutine(routine) }
    }

    func testTurningOnAnUnrehearsedRoutineIsRefusedByTheGateway() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/setEnabled") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "not rehearsed", reason: "not_rehearsed")
        }
        await assertRefused({ $0 == .notRehearsed }) {
            _ = try await makeService(caller).setRoutineEnabled(id: "a1b2c3d4e5f6", enabled: true)
        }
    }

    func testAChangeFromAnotherConnectionSendsNothing() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/delete") { _ in .object([:]) }
        caller.on("_acpcode/routines/setEnabled") { _ in .object(["routine": self.routineValue()]) }
        let service = makeService(caller, isCurrent: { false })
        await assertRefused({ if case .refused = $0 { return true } else { return false } }) {
            try await service.deleteRoutine(id: "a1b2c3d4e5f6")
        }
        await assertRefused({ if case .refused = $0 { return true } else { return false } }) {
            _ = try await service.setRoutineEnabled(id: "a1b2c3d4e5f6", enabled: true)
        }
        XCTAssertTrue(caller.params(of: "_acpcode/routines/delete").isEmpty)
        XCTAssertTrue(caller.params(of: "_acpcode/routines/setEnabled").isEmpty)
    }

    func testDeleteSendsTheRoutineId() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/delete") { _ in .object([:]) }
        try await makeService(caller).deleteRoutine(id: "a1b2c3d4e5f6")
        XCTAssertEqual(caller.params(of: "_acpcode/routines/delete").first??.objectValue?["id"]?.stringValue, "a1b2c3d4e5f6")
    }

    // MARK: Drafting

    func testADescriptionIsSentAsTextAndATemplateAsItsId() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/draft") { _ in .object(["routine": self.routineValue()]) }
        let service = makeService(caller)
        _ = try await service.draftRoutine(description: "Check mail at seven")
        _ = try await service.draftRoutine(template: "weekly-plan")
        let drafts = caller.params(of: "_acpcode/routines/draft")
        XCTAssertEqual(drafts.count, 2)
        XCTAssertEqual(drafts[0]?.objectValue?["description"]?.stringValue, "Check mail at seven")
        XCTAssertNil(drafts[0]?.objectValue?["templateId"])
        XCTAssertEqual(drafts[1]?.objectValue?["templateId"]?.stringValue, "weekly-plan")
        XCTAssertNil(drafts[1]?.objectValue?["description"])
    }

    // MARK: Rehearsal and runs

    func testARehearsalWaitsForItsRunAndNothingFromItCanBeApproved() async throws {
        let caller = FakeWorkspaceCaller()
        let reads = Counter()
        caller.on("_acpcode/routines/rehearse") { _ in .object(["runId": .string("run000000001")]) }
        caller.on("_acpcode/routines/run") { _ in
            reads.n += 1
            if reads.n == 1 { return self.runValue(state: "running") }
            return self.runValue(state: "done", proposals: [self.rehearsalProposal()])
        }
        let rehearsal = try await makeService(caller).rehearse(routineId: "a1b2c3d4e5f6")
        XCTAssertEqual(reads.n, 2)
        XCTAssertEqual(rehearsal.summary, "Nothing was changed. The rehearsal finished.")
        let proposal = try XCTUnwrap(rehearsal.wouldAsk.first)
        XCTAssertNotNil(proposal.blockReason, "a rehearsal proposal cannot be approved")
        XCTAssertEqual(rehearsal.stopped, [])
        XCTAssertFalse(caller.methods.contains("_acpcode/proposals/approve"))
    }

    func testAFailedRehearsalSaysNothingWasChanged() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/rehearse") { _ in .object(["runId": .string("run000000001")]) }
        caller.on("_acpcode/routines/run") { _ in self.runValue(state: "failed", errorCode: "session_refused") }
        await assertRefused({ error in
            guard case .refused(let text) = error else { return false }
            return text.contains("did not finish") && text.contains("Nothing was changed")
        }) {
            _ = try await makeService(caller).rehearse(routineId: "a1b2c3d4e5f6")
        }
    }

    func testARehearsalThatStoppedAtItsTimeLimitSaysSo() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/rehearse") { _ in .object(["runId": .string("run000000001")]) }
        caller.on("_acpcode/routines/run") { _ in self.runValue(state: "done", stopped: true) }
        let rehearsal = try await makeService(caller).rehearse(routineId: "a1b2c3d4e5f6")
        XCTAssertEqual(rehearsal.stopped, ["The run stopped at its time limit."])
    }

    func testRunNowCountsTheActionsWaitingForApproval() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/runNow") { _ in .object(["runId": .string("run000000001")]) }
        caller.on("_acpcode/routines/run") { _ in
            self.runValue(state: "done", proposals: [self.rehearsalProposal(id: "p1"), self.rehearsalProposal(id: "p2")])
        }
        let outcome = try await makeService(caller).runNow(routineId: "a1b2c3d4e5f6")
        XCTAssertTrue(outcome.succeeded)
        XCTAssertEqual(outcome.message, "The run finished. 2 actions wait for your approval in Approvals.")
    }

    func testAFailedRunNowIsSaidPlainly() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/runNow") { _ in .object(["runId": .string("run000000001")]) }
        caller.on("_acpcode/routines/run") { _ in self.runValue(state: "failed", errorCode: "time_limit") }
        let outcome = try await makeService(caller).runNow(routineId: "a1b2c3d4e5f6")
        XCTAssertFalse(outcome.succeeded)
        XCTAssertEqual(outcome.message, "The run did not finish. The run hit its time limit.")
    }

    // MARK: Files

    func testFilesReadEachOlderVersionAndMarkTheCurrentOne() async throws {
        let caller = FakeWorkspaceCaller()
        let versions: [ACP.Value] = [
            .object(["version": .int(1), "note": .string(""), "created": .string("2026-12-01T00:00:00Z")]),
            .object(["version": .int(2), "note": .string("edited"), "created": .string("2026-12-02T00:00:00Z")]),
        ]
        caller.on("_acpcode/routines/get") { params in
            if params?.objectValue?["version"]?.intValue == 1 {
                return .object(["routine": self.routineValue(currentVersion: 2), "files": .object(["agent": .string("agent one"), "skill": .string("skill one")]), "versions": .array([]), "weekRuns": .object([:])])
            }
            return self.routineDetail(versions: versions)
        }
        let files = try await makeService(caller).files(routineId: "a1b2c3d4e5f6")
        XCTAssertEqual(files.versions.map(\.number), [2, 1], "newest first")
        XCTAssertEqual(files.versions.map(\.isCurrent), [true, false])
        XCTAssertEqual(files.versions[0].agent, "agent two")
        XCTAssertEqual(files.versions[1].agent, "agent one")
        XCTAssertEqual(files.versions[1].skill, "skill one")
    }

    func testSavingFilesSendsOnlyTheTwoTextsAndTheVersionRead() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/routines/get") { _ in self.routineDetail(versions: []) }
        caller.on("_acpcode/routines/save") { _ in .object(["routine": self.routineValue(currentVersion: 3)]) }
        _ = try await makeService(caller).saveFiles(routineId: "a1b2c3d4e5f6", currentVersion: 2, agent: "X", skill: "Y")
        let sent = caller.params(of: "_acpcode/routines/save").first??.objectValue
        XCTAssertEqual(sent?["currentVersion"]?.intValue, 2)
        XCTAssertEqual(sent?["agent"]?.stringValue, "X")
        XCTAssertEqual(sent?["skill"]?.stringValue, "Y")
        XCTAssertNil(sent?["schedule"])
        XCTAssertNil(sent?["name"])
    }

    // MARK: Mapping

    func testRefusalsAreInPlainWords() {
        typealias M = GatewayRoutineMapping
        XCTAssertEqual(M.productivityError(.rpc(code: -32001, message: "x", reason: "stale_version")), .staleVersion)
        XCTAssertEqual(M.productivityError(.rpc(code: -32001, message: "x", reason: "not_rehearsed")), .notRehearsed)
        XCTAssertEqual(M.productivityError(.disconnected), .offline)
        XCTAssertEqual(M.productivityError(.notAvailable), .unavailable)
        XCTAssertEqual(M.productivityError(.rpc(code: -32001, message: "x", reason: "run_open")),
                       .refused("A run is still open. Wait for it to end, then try again."))
        guard case .refused(let text) = M.productivityError(.rpc(code: -32602, message: "widens", reason: "widens_rules")) else {
            return XCTFail("widens_rules should be a refusal")
        }
        XCTAssertTrue(text.contains("stricter"))
        XCTAssertEqual(M.productivityError(.rpc(code: -32602, message: "The name is too long", reason: nil)),
                       .refused("The name is too long"), "a refusal with no reason keeps the gateway's own text")
    }

    func testRunMarksAndProblemsNeverShowRawCodesOrUnknownStates() {
        typealias M = GatewayRoutineMapping
        XCTAssertNil(M.runMark(.unrecognised("weird")))
        XCTAssertNil(M.runMark(.skipped))
        XCTAssertEqual(M.runMark(.missed), .missed)
        XCTAssertFalse(M.runFailureText("session_refused").contains("_"))
        XCTAssertEqual(M.runFailureText("made_up_code"), "The run failed.")
        XCTAssertTrue(M.pausedText("edited").contains("Rehearse"))
        XCTAssertEqual(M.pausedText(nil), "Off.")
    }

    func testAScheduleNeedsDaysAndTimesToBeShown() {
        XCTAssertEqual(GatewayRoutineMapping.scheduleText(days: [], times: ["07:00"]), "No schedule set")
        XCTAssertEqual(GatewayRoutineMapping.scheduleText(days: [1], times: []), "No schedule set")
    }

    // MARK: model drafts

    func testAnUnknownDraftReadsAsNoneSoThePollCanEnd() async throws {
        let caller = FakeWorkspaceCaller()
        for method in ["_acpcode/routines/draftStatus", "_acpcode/routines/draftCancel"] {
            caller.on(method) { _ in
                throw GatewayProductivityError.rpc(code: -32602, message: "unknown draft", reason: "unknown_draft")
            }
        }
        let service = makeService(caller)
        let status = try await service.draftStatus(draftId: "d1")
        XCTAssertEqual(status.state, .none)
        let cancelled = try await service.draftCancel(draftId: "d1")
        XCTAssertEqual(cancelled.state, .none)
    }

    func testDraftScopeIsTheServerTheScreensWereMadeFor() {
        let service = GatewayProductivityService(workspace: GatewayWorkspace(FakeWorkspaceCaller()), scope: "server-a",
                                                 isCurrent: { true }, startSession: { _ in "s" })
        XCTAssertEqual(service.draftScope, "server-a")
    }
}
