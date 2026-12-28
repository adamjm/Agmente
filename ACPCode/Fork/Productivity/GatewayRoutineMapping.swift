import Foundation
import ACPClient

/// Maps the gateway's routine values to the screen shapes (plan 14.4 to 14.7; gateway/internal/server/routines.go).
/// A value the gateway did not send stays empty or nil, and the screen hides it. Nothing here adds a status, a model
/// name or a next run, and an unknown run state is never shown as done.
enum GatewayRoutineMapping {
    static func prodRoutine(_ routine: GatewayRoutine) -> ProdRoutine {
        ProdRoutine(
            id: routine.id,
            name: routine.name,
            scheduleText: RoutineScheduleWords.summary(routine.schedule),
            days: Set(routine.schedule.days.filter { (1...7).contains($0) }),
            times: routine.schedule.times,
            isEnabled: routine.enabled,
            pausedReason: routine.enabled ? nil : pausedText(routine.pausedReason),
            nextRun: routine.enabled ? routine.nextRun.flatMap(GatewayProductivityService.date) : nil,
            // The gateway sends newest first; the screens read oldest first.
            lastRuns: routine.lastRuns.reversed().compactMap { runMark($0.state) },
            problem: routine.problem.map(runFailureText),
            signInHelp: nil,
            serverIds: routine.serverIds,
            version: routine.currentVersion,
            rehearsedVersion: routine.rehearsedVersion > 0 ? routine.rehearsedVersion : nil,
            expiryHours: routine.limits.expiryHours,
            runMinutes: routine.limits.runMinutes,
            maxActions: routine.limits.maxActions,
            modelText: "",
            runner: routine.runner,
            narrow: routine.narrow.mapValues(prodRule),
            runs: routine.lastRuns.reversed().compactMap(prodRun),
            timeZone: TimeZone(identifier: routine.timezone) ?? ProdFormat.timeZone,
            schedule: routine.schedule
        )
    }

    /// A run without a mark or a readable start time is left off the week grid.
    static func prodRun(_ run: GatewayRoutineRun) -> ProdRun? {
        guard let mark = runMark(run.state), let started = GatewayProductivityService.date(run.started) else { return nil }
        return ProdRun(id: run.id, mark: mark, started: started,
                       ended: run.ended.flatMap(GatewayProductivityService.date),
                       problem: run.errorCode.map(runFailureText), sessionId: run.sessionId)
    }

    static func prodRule(_ narrow: GatewayRoutineNarrow) -> ProdRule {
        switch narrow {
        case .asks: return .asks
        case .off: return .off
        }
    }

    /// The narrowing the gateway accepts. A stored `runs` is never written, so it is dropped here.
    static func wireNarrow(_ narrow: [String: ProdRule]) -> [String: GatewayRoutineNarrow] {
        narrow.compactMapValues { rule in
            switch rule {
            case .asks: return .asks
            case .off: return .off
            case .runs: return nil
            }
        }
    }

    /// "Weekdays at 07:00", from the gateway's own days and times. Nothing is shown without both.
    static func scheduleText(days: [Int], times: [String]) -> String {
        let valid = Set(days.filter { (1...7).contains($0) })
        guard !valid.isEmpty, !times.isEmpty else { return "No schedule set" }
        return RoutineScheduleRules.text(days: valid, times: times)
    }

    /// The reason a routine is not on, in plain words. A switched-off routine with no reason is "Off".
    static func pausedText(_ reason: String?) -> String {
        switch reason {
        case "owner": return "Off. You turned it off."
        case "edited": return "Paused after an edit. Rehearse it again to turn it on."
        case "rules_changed": return "Paused because a tool choice changed. Rehearse it again to turn it on."
        default: return "Off."
        }
    }

    /// The mark for one run. Skipped and unknown runs have no mark: they are never shown as done.
    static func runMark(_ state: GatewayRoutineRunState) -> ProdRunMark? {
        switch state {
        case .running: return .running
        case .done: return .done
        case .failed: return .failed
        case .missed: return .missed
        case .skipped, .unrecognised: return nil
        }
    }

    /// Why a run did not finish, from its fixed error code. An unknown code gets the generic sentence.
    static func runFailureText(_ code: String) -> String {
        switch code {
        case "schedule_invalid": return "The schedule can't be read. Change it to run again."
        case "session_refused": return "The agent would not start the session."
        case "time_limit": return "The run hit its time limit."
        case "no_proxy": return "The run was not set up with the workspace tools."
        case "store": return "The gateway could not save the run."
        case "prompt_refused": return "The agent refused the prompt."
        case "no_answer": return "The agent gave no answer."
        case "agent_error": return "The agent reported an error."
        case "cancelled": return "The run was cancelled."
        case "not_finished": return "The run did not finish."
        case "gateway_restart": return "The gateway restarted during the run."
        case "capacity": return "The gateway had no free slot for the run."
        default: return "The run failed."
        }
    }

    /// The text for a gateway refusal. A reason the app does not know keeps the gateway's own message.
    static func productivityError(_ error: GatewayProductivityError) -> ProductivityError {
        switch error {
        case .notAvailable: return .unavailable
        case .notFullScope: return .refused("This connection may not change routines.")
        case .staleRevision: return .staleVersion
        case .disconnected: return .offline
        case .invalidResponse: return .refused("Unexpected answer from the gateway. Reload and try again.")
        case .rpc(_, let message, let reason):
            switch reason {
            case "stale_version": return .staleVersion
            case "not_rehearsed": return .notRehearsed
            case "unknown_routine", "unknown_run", "unknown_version": return .notFound
            case "run_open": return .refused("A run is still open. Wait for it to end, then try again.")
            case "capacity": return .refused("The gateway has no free slot for a run. Try again later.")
            case "no_workspace": return .refused("The gateway has no workspace folder yet.")
            case "version_unreadable": return .refused("A saved version of this routine can't be read.")
            case "unknown_server": return .refused("A server in this routine is no longer on the gateway.")
            case "unknown_tool": return .refused("A tool in this routine is no longer on its server.")
            case "widens_rules": return .refused("A routine can only make a tool stricter, not looser.")
            case "too_large": return .refused("A file is over 64 KiB. Shorten it to save.")
            case "draft_failed": return .refused("The routine wasn't drafted. Your text is still here.")
            case "draft_open": return .refused("A routine is already being drafted. Wait for it, or cancel it.")
            case "session_busy": return .refused("That session is busy. Wait for its turn to end.")
            case "unknown_session", "wrong_session": return .refused("That session can't be used to draft a routine.")
            case "unknown_template": return .refused("That template is no longer on the gateway.")
            default: return .refused(message.isEmpty ? "The gateway refused this. Reload and try again." : message)
            }
        default: return .refused(error.message)
        }
    }
}
