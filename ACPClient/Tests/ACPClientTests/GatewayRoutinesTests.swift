import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table, or throws the error it was given.
private final class RoutinesFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private func routineRefusal(_ code: Int, _ message: String, reason: String) -> ACPServiceError {
    let error = ACPError.serverError(code: code, message: message)
    return ACPServiceError.rpcData(id: .number(1), error: error, data: .object(["reason": .string(reason)]))
}

private let hexA = "0123456789abcdef0123456789abcdef"
private let hexB = "fedcba9876543210fedcba9876543210"

private func routineRow(
    id: String = "a1b2c3d4e5f6",
    enabled: Bool = false,
    pausedReason: String? = nil,
    currentVersion: Int = 2,
    rehearsedVersion: Int = 1,
    narrow: [String: ACP.Value] = [:],
    lastRuns: [ACP.Value] = [],
    problem: String? = nil
) -> ACP.Value {
    var row: [String: ACP.Value] = [
        "id": .string(id),
        "name": .string("Morning brief"),
        "enabled": .bool(enabled),
        "schedule": .object(["days": .array([.int(1), .int(2)]), "times": .array([.string("07:00")])]),
        "timezone": .string("Europe/London"),
        "currentVersion": .int(currentVersion),
        "rehearsedVersion": .int(rehearsedVersion),
        "rehearsed": .bool(rehearsedVersion == currentVersion),
        "serverIds": .array([.string(hexA)]),
        "narrow": .object(narrow),
        "limits": .object(["expiryHours": .int(12), "runMinutes": .int(10), "maxActions": .int(15)]),
        "created": .string("2026-12-20T09:00:00Z"),
        "updated": .string("2026-12-21T09:00:00Z"),
        "lastRuns": .array(lastRuns),
    ]
    if let pausedReason { row["pausedReason"] = .string(pausedReason) }
    if let problem { row["problem"] = .string(problem) }
    return .object(row)
}

private func proposalRow(_ id: String) -> ACP.Value {
    .object([
        "id": .string(id), "state": .string("pending"), "runId": .string("run00000001"),
        "routineId": .string("a1b2c3d4e5f6"), "sessionId": .string("s1"), "serverId": .string(hexA),
        "tool": .string("send_mail"), "revision": .int(3), "argsHash": .string("abc"), "summary": .string("Send"),
        "rehearsal": .bool(false), "created": .string("2026-12-23T09:00:00Z"), "expires": .string("2026-12-24T09:00:00Z"),
    ])
}

final class GatewayRoutinesTests: XCTestCase {

    // MARK: - list

