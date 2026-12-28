import ACPClient
import Foundation

// Builder: review (docs/design/productivity-area-plan.md, 6.10). A routine may only narrow a tool's
// global rule: never widen it. Narrowing is held in memory here because `ProdRoutine` has no field
// for it and `ProductivityService` has no method that stores it (see the report).

/// Rule order and narrowing. Runs is the least strict rule, Off the most.
enum RoutineToolRules {
    private static func strictness(_ rule: ProdRule) -> Int {
        switch rule {
        case .runs: return 0
        case .asks: return 1
        case .off: return 2
        }
    }

    /// The key of one tool in a routine's narrowing map.
    static func key(serverId: String, tool: String) -> String {
        "\(serverId)/\(tool)"
    }

    /// The rules a routine may choose instead of the global one: only stricter ones.
    static func stricterChoices(global: ProdRule) -> [ProdRule] {
        ProdRule.allCases.filter { strictness($0) > strictness(global) }
    }

    static func isNarrowing(global: ProdRule, to chosen: ProdRule) -> Bool {
        strictness(chosen) > strictness(global)
    }

    /// The rule that applies: the stricter of the global rule and the routine's own. A looser
    /// routine rule is ignored, so no input can widen a rule.
    static func effective(global: ProdRule, narrowed: ProdRule?) -> ProdRule {
        guard let narrowed, isNarrowing(global: global, to: narrowed) else { return global }
        return narrowed
    }
}

extension ProdRule {
    /// A glyph for each rule, so the rule never rests on colour alone.
    var routineGlyph: String {
        switch self {
        case .runs: return "checkmark.circle"
        case .asks: return "exclamationmark.circle"
        case .off: return "nosign"
        }
    }
}

/// Schedule text, validation and the next-run wording.
enum RoutineScheduleRules {
    static let maxTimes = 4
    static let allWeek: Set<Int> = Set(1...7)
    static let weekdays: Set<Int> = Set(1...5)

    static func isValidTime(_ text: String) -> Bool {
        let parts = text.split(separator: ":", omittingEmptySubsequences: false)
        guard parts.count == 2, parts[0].count == 2, parts[1].count == 2,
              parts.allSatisfy({ $0.allSatisfy { $0.isASCII && $0.isNumber } }),
              let hour = Int(parts[0]), let minute = Int(parts[1]) else { return false }
        return (0...23).contains(hour) && (0...59).contains(minute)
    }

    static func isValid(days: Set<Int>, times: [String]) -> Bool {
        !days.isEmpty
            && days.allSatisfy { (1...7).contains($0) }
            && !times.isEmpty
            && times.count <= maxTimes
            && times.allSatisfy(isValidTime)
            && Set(times).count == times.count
    }

    /// Sorted and without repeats.
    static func normalized(_ times: [String]) -> [String] {
        Array(Set(times)).sorted()
    }

    /// Day numbers run 1 (Monday) to 7 (Sunday), as `ProdRoutine.days`.
    static func dayName(_ day: Int, calendar: Calendar = .current) -> String {
        let symbols = calendar.weekdaySymbols
        return symbols[day == 7 ? 0 : day]
    }

    static func text(days: Set<Int>, times: [String]) -> String {
        let dayPart: String
        if days == weekdays {
            dayPart = "Weekdays"
        } else if days == allWeek {
            dayPart = "Every day"
        } else {
            dayPart = days.sorted().map { dayName($0) }.joined(separator: ", ")
        }
        return "\(dayPart) at \(times.joined(separator: " and "))"
    }

    /// The calendar the schedule editor holds its times in. A time there is only a wall clock in the routine's
    /// zone, not an instant, so it is kept in GMT on a fixed date: no DST gap can move or refuse it.
    static var editorCalendar: Calendar {
        var calendar = Calendar(identifier: .gregorian)
        calendar.locale = .current
        calendar.timeZone = TimeZone(secondsFromGMT: 0) ?? .gmt
        return calendar
    }

    static func date(for time: String) -> Date? {
        guard isValidTime(time) else { return nil }
        let parts = time.split(separator: ":")
        guard let hour = Int(parts[0]), let minute = Int(parts[1]) else { return nil }
        return editorCalendar.date(from: DateComponents(year: 2001, month: 1, day: 15, hour: hour, minute: minute))
    }

