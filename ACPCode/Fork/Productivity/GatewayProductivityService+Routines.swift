import Foundation
import ACPClient

// Routines on the live gateway (plan 14.4 to 14.7; gateway/internal/server/routines.go). Every change is refused
// unless this connection is still the one the screen was made for (`requireCurrent`). Reads run on any connection.
// Rehearsals and runs are started by the gateway and polled here until they end; a rehearsal can never be approved.
extension GatewayProductivityService {
    func routines() async throws -> [ProdRoutine] {
        let rows = try await gatewayRoutine { try await self.workspace.routines() }
        return rows.map(GatewayRoutineMapping.prodRoutine)
    }

    func routine(id: String) async throws -> ProdRoutine {
        let detail = try await gatewayRoutine { try await self.workspace.routine(id: id) }
        return GatewayRoutineMapping.prodRoutine(detail.routine)
    }

    /// Sends the fields the screen can edit, with the version it read. Agent and skill text are not sent, so the
    /// gateway keeps them. Narrowing is sent as stored, so a save never drops it.
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine {
        try requireCurrent()
        let saved = try await gatewayRoutine {
            try await self.workspace.saveRoutine(
                id: routine.id,
                currentVersion: routine.version,
                name: routine.name,
                schedule: routine.scheduleToSave,
                serverIds: routine.serverIds,
                narrow: GatewayRoutineMapping.wireNarrow(routine.narrow),
                limits: GatewayRoutineLimits(
                    expiryHours: routine.expiryHours,
                    runMinutes: routine.runMinutes,
                    maxActions: routine.maxActions
                ),
                runner: routine.runner
            )
        }
        return GatewayRoutineMapping.prodRoutine(saved)
    }

    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine {
        try requireCurrent()
        let updated = try await gatewayRoutine { try await self.workspace.setRoutineEnabled(id: id, enabled: enabled) }
        return GatewayRoutineMapping.prodRoutine(updated)
    }

    func deleteRoutine(id: String) async throws {
        try requireCurrent()
        try await gatewayRoutine { try await self.workspace.deleteRoutine(id: id) }
    }

    func templates() async throws -> [ProdTemplate] {
        let rows = try await gatewayRoutine { try await self.workspace.routineTemplates() }
        return rows.map { ProdTemplate(id: $0.id, name: $0.name, detail: $0.detail) }
    }

    /// The owner's words become `agent.md` under a fixed header. No model writes the routine.
    func draftRoutine(description: String) async throws -> ProdRoutine {
        try requireCurrent()
        let drafted = try await gatewayRoutine { try await self.workspace.draftRoutine(.description(description)) }
        return GatewayRoutineMapping.prodRoutine(drafted)
    }

    /// The model drafts the routine from these words, with only the chosen servers. Answers at once with `running`.
    func draftStart(description: String, serverIds: [String]) async throws -> ProdDraft {
        try requireCurrent()
        let started = try await gatewayRoutine {
            try await self.workspace.draftStart(.description(description), serverIds: serverIds)
        }
        return Self.prodDraft(started)
    }

    /// Reads the draft, or the latest one. Reads run on any connection, so a poll never needs the current one.
    func draftStatus(draftId: String?) async throws -> ProdDraft {
        try await knownDraft(draftId) { try await self.workspace.draftStatus(draftId: draftId) }
    }

    func draftCancel(draftId: String) async throws -> ProdDraft {
        try requireCurrent()
        return try await knownDraft(draftId) { try await self.workspace.draftCancel(draftId: draftId) }
    }

    /// The gateway holds drafts in memory: after its restart, or once a newer draft replaced it, an id is unknown.
    /// That reads as `none`, so a screen waiting for it can stop.
    private func knownDraft(
        _ draftId: String?,
        _ call: () async throws -> GatewayRoutineDraftStatus
    ) async throws -> ProdDraft {
        try await gatewayRoutine {
            do {
                return Self.prodDraft(try await call())
            } catch GatewayProductivityError.rpc(_, _, "unknown_draft") {
                return ProdDraft(id: draftId, state: .none, routineId: nil, reason: nil)
            }
        }
    }

    static func prodDraft(_ status: GatewayRoutineDraftStatus) -> ProdDraft {
        let state: ProdDraft.State
        switch status.state {
        case .running: state = .running
        case .done: state = .done
        case .failed: state = .failed
        case .cancelled: state = .cancelled
        case .none: state = .none
        }
        return ProdDraft(id: status.draftId, state: state, routineId: status.routineId, reason: status.reason)
    }

