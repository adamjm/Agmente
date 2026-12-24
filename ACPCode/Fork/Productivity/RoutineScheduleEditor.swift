import SwiftUI

// Builder: schedule editor, opened from the review (docs/design/productivity-area-plan.md, 6.10).
// Days and up to four times. Validation is in `RoutineScheduleRules`.

struct RoutineScheduleEditor: View {
    typealias Save = (Set<Int>, [String]) async -> Bool

    @Environment(\.dismiss) private var dismiss
    @State private var days: Set<Int>
    /// Each row has its own identity: a binding by index crashes when a row is deleted.
    private struct TimeRow: Identifiable {
        let id = UUID()
        var date: Date
    }

    @State private var times: [TimeRow]
    @State private var isSaving = false
    @State private var message: String?
    private let onSave: Save
    /// The routine's zone. The times are wall-clock times there.
    private let zone: TimeZone

    init(days: Set<Int>, times: [String], zone: TimeZone, onSave: @escaping Save) {
        self.zone = zone
        _days = State(initialValue: days)
        _times = State(initialValue: times.compactMap { RoutineScheduleRules.date(for: $0).map { TimeRow(date: $0) } })
        self.onSave = onSave
    }

    private var timeStrings: [String] {
        times.map { RoutineScheduleRules.string(for: $0.date) }
    }

    /// Why Save is off.
    private var problem: String? {
        if days.isEmpty { return "Choose at least one day." }
        if times.isEmpty { return "Add at least one time." }
        if Set(timeStrings).count != timeStrings.count { return "Two of the times are the same." }
        return nil
    }

    private var canSave: Bool {
        !isSaving && RoutineScheduleRules.isValid(days: days, times: timeStrings)
    }

    var body: some View {
        NavigationStack {
            Form {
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
                    Text("Times, up to \(RoutineScheduleRules.maxTimes)")
                } footer: {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text("Swipe a time to remove it.")
                        if !ProdFormat.isPhoneZone(zone) {
                            Text(verbatim: "Times are in \(ProdFormat.zoneName(zone)) time.")
                        }
                    }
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

    private func save() {
        guard canSave else { return }
        isSaving = true
        message = nil
        let chosenDays = days
        let chosenTimes = RoutineScheduleRules.normalized(timeStrings)
        Task {
            let saved = await onSave(chosenDays, chosenTimes)
            isSaving = false
            if saved {
                dismiss()
            } else {
                message = "The schedule wasn't saved. Try again."
            }
        }
    }
}