    static func string(for date: Date) -> String {
        let parts = editorCalendar.dateComponents([.hour, .minute], from: date)
        func two(_ value: Int?) -> String {
            let number = value ?? 0
            return number < 10 ? "0\(number)" : "\(number)"
        }
        return "\(two(parts.hour)):\(two(parts.minute))"
    }

    static func nextRunText(_ nextRun: Date?, now: Date, zone: TimeZone = .current) -> String {
        guard let nextRun else { return "No next run set" }
        let calendar = ProdFormat.calendar(in: zone)
        let startToday = calendar.startOfDay(for: now)
        let tomorrow = calendar.date(byAdding: .day, value: 1, to: startToday)
        let when: String
        if calendar.isDate(nextRun, inSameDayAs: now) {
            when = "today"
        } else if let tomorrow, calendar.isDate(nextRun, inSameDayAs: tomorrow) {
            when = "tomorrow"
        } else {
            when = "on " + ProdFormat.format(nextRun, .dateTime.weekday(.wide), in: zone)
        }
        let zoneNote = ProdFormat.isPhoneZone(zone) ? "" : ", in \(ProdFormat.zoneName(zone)) time"
        return "Next run \(when)\(zoneNote)"
    }
}

@MainActor
final class RoutineReviewModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        case ready
        case failed(String)
    }

    /// One tool as this routine sees it, with the rule that applies.
    struct ToolRow: Identifiable, Equatable {
        let serverId: String
        let serverName: String
        let tool: ProdTool
        let effective: ProdRule
        var id: String { RoutineToolRules.key(serverId: serverId, tool: tool.name) }
    }

    /// Fixed text: there is no web tool, and a tool added later is Off until someone sets it.
    static let fixedNeverText = "browse the web, use a tool added later"
    /// App-side bounds for the limit steppers. The gateway's own bounds are not in the service.
    static let expiryHoursRange = 1...48
    static let runMinutesRange = 1...60
    static let maxActionsRange = 1...50

    @Published private(set) var phase: Phase = .loading
    /// The workspace agent that can run commands, or nil until the gateway has said (fix 1).
    @Published private(set) var shellRunnerId: String?
    @Published private(set) var routine: ProdRoutine?
    @Published private(set) var servers: [ProdServer] = []
    @Published private(set) var isSaving = false
    @Published private(set) var saveMessage: String?
    /// The outcome of the last "Run now", in plain words. Nil until one is asked for.
    @Published private(set) var runMessage: String?
    @Published private(set) var isStartingRun = false

    let routineId: String
    private let service: any ProductivityService
    private let gate: any ProductivityGate

    init(service: any ProductivityService, routineId: String, gate: any ProductivityGate = BiometricProductivityGate()) {
        self.service = service
        self.routineId = routineId
        self.gate = gate
    }

    /// A reload keeps the content on screen, so coming back from a pushed screen does not blank it.
    /// Reads which agent runs commands, so the menu can name it. Missing answer: nil, and no agent is named.
    func loadShellRunner() async {
        shellRunnerId = try? await (service as? GatewayProductivityService)?.workspaceRunners().shell
    }

    func load() async {
        if routine == nil { phase = .loading }
        do {
            let loaded = try await service.routine(id: routineId)
            let all = try await service.toolsServers().map(\.server)
            routine = loaded
            servers = all
            phase = .ready
        } catch {
            if routine == nil {
                phase = .failed(RoutineErrorText.text(error))
            } else {
                saveMessage = RoutineErrorText.text(error)
            }
        }
    }

    var routineServers: [ProdServer] {
        guard let routine else { return [] }
        return servers.filter { routine.serverIds.contains($0.id) }
    }

    /// Every tool of the servers this routine uses, computed (not a fixed number, plan section 12).
    var toolCount: Int {
        routineServers.reduce(0) { $0 + $1.tools.count }
    }

    var toolRows: [ToolRow] {
        routineServers.flatMap { server in
            server.tools.map { tool in
                let key = RoutineToolRules.key(serverId: server.id, tool: tool.name)
                return ToolRow(
                    serverId: server.id,
                    serverName: server.name,
                    tool: tool,
                    effective: RoutineToolRules.effective(global: tool.rule, narrowed: routine?.narrow[key])
                )
            }
        }
    }

    func rows(_ rule: ProdRule) -> [ToolRow] {
        toolRows.filter { $0.effective == rule }
    }

    /// Saves a stricter rule for one tool. The gateway keeps it and pauses the routine until it is rehearsed again.
    /// Returns false, and saves nothing, for a rule that is not stricter than the one that applies now: a routine's
    /// rule cannot be loosened or removed here.
    @discardableResult
    func narrow(_ row: ToolRow, to rule: ProdRule) async -> Bool {
        guard RoutineToolRules.isNarrowing(global: row.effective, to: rule) else { return false }
        return await save { updated in updated.narrow[row.id] = rule }
    }

    /// Only a routine whose current version has been rehearsed can run now. The gateway refuses it otherwise.
    var canRunNow: Bool {
        guard let routine, !isStartingRun else { return false }
        return routine.rehearsedVersion == routine.version
    }

    var runHint: String {
        canRunNow
            ? "Runs the saved version once, now, with the limits above."
            : "Rehearse this version first. Then you can run it now."
    }

    /// Runs the current version once and shows how it ended. Nothing here approves anything.
    func runNow() async {
        guard canRunNow, let routineId = routine?.id else { return }
        isStartingRun = true
        runMessage = nil
        defer { isStartingRun = false }
        do {
            runMessage = try await service.runNow(routineId: routineId).message
        } catch {
            runMessage = RoutineErrorText.text(error)
        }
    }

    var warnings: [String] {
        routineServers.compactMap { server in
            if !server.isReachable { return "\(server.name) didn't answer. You can still rehearse." }
            if server.toReview > 0 {
                return "\(server.name) has \(server.toReview) \(server.toReview == 1 ? "tool" : "tools") to review."
            }
            return nil
        }
    }

    var nextRunText: String {
        RoutineScheduleRules.nextRunText(routine?.nextRun, now: Date(), zone: routine?.timeZone ?? .current)
    }

    /// The "Mail text isn't sent to a cloud model" line shows only for a model on this Mac. The
    /// service gives only a display name, so the check reads that name (see the report).
    var isLocalModel: Bool {
        routine?.modelText.localizedCaseInsensitiveContains("on your Mac") ?? false
    }

    func saveSchedule(days: Set<Int>, times: [String]) async -> Bool {
        let sorted = RoutineScheduleRules.normalized(times)
        guard RoutineScheduleRules.isValid(days: days, times: times) else {
            saveMessage = "Choose at least one day, and up to four different times."
            return false
        }
        return await saveSchedule(GatewayRoutineSchedule(days: days.sorted(), times: sorted))
    }

    /// Saves a schedule of any kind (D-169). The kind's own problem is shown and nothing is sent.
    func saveSchedule(_ schedule: GatewayRoutineSchedule) async -> Bool {
        if let problem = RoutineScheduleWords.problem(schedule) {
            saveMessage = problem
            return false
        }
        return await save { updated in
            updated.schedule = schedule
            updated.days = Set(schedule.days.filter { (1...7).contains($0) })
            updated.times = schedule.times
            updated.scheduleText = RoutineScheduleWords.summary(schedule)
        }
    }

    /// Saves the routine's runner (nil keeps the gateway's default). A new version, like any other save.
    func saveRunner(_ id: String?) async -> Bool {
        await save { $0.runner = id }
    }

    func saveLimits(expiryHours: Int, runMinutes: Int, maxActions: Int) async -> Bool {
        guard Self.expiryHoursRange.contains(expiryHours),
              Self.runMinutesRange.contains(runMinutes),
              Self.maxActionsRange.contains(maxActions) else { return false }
        return await save { updated in
            updated.expiryHours = expiryHours
            updated.runMinutes = runMinutes
            updated.maxActions = maxActions
        }
    }

    /// The change is made to a freshly read routine, so a save never writes back an old enabled
    /// state or version (a file edit or "Turn on" may have happened since the load).
    private func save(_ change: (inout ProdRoutine) -> Void) async -> Bool {
        guard routine != nil, !isSaving else { return false }
        isSaving = true
        saveMessage = nil
        defer { isSaving = false }
        guard await gate.confirm(reason: "Change this routine") else {
            saveMessage = "Face ID didn't confirm. Nothing was saved."
            return false
        }
        do {
            var updated = try await service.routine(id: routineId)
            change(&updated)
            routine = try await service.saveRoutine(updated)
            return true
        } catch {
            saveMessage = RoutineErrorText.text(error)
            // The routine changed elsewhere: show the version that is saved now, not the one this screen had.
            if error as? ProductivityError == .staleVersion { await load() }
            return false
        }
    }
}
