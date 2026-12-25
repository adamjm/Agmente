import Foundation
import ACPClient

// The words for a routine's schedule, whatever its kind (D-169). Pure: the editor, the list and the week grid use it.
// A kind this app does not know is shown as "Set on the Mac", never as a guess.
enum RoutineScheduleWords {
    static let unknownText = "Set on the Mac"
    static let intervalMinutes = 15...1440
    static let monthDayRange = 1...31

    /// One line for the routine's row, for example "Every 2 hours from 08:00 to 18:00, weekdays".
    static func summary(_ schedule: GatewayRoutineSchedule) -> String {
        switch schedule.kind {
        case .weekly:
            let days = Set(schedule.days.filter { (1...7).contains($0) })
            guard !days.isEmpty, !schedule.times.isEmpty else { return "No schedule set" }
            return RoutineScheduleRules.text(days: days, times: schedule.times)
        case .interval:
            return "Every \(everyText(schedule.everyMinutes)) from \(schedule.from) to \(schedule.to), \(daysText(schedule.days))"
        case .monthly:
            return "On \(monthDaysText(schedule.monthDays)) at \(schedule.times.joined(separator: " and "))"
        case .once:
            return "Once on \(schedule.date) at \(schedule.time)"
        case .unknown:
            return unknownText
        }
    }

    /// One sentence that says in words what the schedule means. Shown under the editor's fields.
    static func meaning(_ schedule: GatewayRoutineSchedule) -> String {
        switch schedule.kind {
        case .weekly:
            return "It runs at each of these times on the days you choose."
        case .interval:
            return "It runs every \(everyText(schedule.everyMinutes)) between \(schedule.from) and \(schedule.to) on \(daysText(schedule.days).lowercased())."
        case .monthly:
            return "It runs on \(monthDaysText(schedule.monthDays)) of each month. A month with no such day skips it."
        case .once:
            return "It runs one time, on \(schedule.date) at \(schedule.time), then turns itself off."
        case .unknown:
            return "This schedule was set on the Mac. Change it there."
        }
    }

    /// Why a kind's fields cannot be saved, or nil when they can.
    static func problem(_ schedule: GatewayRoutineSchedule) -> String? {
        switch schedule.kind {
        case .weekly:
            return nil
        case .interval:
            if !intervalMinutes.contains(schedule.everyMinutes) { return "Choose a gap of 15 minutes to a day." }
            if schedule.days.isEmpty { return "Choose at least one day." }
            if !RoutineScheduleRules.isValidTime(schedule.from) || !RoutineScheduleRules.isValidTime(schedule.to) {
                return "Set a start and an end time."
            }
            if schedule.from >= schedule.to { return "The end time must be after the start time." }
            return nil
        case .monthly:
            if schedule.monthDays.isEmpty { return "Choose at least one day of the month." }
            if !schedule.monthDays.allSatisfy({ monthDayRange.contains($0) || $0 == -1 }) {
                return "A day of the month is 1 to 31, or the last day."
            }
            if schedule.times.isEmpty { return "Add at least one time." }
            return nil
        case .once:
            if !isDate(schedule.date) { return "Choose a date." }
            if !RoutineScheduleRules.isValidTime(schedule.time) { return "Choose a time." }
            return nil
        case .unknown:
            return "This schedule was set on the Mac. Change it there."
        }
    }

    static func everyText(_ minutes: Int) -> String {
        if minutes % 60 == 0 {
            let hours = minutes / 60
            return hours == 1 ? "hour" : "\(hours) hours"
        }
        return "\(minutes) minutes"
    }

    static func daysText(_ days: [Int]) -> String {
        let set = Set(days.filter { (1...7).contains($0) })
        if set == RoutineScheduleRules.weekdays { return "Weekdays" }
        if set == RoutineScheduleRules.allWeek { return "Every day" }
        if set.isEmpty { return "no days chosen" }
        return set.sorted().map { RoutineScheduleRules.dayName($0) }.joined(separator: ", ")
    }

    static func monthDaysText(_ days: [Int]) -> String {
        let parts = days.sorted { ($0 == -1 ? 99 : $0) < ($1 == -1 ? 99 : $1) }.map { $0 == -1 ? "the last day" : "day \($0)" }
        if parts.isEmpty { return "no days chosen" }
        if parts.count == 1 { return parts[0] }
        return parts.dropLast().joined(separator: ", ") + " and " + parts[parts.count - 1]
    }

    /// A calendar date as YYYY-MM-DD that exists.
    static func isDate(_ text: String) -> Bool {
        let parts = text.split(separator: "-", omittingEmptySubsequences: false)
        guard parts.count == 3, parts[0].count == 4, parts[1].count == 2, parts[2].count == 2,
              let year = Int(parts[0]), let month = Int(parts[1]), let day = Int(parts[2]) else { return false }
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0) ?? .gmt
        guard let date = calendar.date(from: DateComponents(year: year, month: month, day: day)) else { return false }
        let back = calendar.dateComponents([.year, .month, .day], from: date)
        return back.year == year && back.month == month && back.day == day
    }
}
