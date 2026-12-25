import SwiftUI

/// Routines on a wide screen (plan 6.18): a week grid, the chosen routine's last run, and any failure.
struct RoutineWeekView<Banners: View>: View {
    @ObservedObject var model: RoutinesModel
    let open: (String) -> Void
    let newRoutine: () -> Void
    let openSession: ((String) -> Void)?
    /// The file source for "Files from this run". Nil hides the section.
    var fileSource: ProjectFileSourceProvider? = nil
    @ViewBuilder let banners: () -> Banners

    @State private var selected: String?
    private let nameWidth: CGFloat = 200
    private let switchWidth: CGFloat = 84

    var body: some View {
        let now = Date()
        let zone = RoutineWeek.headerZone(model.routines)
        let days = RoutineWeek.days(containing: now, calendar: ProdFormat.calendar(in: zone))
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                header(days, zone: zone)
                banners()
                grid(days, zone: zone, now: now)
                HStack(alignment: .top, spacing: ForkSpacing.s16) {
                    if let routine = chosen {
                        runPanel(routine)
                    }
                    if let failed = model.routines.first(where: { $0.problem != nil }) {
                        failurePanel(failed)
                    }
                }
            }
            .padding(ForkSpacing.s16)
        }
        .background(ForkColor.page)
    }

    private var chosen: ProdRoutine? {
        model.routines.first { $0.id == selected } ?? model.routines.first
    }

    private func header(_ days: [Date], zone: TimeZone) -> some View {
        HStack(alignment: .top) {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                ForkScreenHeader(title: "Routines")
                if let first = days.first, let last = days.last {
                    Text(verbatim: "\(ProdFormat.format(first, .dateTime.day().month(.wide), in: zone)) to \(ProdFormat.format(last, .dateTime.day().month(.wide), in: zone))")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
            Spacer()
            Button(action: newRoutine) {
                Label("New routine", systemImage: "plus")
            }
            .buttonStyle(ForkButtonStyle(kind: .primary, fillsWidth: false))
        }
    }

    private func grid(_ days: [Date], zone: TimeZone, now: Date) -> some View {
        let calendar = ProdFormat.calendar(in: zone)
        return VStack(spacing: 0) {
            HStack(spacing: 0) {
                Color.clear.frame(width: nameWidth, height: 1)
                ForEach(days, id: \.self) { day in
                    let isToday = calendar.isDate(day, inSameDayAs: now)
                    Text(verbatim: ProdFormat.format(day, .dateTime.weekday(.abbreviated).day(), in: zone))
                        .font(.footnote.weight(isToday ? .bold : .regular))
                        .foregroundStyle(isToday ? ForkColor.tone(.accent) : ForkColor.textSecondary)
                        .frame(maxWidth: .infinity)
                }
                Color.clear.frame(width: switchWidth, height: 1)
            }
            .padding(.vertical, ForkSpacing.s12)
            .accessibilityHidden(true)
            ForEach(model.routines) { routine in
                Divider()
                row(routine, columns: days, zone: zone, now: now)
            }
        }
        .forkCard()
    }

    private func row(_ routine: ProdRoutine, columns: [Date], zone: TimeZone, now: Date) -> some View {
        let rowCalendar = RoutineWeek.calendar(for: routine)
        let header = ProdFormat.calendar(in: zone)
        let days = columns.map { RoutineWeek.day(matching: $0, from: header, in: rowCalendar) }
        return HStack(spacing: 0) {
            Button {
                selected = routine.id
            } label: {
                HStack(spacing: 0) {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: routine.name).font(ForkType.rowTitle)
                        Text(verbatim: routine.isEnabled ? routine.scheduleText : (routine.pausedReason ?? "Off"))
                            .font(.caption)
                            .foregroundStyle(ForkColor.textSecondary)
                            .lineLimit(2)
                    }
                    .padding(.leading, ForkSpacing.s12)
                    .frame(width: nameWidth, alignment: .leading)
                    ForEach(days, id: \.self) { day in
                        cell(RoutineWeek.cell(routine, day: day, now: now, calendar: rowCalendar))
                            .frame(maxWidth: .infinity)
                    }
                }
                .frame(minHeight: 64)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(rowLabel(routine, days: days, now: now))
            .accessibilityAddTraits(routine.id == chosen?.id ? .isSelected : [])
            .contextMenu {
                Button("Open") { open(routine.id) }
                if model.canToggle(routine) {
                    Button("Delete", role: .destructive) { model.requestDelete(routine) }
                }
            }

            Toggle(isOn: Binding(
                get: { routine.isEnabled },
                set: { value in Task { await model.setEnabled(id: routine.id, enabled: value) } })
            ) {
                Text(verbatim: routine.name)
            }
            .labelsHidden()
            .tint(ForkColor.buttonPrimary)
            .disabled(!model.canToggle(routine) || (!routine.isEnabled && routine.rehearsedVersion != routine.version))
            .frame(width: switchWidth)
        }
        .background(routine.id == chosen?.id ? ForkColor.accentTint : Color.clear)
    }

    @ViewBuilder
    private func cell(_ cell: RoutineWeek.Cell) -> some View {
        switch cell {
        case .empty:
            Color.clear.frame(height: 1)
        case .planned(let time):
            Text(verbatim: time)
                .font(.footnote)
                .monospacedDigit()
                .foregroundStyle(ForkColor.textSecondary)
        case .run(let mark, _):
            VStack(spacing: 2) {
                Image(systemName: RunMarks.glyph(mark))
                Text(verbatim: word(mark)).lineLimit(1).minimumScaleFactor(0.8)
            }
            .font(.caption.weight(.semibold))
            .foregroundStyle(ForkColor.tone(RunMarks.tone(mark)))
            .padding(.horizontal, ForkSpacing.s8)
            .padding(.vertical, ForkSpacing.s4)
            .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(ForkColor.toneFill(RunMarks.tone(mark))))
        }
    }

    private func word(_ mark: ProdRunMark) -> String {
        mark == .needsApproval ? "Waiting" : RunMarks.word(mark)
    }

    private func rowLabel(_ routine: ProdRoutine, days: [Date], now: Date) -> String {
        let rowCalendar = RoutineWeek.calendar(for: routine)
        let cells = days.compactMap { day -> String? in
            let name = ProdFormat.format(day, .dateTime.weekday(.wide), in: routine.timeZone)
            switch RoutineWeek.cell(routine, day: day, now: now, calendar: rowCalendar) {
            case .empty: return nil
            case .planned(let time): return "\(name) at \(time)"
            case .run(let mark, _): return "\(name) \(word(mark).lowercased())"
            }
        }
        return ([routine.name, routine.isEnabled ? "on" : "off"] + cells).joined(separator: ", ")
    }

    private func runPanel(_ routine: ProdRoutine) -> some View {
        let run = routine.runs.last
        return VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text(verbatim: run.map { "\(routine.name), \(ProdFormat.day($0.started, in: routine.timeZone)) at \(ProdFormat.time($0.started, in: routine.timeZone))" }
                 ?? "\(routine.name), no runs yet")
                .font(.headline)
                .accessibilityAddTraits(.isHeader)
            if !ProdFormat.isPhoneZone(routine.timeZone) {
                Text(verbatim: "Times in \(ProdFormat.zoneName(routine.timeZone)) time")
                    .font(.caption)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            VStack(spacing: 0) {
                if let run {
                    ProdIconRow(glyph: RunMarks.glyph(run.mark), tone: RunMarks.tone(run.mark),
                                title: word(run.mark), detail: duration(run))
                        .padding(.vertical, ForkSpacing.s8)
                    if let fileSource, let source = fileSource() {
                        Divider()
                        RunFilesButton(runId: run.id, source: source)
                    }
                    if let sessionId = run.sessionId, let openSession {
                        Divider()
                        Button { openSession(sessionId) } label: {
                            ProdIconRow(glyph: "bubble.left", tone: .neutral, title: "Open this run",
                                        detail: "The session with everything it did")
                            .padding(.vertical, ForkSpacing.s8)
                        }
                        .buttonStyle(.plain)
                    }
                    Divider()
                }
                Button { open(routine.id) } label: {
                    ProdIconRow(glyph: "slider.horizontal.3", tone: .neutral, title: "Open routine",
                                detail: "Schedule, tools and files")
                            .padding(.vertical, ForkSpacing.s8)
                }
                .buttonStyle(.plain)
                if model.canRunNow(routine) {
                    Divider()
                    Button { Task { await model.runNow(id: routine.id) } } label: {
                        ProdIconRow(glyph: "arrow.triangle.2.circlepath", tone: .neutral,
                                    title: "Run again with version \(routine.version)",
                                    detail: "Changes stay blocked until you approve")
                            .padding(.vertical, ForkSpacing.s8)
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, ForkSpacing.s12)
            .padding(.vertical, ForkSpacing.s4)
            .forkCard()
        }
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }

    private func failurePanel(_ routine: ProdRoutine) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text(verbatim: routine.name)
                .font(.headline)
                .accessibilityAddTraits(.isHeader)
            VStack(alignment: .leading, spacing: ForkSpacing.s12) {
                Text(verbatim: routine.problem ?? "")
                    .font(ForkType.rowTitle)
                if model.isHelpShown(routine), let help = routine.signInHelp {
                    Text(verbatim: help)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                HStack(spacing: ForkSpacing.s8) {
                    if routine.signInHelp != nil {
                        Button(model.isHelpShown(routine) ? "Hide" : "Show how") { model.toggleHelp(routine) }
                            .buttonStyle(ForkButtonStyle(kind: .secondary, fillsWidth: false))
                    }
                    if model.canRunNow(routine) {
                        Button("Run again") { Task { await model.runNow(id: routine.id) } }
                            .buttonStyle(.forkPrimary)
                    }
                }
            }
            .padding(ForkSpacing.s12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .forkCard(border: ForkColor.tone(.error))
        }
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }

    private func duration(_ run: ProdRun) -> String {
        guard let ended = run.ended else { return "Still running" }
        let seconds = max(0, Int(ended.timeIntervalSince(run.started)))
        return seconds < 60 ? "\(seconds) s" : "\(seconds / 60) min \(seconds % 60) s"
    }
}
