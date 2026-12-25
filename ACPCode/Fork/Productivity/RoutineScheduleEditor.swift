import SwiftUI
import ACPClient

// Builder: schedule editor, opened from the review (docs/design/productivity-area-plan.md, 6.10; D-169).
// A picker chooses the kind: weekly, every few hours, monthly or once. Each kind has its own fields, and a sentence
// says what the schedule means. A kind this app does not know can be read but not changed here.

struct RoutineScheduleEditor: View {
    typealias Save = (GatewayRoutineSchedule) async -> Bool

    /// The kinds the editor can make. An unknown kind from the gateway is shown, not offered.
    private static let choices: [GatewayScheduleKind] = [.weekly, .interval, .monthly, .once]
    private static let intervalChoices: [Int] = [15, 30, 60, 120, 180, 240, 360, 720, 1440]

    @Environment(\.dismiss) private var dismiss
    /// Each row has its own identity: a binding by index crashes when a row is deleted.
    private struct TimeRow: Identifiable {
        let id = UUID()
        var date: Date
    }

    @State private var kind: GatewayScheduleKind
    @State private var days: Set<Int>
    @State private var times: [TimeRow]
    @State private var everyMinutes: Int
    @State private var fromDate: Date
    @State private var toDate: Date
    @State private var monthDays: Set<Int>
    @State private var onceDate: Date
    @State private var onceTime: Date
    @State private var isSaving = false
    @State private var message: String?
    private let unknown: GatewayRoutineSchedule?
    private let onSave: Save
    /// The routine's zone. The times are wall-clock times there.
    private let zone: TimeZone

    init(routine: ProdRoutine, onSave: @escaping Save) {
        let schedule = routine.schedule
        let start = schedule ?? GatewayRoutineSchedule(days: routine.days.sorted(), times: routine.times)
        self.zone = routine.timeZone
        self.onSave = onSave
        self.unknown = { if case .unknown = start.kind { return start } else { return nil } }()
        let clock = { (text: String, fallback: String) in RoutineScheduleRules.date(for: text) ?? RoutineScheduleRules.date(for: fallback) ?? Date() }
        _kind = State(initialValue: start.kind)
        _days = State(initialValue: Set(start.days.filter { (1...7).contains($0) }))
        _times = State(initialValue: start.times.compactMap { RoutineScheduleRules.date(for: $0).map { TimeRow(date: $0) } })
        _everyMinutes = State(initialValue: start.everyMinutes > 0 ? start.everyMinutes : 120)
        _fromDate = State(initialValue: clock(start.from, "08:00"))
        _toDate = State(initialValue: clock(start.to, "18:00"))
        _monthDays = State(initialValue: Set(start.monthDays))
        _onceDate = State(initialValue: RoutineScheduleWords.isDate(start.date) ? Self.dateOnly(start.date) : Self.today(in: routine.timeZone))
        _onceTime = State(initialValue: clock(start.time, "09:00"))
    }

    /// Today where the routine runs, as the editor's own calendar shows it. The phone's "now" can be another day there.
    static func today(in zone: TimeZone, now: Date = Date()) -> Date {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = zone
        let parts = calendar.dateComponents([.year, .month, .day], from: now)
        return RoutineScheduleRules.editorCalendar.date(from: parts) ?? now
    }

    /// The gaps offered, with the routine's own one when it was set on the Mac to something else.
    static func gaps(including minutes: Int) -> [Int] {
        intervalChoices.contains(minutes) ? intervalChoices : (intervalChoices + [minutes]).sorted()
    }

    private var timeStrings: [String] {
        times.map { RoutineScheduleRules.string(for: $0.date) }
    }

    /// The schedule the fields describe now.
    private var draft: GatewayRoutineSchedule {
        switch kind {
        case .interval:
            return GatewayRoutineSchedule(interval: everyMinutes, days: days.sorted(),
                                          from: RoutineScheduleRules.string(for: fromDate),
                                          to: RoutineScheduleRules.string(for: toDate))
        case .monthly:
            return GatewayRoutineSchedule(monthDays: monthDays.sorted(), times: RoutineScheduleRules.normalized(timeStrings))
        case .once:
            return GatewayRoutineSchedule(date: Self.dateText(onceDate), time: RoutineScheduleRules.string(for: onceTime))
        case .weekly, .unknown:
            return GatewayRoutineSchedule(days: days.sorted(), times: RoutineScheduleRules.normalized(timeStrings))
        }
    }

    /// Why Save is off.
    private var problem: String? {
        if unknown != nil { return "This schedule was set on the Mac. Change it there." }
        if kind == .weekly {
            if days.isEmpty { return "Choose at least one day." }
            if times.isEmpty { return "Add at least one time." }
            if Set(timeStrings).count != timeStrings.count { return "Two of the times are the same." }
            return nil
        }
        if kind == .monthly, times.isEmpty { return "Add at least one time." }
        return RoutineScheduleWords.problem(draft)
    }

    private var canSave: Bool {
        !isSaving && problem == nil
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Picker("How often", selection: $kind) {
                        ForEach(Self.choices, id: \.self) { choice in
                            Text(Self.kindName(choice)).tag(choice)
                        }
                        if case .unknown = kind {
                            Text("Set on the Mac").tag(kind)
                        }
                    }
                    .disabled(unknown != nil)
                } footer: {
                    Text(RoutineScheduleWords.meaning(unknown ?? draft))
                }