    func testListDecodesRoutineViewAndRuns() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([
                routineRow(
                    enabled: true, currentVersion: 2, rehearsedVersion: 2,
                    narrow: [hexA + "/read_mail": .string("asks")],
                    lastRuns: [.object(["id": .string("r1"), "state": .string("failed"), "trigger": .string("schedule"),
                                        "started": .string("2026-12-23T07:00:00Z"), "errorCode": .string("timeout")])],
                    problem: "timeout"
                ),
            ]),
        ])
        let routines = try await GatewayWorkspace(fake).routines()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/routines/list"])
        XCTAssertEqual(routines.count, 1)
        let r = routines[0]
        XCTAssertEqual(r.id, "a1b2c3d4e5f6")
        XCTAssertTrue(r.enabled)
        XCTAssertNil(r.pausedReason)
        XCTAssertEqual(r.schedule, GatewayRoutineSchedule(days: [1, 2], times: ["07:00"]))
        XCTAssertEqual(r.timezone, "Europe/London")
        XCTAssertEqual(r.narrow[hexA + "/read_mail"], .asks)
        XCTAssertEqual(r.limits, GatewayRoutineLimits(expiryHours: 12, runMinutes: 10, maxActions: 15))
        XCTAssertEqual(r.lastRuns.first?.state, .failed)
        XCTAssertEqual(r.problem, "timeout")
        XCTAssertTrue(r.canTurnOn)
    }

    func testEnabledIsTrueOnlyForTheJSONBooleanTrue() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([
                routineRow(id: "aaaaaaaaaaaa", enabled: false),
                .object(removing("enabled", from: routineRowDict(id: "bbbbbbbbbbbb"))),
                .object(replacing("enabled", with: .string("true"), in: routineRowDict(id: "cccccccccccc"))),
            ]),
        ])
        let routines = try await GatewayWorkspace(fake).routines()
        XCTAssertEqual(routines.map(\.enabled), [false, false, false])
    }

    func testUnknownNarrowValueDecodesToOff() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([
                routineRow(narrow: [hexA + "/a": .string("runs"), hexA + "/b": .string("auto"), hexA + "/c": .string("asks")]),
            ]),
        ])
        let narrow = try await GatewayWorkspace(fake).routines()[0].narrow
        XCTAssertEqual(narrow[hexA + "/a"], .off)
        XCTAssertEqual(narrow[hexA + "/b"], .off)
        XCTAssertEqual(narrow[hexA + "/c"], .asks)
    }

    func testUnknownRunStateIsNotDone() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([
                routineRow(lastRuns: [.object(["id": .string("r9"), "state": .string("finished"), "trigger": .string("schedule"),
                                               "started": .string("2026-12-23T07:00:00Z")])]),
            ]),
        ])
        let run = try await GatewayWorkspace(fake).routines()[0].lastRuns[0]
        XCTAssertEqual(run.state, .unrecognised("finished"))
        XCTAssertNotEqual(run.state, .done)
    }

    func testPausedReasonIsKeptAsSent() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([routineRow(pausedReason: "edited", currentVersion: 2, rehearsedVersion: 1)]),
        ])
        let r = try await GatewayWorkspace(fake).routines()[0]
        XCTAssertEqual(r.pausedReason, "edited")
        XCTAssertFalse(r.canTurnOn, "an unrehearsed edit cannot be turned on")
    }

    func testMissingIdIsAnInvalidResponse() async {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object(["routines": .array([.object(["name": .string("x")])])])
        do {
            _ = try await GatewayWorkspace(fake).routines()
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse {
            // expected
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    // MARK: - get, templates

    func testGetSendsVersionOnlyWhenGivenAndDecodesDetail() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/get"] = .object([
            "routine": routineRow(),
            "files": .object(["agent": .string("# Agent"), "skill": .string("# Skill")]),
            "versions": .array([
                .object(["version": .int(1), "note": .string(""), "created": .string("2026-12-20T09:00:00Z"),
                         "rehearsedAt": .string("2026-12-20T10:00:00Z")]),
                .object(["version": .int(2), "note": .string("edited"), "created": .string("2026-12-21T09:00:00Z")]),
            ]),
            "toolSummary": .object(["serverIds": .array([.string(hexA)]), "narrow": .object([:])]),
            "weekRuns": .object(["done": .int(3), "failed": .int(1)]),
        ])
        let detail = try await GatewayWorkspace(fake).routine(id: "a1b2c3d4e5f6")
        XCTAssertEqual(fake.calls[0].params?["id"]?.stringValue, "a1b2c3d4e5f6")
        XCTAssertNil(fake.calls[0].params?["version"])
        XCTAssertEqual(detail.agent, "# Agent")
        XCTAssertEqual(detail.skill, "# Skill")
        XCTAssertEqual(detail.versions.map(\.version), [1, 2])
        XCTAssertEqual(detail.versions[0].rehearsedAt, "2026-12-20T10:00:00Z")
        XCTAssertNil(detail.versions[1].rehearsedAt)
        XCTAssertEqual(detail.weekDone, 3)
        XCTAssertEqual(detail.weekFailed, 1)
        XCTAssertEqual(detail.routine.id, "a1b2c3d4e5f6")
    }

    func testGetSendsRequestedVersion() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/get"] = .object([
            "routine": routineRow(), "files": .object([:]), "versions": .array([]),
            "toolSummary": .object([:]), "weekRuns": .object([:]),
        ])
        _ = try await GatewayWorkspace(fake).routine(id: "a1b2c3d4e5f6", version: 1)
        XCTAssertEqual(fake.calls[0].params?["version"]?.intValue, 1)
    }

    func testUnknownVersionRefusalKeepsItsReason() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32602, "unknown version", reason: "unknown_version")
        do {
            _ = try await GatewayWorkspace(fake).routine(id: "a1b2c3d4e5f6", version: 9)
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(let code, _, let reason) {
            XCTAssertEqual(code, -32602)
            XCTAssertEqual(reason, "unknown_version")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testTemplatesDecode() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/templates"] = .object([
            "templates": .array([
                .object(["id": .string("morning-brief"), "name": .string("Morning brief"), "detail": .string("Reads mail")]),
            ]),
        ])
        let templates = try await GatewayWorkspace(fake).routineTemplates()
        XCTAssertEqual(templates, [GatewayRoutineTemplate(id: "morning-brief", name: "Morning brief", detail: "Reads mail")])
    }

    // MARK: - save

    func testCreateSendsNoIdOrVersionAndReturnsADisabledRoutine() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/save"] = .object(["routine": routineRow(enabled: false, currentVersion: 1, rehearsedVersion: 0)])
        let routine = try await GatewayWorkspace(fake).createRoutine(
            name: "Morning brief",
            schedule: GatewayRoutineSchedule(days: [1, 2], times: ["07:00"]),
            agent: "# Agent",
            skill: "# Skill",
            serverIds: [hexA],
            narrow: [hexA + "/read_mail": .asks],
            limits: GatewayRoutineLimits(expiryHours: 12, runMinutes: 10, maxActions: 15)
        )
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(fake.calls[0].method, "_acpcode/routines/save")
        XCTAssertNil(params["id"])
        XCTAssertNil(params["currentVersion"])
        XCTAssertEqual(params["name"]?.stringValue, "Morning brief")
        XCTAssertEqual(params["agent"]?.stringValue, "# Agent")
        XCTAssertEqual(params["skill"]?.stringValue, "# Skill")
        XCTAssertEqual(params["schedule"]?["days"]?.arrayValue?.compactMap(\.intValue), [1, 2])
        XCTAssertEqual(params["schedule"]?["times"]?.arrayValue?.compactMap(\.stringValue), ["07:00"])
        XCTAssertEqual(params["serverIds"]?.arrayValue?.compactMap(\.stringValue), [hexA])
        XCTAssertEqual(params["narrow"]?[hexA + "/read_mail"]?.stringValue, "asks")
        XCTAssertEqual(params["limits"]?["maxActions"]?.intValue, 15)
        XCTAssertFalse(routine.enabled)
    }

    func testCreateOmitsOptionalKeysWhenNotGiven() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/save"] = .object(["routine": routineRow()])
        _ = try await GatewayWorkspace(fake).createRoutine(
            name: "x", schedule: GatewayRoutineSchedule(days: [1], times: ["09:00"]), agent: "a", skill: "s",
            serverIds: nil, narrow: nil, limits: nil
        )
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertNil(params["serverIds"])
        XCTAssertNil(params["narrow"])
        XCTAssertNil(params["limits"])
    }

    func testEditSendsIdAndCurrentVersionAndOnlyChangedKeys() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/save"] = .object(["routine": routineRow(enabled: false, pausedReason: "edited")])
        let routine = try await GatewayWorkspace(fake).saveRoutine(
            id: "a1b2c3d4e5f6", currentVersion: 2, name: "Renamed", schedule: nil, agent: nil, skill: nil,
            serverIds: nil, narrow: nil, limits: nil
        )
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(params["id"]?.stringValue, "a1b2c3d4e5f6")
        XCTAssertEqual(params["currentVersion"]?.intValue, 2)
        XCTAssertEqual(params["name"]?.stringValue, "Renamed")
        XCTAssertNil(params["schedule"])
        XCTAssertNil(params["agent"])
        XCTAssertEqual(routine.pausedReason, "edited")
    }

    func testStaleVersionRefusalKeepsItsReason() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32001, "stale version", reason: "stale_version")
        do {
            _ = try await GatewayWorkspace(fake).saveRoutine(
                id: "a1b2c3d4e5f6", currentVersion: 1, name: nil, schedule: nil, agent: nil, skill: nil,
                serverIds: nil, narrow: nil, limits: nil
            )
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(let code, _, let reason) {
            XCTAssertEqual(code, -32001)
            XCTAssertEqual(reason, "stale_version")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testWidensRulesAndTooLargeRefusalsKeepTheirReasons() async {
        for reason in ["widens_rules", "too_large"] {
            let fake = RoutinesFakeGateway()
            fake.error = routineRefusal(-32602, "refused", reason: reason)
            do {
                _ = try await GatewayWorkspace(fake).createRoutine(
                    name: "x", schedule: GatewayRoutineSchedule(days: [1], times: ["09:00"]), agent: "a", skill: "s",
                    serverIds: nil, narrow: nil, limits: nil
                )
                XCTFail("expected refusal for \(reason)")
            } catch GatewayProductivityError.rpc(_, _, let got) {
                XCTAssertEqual(got, reason)
            } catch {
                XCTFail("unexpected \(error)")
            }
        }
    }

    func testUnknownServerAndToolUseTheExistingTypedCases() async {
        for (reason, expected) in [("unknown_server", GatewayProductivityError.unknownServer),
                                   ("unknown_tool", GatewayProductivityError.unknownTool)] {
            let fake = RoutinesFakeGateway()
            fake.error = routineRefusal(-32602, "refused", reason: reason)
            do {
                _ = try await GatewayWorkspace(fake).saveRoutine(
                    id: "a1b2c3d4e5f6", currentVersion: 1, name: nil, schedule: nil, agent: nil, skill: nil,
                    serverIds: [hexA], narrow: nil, limits: nil
                )
                XCTFail("expected refusal for \(reason)")
            } catch let error as GatewayProductivityError {
                XCTAssertEqual(error, expected)
            } catch {
                XCTFail("unexpected \(error)")
            }
        }
    }

    // MARK: - setEnabled, rehearse, runNow, run, delete

    func testSetEnabledSendsFlagAndReturnsRoutine() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/setEnabled"] = .object(["routine": routineRow(enabled: true, currentVersion: 2, rehearsedVersion: 2)])
        let routine = try await GatewayWorkspace(fake).setRoutineEnabled(id: "a1b2c3d4e5f6", enabled: true)
        XCTAssertEqual(fake.calls[0].params?["enabled"]?.boolValue, true)
        XCTAssertTrue(routine.enabled)
    }

    func testTurnOnRefusedWhenNotRehearsedKeepsItsReason() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32001, "not rehearsed", reason: "not_rehearsed")
        do {
            _ = try await GatewayWorkspace(fake).setRoutineEnabled(id: "a1b2c3d4e5f6", enabled: true)
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "not_rehearsed")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testRehearseAndRunNowReturnRunId() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/rehearse"] = .object(["runId": .string("run00000002")])
        fake.results["_acpcode/routines/runNow"] = .object(["runId": .string("run00000003")])
        let rehearsal = try await GatewayWorkspace(fake).rehearseRoutine(id: "a1b2c3d4e5f6")
        let now = try await GatewayWorkspace(fake).runRoutineNow(id: "a1b2c3d4e5f6")
        XCTAssertEqual(rehearsal, "run00000002")
        XCTAssertEqual(now, "run00000003")
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/routines/rehearse", "_acpcode/routines/runNow"])
    }

    func testRunDecodesRunProposalsAndStopped() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/run"] = .object([
            "run": .object(["id": .string("run00000002"), "state": .string("done"), "trigger": .string("rehearsal"),
                            "started": .string("2026-12-23T07:00:00Z"), "ended": .string("2026-12-23T07:02:00Z")]),
            "proposals": .array([proposalRow("p1")]),
            "stopped": .bool(true),
        ])
        let result = try await GatewayWorkspace(fake).routineRun(runId: "run00000002")
        XCTAssertEqual(fake.calls[0].params?["runId"]?.stringValue, "run00000002")
        XCTAssertEqual(result.run.state, .done)
        XCTAssertEqual(result.run.ended, "2026-12-23T07:02:00Z")
        XCTAssertEqual(result.proposals.map(\.id), ["p1"])
        XCTAssertEqual(result.proposals[0].tool, "send_mail")
        XCTAssertTrue(result.stopped)
    }

    func testRunUnknownRunIsARefusal() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32602, "unknown run", reason: "unknown_run")
        do {
            _ = try await GatewayWorkspace(fake).routineRun(runId: "nope")
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "unknown_run")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testRunOpenAndCapacityRefusalsKeepTheirReasons() async {
        for reason in ["run_open", "capacity", "no_workspace"] {
            let fake = RoutinesFakeGateway()
            fake.error = routineRefusal(-32001, "refused", reason: reason)
            do {
                _ = try await GatewayWorkspace(fake).runRoutineNow(id: "a1b2c3d4e5f6")
                XCTFail("expected refusal for \(reason)")
            } catch GatewayProductivityError.rpc(_, _, let got) {
                XCTAssertEqual(got, reason)
            } catch {
                XCTFail("unexpected \(error)")
            }
        }
    }

    func testDeleteSendsIdAndAcceptsEmptyAnswer() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/delete"] = .object([:])
        try await GatewayWorkspace(fake).deleteRoutine(id: "a1b2c3d4e5f6")
        XCTAssertEqual(fake.calls[0].method, "_acpcode/routines/delete")
        XCTAssertEqual(fake.calls[0].params?["id"]?.stringValue, "a1b2c3d4e5f6")
    }

    // MARK: - draft

    func testDraftFromTemplateSendsOnlyTemplateId() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draft"] = .object(["routine": routineRow(enabled: false, currentVersion: 1, rehearsedVersion: 0)])
        let routine = try await GatewayWorkspace(fake).draftRoutine(.template("morning-brief"))
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(params["templateId"]?.stringValue, "morning-brief")
        XCTAssertNil(params["description"])
        XCTAssertFalse(routine.enabled)
    }

    func testDraftFromDescriptionSendsOnlyDescription() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draft"] = .object(["routine": routineRow(enabled: false)])
        _ = try await GatewayWorkspace(fake).draftRoutine(.description("Triage my inbox each morning"))
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(params["description"]?.stringValue, "Triage my inbox each morning")
        XCTAssertNil(params["templateId"])
    }

    func testDraftFailureKeepsItsReason() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32001, "draft failed", reason: "draft_failed")
        do {
            _ = try await GatewayWorkspace(fake).draftRoutine(.description("x"))
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "draft_failed")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    // MARK: - model-drafted routine (draftStart, draftStatus, draftCancel)

    func testDraftStartSendsDescriptionAndServerIds() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStart"] = .object(["draftId": .string("d0000000000000000000000000000001"), "state": .string("running")])
        let status = try await GatewayWorkspace(fake).draftStart(.description("Check mail at seven"), serverIds: [hexA])
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(fake.calls[0].method, "_acpcode/routines/draftStart")
        XCTAssertEqual(params["description"]?.stringValue, "Check mail at seven")
        XCTAssertEqual(params["serverIds"]?.arrayValue?.compactMap(\.stringValue), [hexA])
        XCTAssertNil(params["sessionId"])
        XCTAssertEqual(status.state, .running)
        XCTAssertEqual(status.draftId, "d0000000000000000000000000000001")
        XCTAssertNil(status.routineId)
    }

    func testDraftStartFromSessionSendsSessionIdAndNoServerIdsWhenNil() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStart"] = .object(["draftId": .string("d1"), "state": .string("running")])
        _ = try await GatewayWorkspace(fake).draftStart(.session("s-42"), serverIds: nil)
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(params["sessionId"]?.stringValue, "s-42")
        XCTAssertNil(params["description"])
        XCTAssertNil(params["serverIds"], "nil server ids are not sent")
    }

    func testDraftStartWithoutDraftIdIsAnInvalidResponse() async {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStart"] = .object(["state": .string("running")])
        do {
            _ = try await GatewayWorkspace(fake).draftStart(.description("x"), serverIds: nil)
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse {
            // expected
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testDraftStatusWithoutIdSendsNoParamAndNoneHasNoId() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStatus"] = .object(["state": .string("none")])
        let status = try await GatewayWorkspace(fake).draftStatus()
        XCTAssertEqual(fake.calls[0].method, "_acpcode/routines/draftStatus")
        XCTAssertNil(fake.calls[0].params?["draftId"])
        XCTAssertEqual(status.state, .none)
        XCTAssertNil(status.draftId)
    }

    func testDraftStatusDoneCarriesTheRoutineId() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStatus"] = .object([
            "draftId": .string("d1"), "state": .string("done"), "routineId": .string("a1b2c3d4e5f6"),
        ])
        let status = try await GatewayWorkspace(fake).draftStatus(draftId: "d1")
        XCTAssertEqual(fake.calls[0].params?["draftId"]?.stringValue, "d1")
        XCTAssertEqual(status.state, .done)
        XCTAssertEqual(status.routineId, "a1b2c3d4e5f6")
    }

    func testDraftStatusFailedKeepsItsReason() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftStatus"] = .object([
            "draftId": .string("d1"), "state": .string("failed"), "reason": .string("time_limit"),
        ])
        let status = try await GatewayWorkspace(fake).draftStatus(draftId: "d1")
        XCTAssertEqual(status.state, .failed)
        XCTAssertEqual(status.reason, "time_limit")
    }

    func testAnUnknownDraftStateReadsAsFailed() {
        XCTAssertEqual(GatewayDraftState(wire: "mystery"), .failed)
        XCTAssertEqual(GatewayDraftState(wire: ""), .failed)
        XCTAssertEqual(GatewayDraftState(wire: "cancelled"), .cancelled)
    }

    func testDraftCancelSendsTheIdAndReturnsTheState() async throws {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/draftCancel"] = .object(["draftId": .string("d1"), "state": .string("cancelled")])
        let status = try await GatewayWorkspace(fake).draftCancel(draftId: "d1")
        XCTAssertEqual(fake.calls[0].method, "_acpcode/routines/draftCancel")
        XCTAssertEqual(fake.calls[0].params?["draftId"]?.stringValue, "d1")
        XCTAssertEqual(status.state, .cancelled)
    }

    func testDraftStartOnAGatewayWithoutTheMethodIsNotAvailable() async {
        let fake = RoutinesFakeGateway()
        fake.error = ACPServiceError.rpc(id: .number(1), error: ACPError.serverError(code: -32601, message: "method not found"))
        do {
            _ = try await GatewayWorkspace(fake).draftStart(.description("x"), serverIds: nil)
            XCTFail("expected notAvailable")
        } catch GatewayProductivityError.notAvailable {
            // expected: the app then uses the plain draft path
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testDraftOpenRefusalKeepsItsReason() async {
        let fake = RoutinesFakeGateway()
        fake.error = routineRefusal(-32001, "a draft is open", reason: "draft_open")
        do {
            _ = try await GatewayWorkspace(fake).draftStart(.description("x"), serverIds: nil)
            XCTFail("expected refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "draft_open")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    // MARK: - unknown values in a routine view

    func testUnknownLimitsOrScheduleShapeIsAnInvalidResponse() async {
        let fake = RoutinesFakeGateway()
        fake.results["_acpcode/routines/list"] = .object([
            "routines": .array([.object(removing("schedule", from: routineRowDict(id: "dddddddddddd")))]),
        ])
        do {
            _ = try await GatewayWorkspace(fake).routines()
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse {
            // expected
        } catch {
            XCTFail("unexpected \(error)")
        }
    }
}

// MARK: - Row helpers (dictionary edits of a routine view)

private func routineRowDict(id: String) -> [String: ACP.Value] {
    if case .object(let dict) = routineRow(id: id) { return dict }
    return [:]
}

private func removing(_ key: String, from dict: [String: ACP.Value]) -> [String: ACP.Value] {
    var copy = dict
    copy[key] = nil
    return copy
}

private func replacing(_ key: String, with value: ACP.Value, in dict: [String: ACP.Value]) -> [String: ACP.Value] {
    var copy = dict
    copy[key] = value
    return copy
}
