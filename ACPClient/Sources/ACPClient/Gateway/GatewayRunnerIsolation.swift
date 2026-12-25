import Foundation
import ACP

// How well a runner is cut off from the Mac (D-167, FR-102). The gateway reports `isolation` per runner in
// `initialize`: "none", "sandbox", "container", "vm", or "unknown". Unknown or missing values show nothing.

/// The isolation level of one runner, least to most isolated, for display and comparison.
public enum GatewayIsolationLevel: String, Equatable, Hashable, Sendable, Comparable {
    case unisolated = "none"
    case sandbox
    case container
    case vm

    /// Nil for a value this app does not know. Such a runner is not named with a level.
    public init?(wire: String?) {
        guard let wire, let level = GatewayIsolationLevel(rawValue: wire) else { return nil }
        self = level
    }

    /// The words shown beside a runner. Nil only for a value the app does not know.
    public var label: String {
        switch self {
        case .unisolated: return "No isolation: runs as you on the computer"
        case .sandbox: return "Sandbox"
        case .container: return "Container"
        case .vm: return "Virtual machine"
        }
    }

    /// Less isolated sorts first, so `min` is the level that sets a project's real protection.
    private var rank: Int {
        switch self {
        case .unisolated: return 0
        case .sandbox: return 1
        case .container: return 2
        case .vm: return 3
        }
    }

    public static func < (lhs: GatewayIsolationLevel, rhs: GatewayIsolationLevel) -> Bool { lhs.rank < rhs.rank }
}

public enum GatewayRunnerIsolation {
    /// The line shown when a project's runners do not all have the same level (D-167).
    public static let sharedFilesNote = "Agents in one project share its files, so the least isolated one sets the real protection."

    /// The note for a project whose runners differ in level. Unknown levels are not counted. Nil when fewer than
    /// two known levels are present.
    public static func projectNote(levels: [GatewayIsolationLevel?]) -> String? {
        let known = Set(levels.compactMap { $0 })
        return known.count > 1 ? sharedFilesNote : nil
    }

    /// The least isolated known level among `levels`, which sets a project's protection. Nil when none is known.
    public static func weakest(_ levels: [GatewayIsolationLevel?]) -> GatewayIsolationLevel? {
        levels.compactMap { $0 }.min()
    }
}

public enum GatewayHarnessText {
    /// The plain sentence for a refusal of a runner that has no current safety record (D-164). Nil for any other reason.
    public static func plain(reason: String?) -> String? {
        reason == "harness_not_proved" ? "This agent has not passed its safety check on the computer yet." : nil
    }
}

/// Words for a routine's schedule, read from the gateway's stored form. Pure, so the review screen and tests share it.
public enum GatewayScheduleWords {
    private static let dayNames = [1: "Mon", 2: "Tue", 3: "Wed", 4: "Thu", 5: "Fri", 6: "Sat", 7: "Sun"]

    /// Nil when the value is not a schedule this app can read.
    public static func describe(_ schedule: ACP.Value?) -> String? {
        guard let schedule, schedule.objectValue != nil else { return nil }
        let kind = schedule["kind"]?.stringValue ?? "weekly"
        let days = (schedule["days"]?.arrayValue ?? []).compactMap(\.intValue).sorted()
        let dayText = daysText(days)
        switch kind {
        case "weekly":
            let times = (schedule["times"]?.arrayValue ?? []).compactMap(\.stringValue)
            guard !times.isEmpty else { return nil }
            return "\(dayText) at \(times.joined(separator: ", "))"
        case "interval":
            guard let every = schedule["everyMinutes"]?.intValue,
                  let from = schedule["from"]?.stringValue, let to = schedule["to"]?.stringValue else { return nil }
            return "Every \(every) minutes from \(from) to \(to), \(dayText)"
        case "monthly":
            let monthDays = (schedule["monthDays"]?.arrayValue ?? []).compactMap(\.intValue)
            let times = (schedule["times"]?.arrayValue ?? []).compactMap(\.stringValue)
            guard !monthDays.isEmpty, !times.isEmpty else { return nil }
            let dates = monthDays.map { $0 == -1 ? "the last day" : "day \($0)" }.joined(separator: ", ")
            return "On \(dates) at \(times.joined(separator: ", "))"
        case "once":
            guard let date = schedule["date"]?.stringValue, let time = schedule["time"]?.stringValue else { return nil }
            return "Once on \(date) at \(time)"
        default:
            return nil
        }
    }

    private static func daysText(_ days: [Int]) -> String {
        if days.isEmpty || Set(days).count == 7 { return "every day" }
        return days.compactMap { dayNames[$0] }.joined(separator: ", ")
    }
}