                switch kind {
                case .interval: intervalFields
                case .monthly: monthlyFields
                case .once: onceFields
                case .weekly, .unknown: weeklyFields
                }

                if let message = problem ?? message {
                    Section {
                        Label(message, systemImage: "exclamationmark.triangle")
                    }
                }
            }
            .forkPage()
            .navigationTitle("Schedule")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") { save() }
                        .disabled(!canSave)
                }
            }
        }
    }

    @ViewBuilder private var weeklyFields: some View {
        daysSection
        timesSection(title: "Times, up to \(RoutineScheduleRules.maxTimes)")
    }

    @ViewBuilder private var intervalFields: some View {
        Section {
            Picker("Every", selection: $everyMinutes) {
                ForEach(Self.gaps(including: everyMinutes), id: \.self) { minutes in
                    Text(RoutineScheduleWords.everyText(minutes).capitalized).tag(minutes)
                }
            }
            DatePicker("From", selection: $fromDate, displayedComponents: .hourAndMinute)
                .environment(\.calendar, RoutineScheduleRules.editorCalendar)
                .environment(\.timeZone, RoutineScheduleRules.editorCalendar.timeZone)
            DatePicker("Until", selection: $toDate, displayedComponents: .hourAndMinute)
                .environment(\.calendar, RoutineScheduleRules.editorCalendar)
                .environment(\.timeZone, RoutineScheduleRules.editorCalendar.timeZone)
        } header: {
            Text("Every few hours")
        }
        daysSection
    }

    @ViewBuilder private var monthlyFields: some View {
        Section {
            ForEach(1...31, id: \.self) { day in
                Toggle("Day \(day)", isOn: Binding(
                    get: { monthDays.contains(day) },
                    set: { isOn in if isOn { monthDays.insert(day) } else { monthDays.remove(day) } }
                ))
                .tint(ForkColor.buttonPrimary)
            }
            Toggle("The last day of the month", isOn: Binding(
                get: { monthDays.contains(-1) },
                set: { isOn in if isOn { monthDays.insert(-1) } else { monthDays.remove(-1) } }
            ))
            .tint(ForkColor.buttonPrimary)
        } header: {
            Text("Days of the month")
        }
        timesSection(title: "Times, up to \(RoutineScheduleRules.maxTimes)")
    }

    @ViewBuilder private var onceFields: some View {
        Section {
            DatePicker("Date", selection: $onceDate, displayedComponents: .date)
                .environment(\.calendar, RoutineScheduleRules.editorCalendar)
                .environment(\.timeZone, RoutineScheduleRules.editorCalendar.timeZone)
            DatePicker("Time", selection: $onceTime, displayedComponents: .hourAndMinute)
                .environment(\.calendar, RoutineScheduleRules.editorCalendar)
                .environment(\.timeZone, RoutineScheduleRules.editorCalendar.timeZone)
        } header: {
            Text("Once")
        } footer: {
            Text("The routine turns itself off after this run.")
        }
    }

    private var daysSection: some View {
        Section {
            ForEach(1...7, id: \.self) { day in
                Toggle(RoutineScheduleRules.dayName(day), isOn: Binding(
                    get: { days.contains(day) },
                    set: { isOn in
                        if isOn { days.insert(day) } else { days.remove(day) }
                    }
                ))
                .tint(ForkColor.buttonPrimary)
            }
        } header: {
            Text("Days")
        }
    }

    private func timesSection(title: String) -> some View {
        Section {
            ForEach($times) { $time in
                DatePicker("Time", selection: $time.date, displayedComponents: .hourAndMinute)
                    .environment(\.calendar, RoutineScheduleRules.editorCalendar)
                    .environment(\.timeZone, RoutineScheduleRules.editorCalendar.timeZone)
            }
            .onDelete { offsets in
                times.remove(atOffsets: offsets)
            }
            if times.count < RoutineScheduleRules.maxTimes {
                Button("Add a time") {
                    times.append(TimeRow(date: RoutineScheduleRules.date(for: "07:00") ?? Date()))
                }
                .forkHitTarget()
            }
        } header: {
            Text(title)
        } footer: {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text("Swipe a time to remove it.")
                if !ProdFormat.isPhoneZone(zone) {
                    Text(verbatim: "Times are in \(ProdFormat.zoneName(zone)) time.")
                }
            }
        }
    }

    private func save() {
        guard canSave else { return }
        isSaving = true
        message = nil
        let chosen = draft
        Task {
            let saved = await onSave(chosen)
            isSaving = false
            if saved {
                dismiss()
            } else {
                message = "The schedule wasn't saved. Try again."
            }
        }
    }

    private static func kindName(_ kind: GatewayScheduleKind) -> String {
        switch kind {
        case .weekly: return "Weekly"
        case .interval: return "Every few hours"
        case .monthly: return "Monthly"
        case .once: return "Once"
        case .unknown: return "Set on the Mac"
        }
    }

    private static func dateText(_ date: Date) -> String {
        let parts = RoutineScheduleRules.editorCalendar.dateComponents([.year, .month, .day], from: date)
        return String(format: "%04d-%02d-%02d", parts.year ?? 2001, parts.month ?? 1, parts.day ?? 1)
    }

    private static func dateOnly(_ text: String) -> Date {
        let parts = text.split(separator: "-").compactMap { Int($0) }
        guard parts.count == 3 else { return Date() }
        return RoutineScheduleRules.editorCalendar.date(from: DateComponents(year: parts[0], month: parts[1], day: parts[2])) ?? Date()
    }
}
