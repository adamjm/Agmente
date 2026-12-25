import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// The per-runner model and mode memory and the post-create plan (goals plan 23.3).
final class RunnerControlMemoryTests: XCTestCase {
    private let answer: ACP.Value = .object([
        "sessionId": .string("s1"),
        "models": .object([
            "availableModels": .array([
                .object(["modelId": .string("fast"), "name": .string("Fast")]),
                .object(["modelId": .string("deep"), "name": .string("Deep")]),
            ]),
            "currentModelId": .string("fast"),
        ]),
        "modes": .object([
            "availableModes": .array([.object(["id": .string("ask"), "name": .string("Ask")])]),
            "currentModeId": .string("ask"),
        ]),
    ])

    func testNoRecordMeansNoOffer() {
        XCTAssertNil(RunnerControlMemory.offer(serverId: UUID(), runnerId: "bob"))
    }

    func testOfferIsKeptPerServerAndRunner() throws {
        let server = UUID()
        RunnerControlMemory.save(answer, serverId: server, runnerId: "bob")
        let offer = try XCTUnwrap(RunnerControlMemory.offer(serverId: server, runnerId: "bob"))
        XCTAssertEqual(offer.models?.availableModels.map(\.id), ["fast", "deep"])
        XCTAssertEqual(offer.modes?.availableModes.map(\.id), ["ask"])
        XCTAssertNil(RunnerControlMemory.offer(serverId: server, runnerId: "omp"))
        XCTAssertNil(RunnerControlMemory.offer(serverId: UUID(), runnerId: "bob"))
    }

    func testAnAnswerWithNoControlsKeepsTheOlderRecord() throws {
        let server = UUID()
        RunnerControlMemory.save(answer, serverId: server, runnerId: "bob")
        RunnerControlMemory.save(.object(["sessionId": .string("s2")]), serverId: server, runnerId: "bob")
        XCTAssertNotNil(RunnerControlMemory.offer(serverId: server, runnerId: "bob"))
    }

    func testPlanSendsOnlyWhatTheSessionOffers() throws {
        let server = UUID()
        RunnerControlMemory.save(answer, serverId: server, runnerId: "bob")
        let offer = RunnerControlMemory.offer(serverId: server, runnerId: "bob")
        let calls = RunnerControlPlan.calls(RunnerControlChoice(model: "deep", mode: "ask"), offered: offer)
        XCTAssertEqual(calls, RunnerControlPlan.Calls(model: .model("deep"), mode: "ask", notices: []))
    }

    func testAChoiceTheSessionDoesNotOfferIsSkippedWithANotice() {
        let offer = RunnerControlMemory.Offer(models: ACPSessionModelInfo(availableModels: [AgentModelOption(id: "fast", name: "Fast")]),
                                              modes: nil)
        let calls = RunnerControlPlan.calls(RunnerControlChoice(model: "gone", mode: "plan"), offered: offer)
        XCTAssertNil(calls.model)
        XCTAssertNil(calls.mode)
        XCTAssertEqual(calls.notices.count, 2)
    }

    func testAnEmptyChoiceSendsNothing() {
        XCTAssertTrue(RunnerControlChoice(model: nil, mode: nil).isEmpty)
        XCTAssertEqual(RunnerControlPlan.calls(RunnerControlChoice(model: nil, mode: nil), offered: nil),
                       RunnerControlPlan.Calls(model: nil, mode: nil, notices: []))
    }

    private let optionAnswer: ACP.Value = .object([
        "sessionId": .string("s1"),
        "models": .object([
            "availableModels": .array([.object(["modelId": .string("fast"), "name": .string("Fast")])]),
            "currentModelId": .string("fast"),
        ]),
        "configOptions": .array([
            .object([
                "id": .string("model_choice"),
                "name": .string("Model"),
                "category": .string("model"),
                "type": .string("select"),
                "currentValue": .string("gpt"),
                "options": .array([
                    .object(["value": .string("gpt"), "name": .string("GPT")]),
                    .object(["value": .string("claude"), "name": .string("Claude")]),
                ]),
            ]),
        ]),
    ])

    func testAModelConfigOptionWinsOverTheModelsObject() throws {
        let server = UUID()
        RunnerControlMemory.save(optionAnswer, serverId: server, runnerId: "bob")
        let offer = try XCTUnwrap(RunnerControlMemory.offer(serverId: server, runnerId: "bob"))
        XCTAssertEqual(offer.modelChoices.map(\.id), ["gpt", "claude"], "the option's choices, not the models object")
    }

    func testAChosenModelIsSetThroughTheConfigOption() throws {
        let server = UUID()
        RunnerControlMemory.save(optionAnswer, serverId: server, runnerId: "bob")
        let offer = try XCTUnwrap(RunnerControlMemory.offer(serverId: server, runnerId: "bob"))
        let calls = RunnerControlPlan.calls(RunnerControlChoice(model: "claude", mode: nil), offered: offer)
        XCTAssertEqual(calls.model, .configOption(id: "model_choice", value: "claude"))
        XCTAssertTrue(calls.notices.isEmpty)
    }

    func testAModelNotInTheOptionIsRefusedWithANotice() throws {
        let server = UUID()
        RunnerControlMemory.save(optionAnswer, serverId: server, runnerId: "bob")
        let offer = try XCTUnwrap(RunnerControlMemory.offer(serverId: server, runnerId: "bob"))
        let calls = RunnerControlPlan.calls(RunnerControlChoice(model: "fast", mode: nil), offered: offer)
        XCTAssertNil(calls.model, "the models object's id is not a choice of the option")
        XCTAssertEqual(calls.notices.count, 1)
    }

    func testTheKeyIsTheNamedRunnerOrTheProjectsOwn() {
        XCTAssertEqual(RunnerControlMemory.key(namedRunner: "omp", projectRunner: "bob"), "omp")
        XCTAssertEqual(RunnerControlMemory.key(namedRunner: "", projectRunner: "bob"), "bob", "project default resolves to its runner")
        XCTAssertEqual(RunnerControlMemory.key(namedRunner: nil, projectRunner: "omp"), "omp")
        XCTAssertEqual(RunnerControlMemory.key(namedRunner: nil, projectRunner: nil), "")
    }
}