    func draftRoutine(template id: String) async throws -> ProdRoutine {
        try requireCurrent()
        let drafted = try await gatewayRoutine { try await self.workspace.draftRoutine(.template(id)) }
        return GatewayRoutineMapping.prodRoutine(drafted)
    }

    /// Runs the current version as a rehearsal and waits for it. Nothing it found can be approved from here.
    func rehearse(routineId: String) async throws -> ProdRehearsal {
        try requireCurrent()
        let runId = try await gatewayRoutine { try await self.workspace.rehearseRoutine(id: routineId) }
        let result = try await finishedRun(runId)
        guard result.run.state == .done else {
            let why = GatewayRoutineMapping.runFailureText(result.run.errorCode ?? "")
            throw ProductivityError.refused("The rehearsal did not finish. Nothing was changed. \(why)")
        }
        return ProdRehearsal(
            summary: "Nothing was changed. The rehearsal finished.",
            wouldAsk: result.proposals.map(GatewayProductivityService.prodProposal),
            stopped: result.stopped ? ["The run stopped at its time limit."] : []
        )
    }

    /// Runs the current version once now and waits for it to end. The gateway refuses it until it is rehearsed.
    func runNow(routineId: String) async throws -> ProdRoutineRunOutcome {
        try requireCurrent()
        let runId = try await gatewayRoutine { try await self.workspace.runRoutineNow(id: routineId) }
        let result = try await finishedRun(runId)
        guard result.run.state == .done else {
            let why = GatewayRoutineMapping.runFailureText(result.run.errorCode ?? "")
            return ProdRoutineRunOutcome(message: "The run did not finish. \(why)", succeeded: false)
        }
        let waiting = result.proposals.count
        var message = "The run finished."
        if waiting > 0 {
            message += " \(waiting) \(waiting == 1 ? "action waits" : "actions wait") for your approval in Approvals."
        }
        return ProdRoutineRunOutcome(message: message, succeeded: true)
    }

    /// The saved files of each version, newest first. The current version comes from the first read; an older one
    /// is read with its own version number.
    func files(routineId: String) async throws -> ProdRoutineFiles {
        let detail = try await gatewayRoutine { try await self.workspace.routine(id: routineId) }
        let current = detail.routine.currentVersion
        var versions: [ProdRoutineFiles.Version] = []
        for row in detail.versions.sorted(by: { $0.version > $1.version }).prefix(RoutineFileRules.maxVersions) {
            var agent = detail.agent
            var skill = detail.skill
            if row.version != current {
                let old = try await gatewayRoutine {
                    try await self.workspace.routine(id: routineId, version: row.version)
                }
                agent = old.agent
                skill = old.skill
            }
            versions.append(ProdRoutineFiles.Version(
                number: row.version,
                isCurrent: row.version == current,
                note: row.note,
                agent: agent,
                skill: skill
            ))
        }
        let skills = detail.skills.map { ProdRoutineFiles.Skill(name: $0.name, content: $0.content) }
        return ProdRoutineFiles(versions: versions, skills: skills)
    }

    /// Saves both file texts as the next version. The gateway pauses the routine, and the caller shows that.
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        try requireCurrent()
        _ = try await gatewayRoutine {
            try await self.workspace.saveRoutine(
                id: routineId,
                currentVersion: currentVersion,
                agent: agent,
                skill: skill
            )
        }
        return try await files(routineId: routineId)
    }

    // MARK: Helpers

    /// Runs one routine call and maps the gateway's refusals to the screens' errors.
    private func gatewayRoutine<T>(_ body: () async throws -> T) async throws -> T {
        do {
            return try await body()
        } catch let error as GatewayProductivityError {
            throw GatewayRoutineMapping.productivityError(error)
        }
    }

    /// Polls a run until it is no longer running. Gives up after 30 minutes, which is longer than any run's limit.
    private func finishedRun(_ runId: String) async throws -> GatewayRoutineRunResult {
        let deadline = Date().addingTimeInterval(30 * 60)
        while true {
            let result = try await gatewayRoutine { try await self.workspace.routineRun(runId: runId) }
            if result.run.state != .running { return result }
            if Date() > deadline {
                throw ProductivityError.refused("The run is still going. Check it again later.")
            }
            try await Task.sleep(nanoseconds: runPollNanoseconds)
        }
    }
}
