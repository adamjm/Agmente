import Foundation

// Pure layout rules for the iPad screens (plan 6.16 to 6.18). The views only render these.

/// The day timeline: 08:00 to 18:00, grown to fit, with overlapping events side by side.
enum DayTimelineLayout {
    static let minimumMinutes = 30

    struct Block: Identifiable, Equatable {
        var event: ProdEvent
        /// Minutes after midnight.
        var startMinute: Int
        var endMinute: Int
        var lane: Int
        var lanes: Int
        var id: String { event.id }
    }

    static func hours(events: [ProdEvent], calendar: Calendar) -> ClosedRange<Int> {
        var first = 8
        var last = 18
        for block in blocks(events: events, calendar: calendar) {
            first = min(first, block.startMinute / 60)
            last = max(last, (block.endMinute + 59) / 60)
        }
        return first...min(last, 24)
    }

    static func blocks(events: [ProdEvent], calendar: Calendar) -> [Block] {
        var timed = events.filter { !$0.isAllDay }.map { event -> Block in
            let day = calendar.startOfDay(for: event.start)
            let start = Int(event.start.timeIntervalSince(day) / 60)
            let end = max(Int(event.end.timeIntervalSince(day) / 60), start + minimumMinutes)
            return Block(event: event, startMinute: start, endMinute: min(end, 24 * 60), lane: 0, lanes: 1)
        }
        timed.sort { ($0.startMinute, $0.endMinute, $0.event.id) < ($1.startMinute, $1.endMinute, $1.event.id) }

        // Events that touch through overlaps form one cluster, and share its number of lanes.
        var result: [Block] = []
        var cluster: [Block] = []
        var laneEnds: [Int] = []
        var clusterEnd = 0
        func close() {
            result += cluster.map { block in
                var block = block
                block.lanes = laneEnds.count
                return block
            }
            cluster = []
            laneEnds = []
        }
        for var block in timed {
            if block.startMinute >= clusterEnd { close() }
            if let free = laneEnds.firstIndex(where: { $0 <= block.startMinute }) {
                block.lane = free
                laneEnds[free] = block.endMinute
            } else {
                block.lane = laneEnds.count
                laneEnds.append(block.endMinute)
            }
            clusterEnd = max(clusterEnd, block.endMinute)
            cluster.append(block)
        }
        close()
        return result
    }
}

/// Upcoming as day columns: as many as fit, from three to seven.
enum UpcomingColumns {
    static let columnWidth: Double = 160

    static func count(width: Double) -> Int {
        min(7, max(3, Int(width / columnWidth)))
    }
}

/// The routine week grid, Monday to Sunday.
enum RoutineWeek {
    enum Cell: Equatable {
        case empty
        case run(ProdRunMark, id: String)
        case planned(String)
    }

    /// The calendar a routine's runs and slots are read in: the routine's own zone.
    static func calendar(for routine: ProdRoutine) -> Calendar {
        ProdFormat.calendar(in: routine.timeZone)
    }

    /// The zone the column headers are read in. The gateway schedules every routine in its one configured
    /// zone, so this is normally the zone of all rows.
    static func headerZone(_ routines: [ProdRoutine]) -> TimeZone {
        routines.first?.timeZone ?? ProdFormat.timeZone
    }

    /// The start, in `target`, of the calendar date that `column` has in `source`. A column is a date, not an
    /// instant, so every row's cell under it is that date in the row's own zone.
    static func day(matching column: Date, from source: Calendar, in target: Calendar) -> Date {
        var parts = source.dateComponents([.era, .year, .month, .day], from: column)
        parts.hour = 12
        return target.date(from: parts).map { target.startOfDay(for: $0) } ?? column
    }

    static func days(containing date: Date, calendar: Calendar) -> [Date] {
        let today = calendar.startOfDay(for: date)
        let back = isoWeekday(today, calendar: calendar) - 1
        return (0..<7).compactMap { calendar.date(byAdding: .day, value: $0 - back, to: today) }
    }

    /// 1 = Monday ... 7 = Sunday.
    static func isoWeekday(_ date: Date, calendar: Calendar) -> Int {
        (calendar.component(.weekday, from: date) + 5) % 7 + 1
    }

    /// The worst run of the day. A day without a run shows the first time still to come, if one is planned.
    static func cell(_ routine: ProdRoutine, day: Date, now: Date, calendar: Calendar) -> Cell {
        let order: [ProdRunMark] = [.failed, .needsApproval, .running, .missed, .done]
        let runs = routine.runs.filter { calendar.isDate($0.started, inSameDayAs: day) }
        if let worst = runs.min(by: { (order.firstIndex(of: $0.mark) ?? 0) < (order.firstIndex(of: $1.mark) ?? 0) }) {
            return .run(worst.mark, id: worst.id)
        }
        guard routine.isEnabled, routine.days.contains(isoWeekday(day, calendar: calendar)) else { return .empty }
        let times = routine.times.sorted()
        let today = calendar.startOfDay(for: now)
        if day > today { return times.first.map(Cell.planned) ?? .empty }
        guard day == today else { return .empty }
        let clock = calendar.component(.hour, from: now) * 60 + calendar.component(.minute, from: now)
        let next = times.first { time in
            let parts = time.split(separator: ":").compactMap { Int($0) }
            return parts.count == 2 && parts[0] * 60 + parts[1] > clock
        }
        return next.map(Cell.planned) ?? .empty
    }
}
