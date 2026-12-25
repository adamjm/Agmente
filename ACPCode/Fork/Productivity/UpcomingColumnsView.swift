import SwiftUI

/// Upcoming as day columns on a wide screen (plan 6.17). "Worth planning now" lists what is flagged.
struct UpcomingColumnsView: View {
    @ObservedObject var model: UpcomingModel
    let service: any ProductivityService
    let width: CGFloat
    let onPlanned: (String) -> Void

    private struct Planning: Identifiable {
        var id: String
        var title: String
        var detail: String
    }

    var body: some View {
        let days = Array(model.days.prefix(UpcomingColumns.count(width: width)))
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                if let text = model.checkedText {
                    Text(verbatim: text)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(model.isStale ? ForkColor.tone(.approval) : ForkColor.textSecondary)
                }
                if let error = model.actionError ?? model.reloadError {
                    Text(verbatim: error)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.tone(.error))
                }
                HStack(alignment: .top, spacing: 0) {
                    ForEach(days) { day in
                        column(day)
                            .frame(maxWidth: .infinity, alignment: .topLeading)
                            .overlay(alignment: .leading) {
                                Rectangle().fill(ForkColor.divider).frame(width: 1)
                            }
                    }
                }
                // One "Worth planning now": the gateway's list when it sends one, else the flags on screen.
                if model.worthPlanning.isEmpty {
                    planning(days)
                } else {
                    WorthPlanningSection(model: model, onPlanned: onPlanned)
                }
            }
            .padding(ForkSpacing.s16)
        }
        .background(ForkColor.page)
        .refreshable { await model.load() }
    }

    private func column(_ day: ProdDay) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text(verbatim: ProdFormat.format(day.date, .dateTime.weekday(.abbreviated).day()))
                .font(.headline)
                .accessibilityAddTraits(.isHeader)
                .accessibilityLabel(ProdFormat.day(day.date))
            Text(verbatim: headline(day))
                .font(.footnote)
                .foregroundStyle(ForkColor.textSecondary)
            ForEach(UpcomingLogic.rows(for: day)) { row in
                switch row {
                case .event(let event):
                    eventCard(event)
                case .due(let task):
                    Button {
                        Task { await model.complete(task) }
                    } label: {
                        card(top: "Due", title: task.title, note: task.assistantNote, tone: nil, dashed: false)
                    }
                    .buttonStyle(.plain)
                    .disabled(model.completing.contains(task.id) || !task.canComplete)
                    .accessibilityLabel((["Due, \(task.title)"] + [task.assistantNote.map(TodayRows.assistantNoteLabel)]
                        .compactMap { $0 }).joined(separator: ", "))
                    .accessibilityHint("Marks it done")
                case .routine(let name):
                    Text(verbatim: name)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .padding(.horizontal, ForkSpacing.s8)
                        .accessibilityLabel("Routine \(name)")
                }
            }
        }
        .padding(.horizontal, ForkSpacing.s8)
    }

    @ViewBuilder
    private func eventCard(_ event: ProdEvent) -> some View {
        let label = card(top: event.isAllDay ? "All day" : ProdFormat.time(event.start),
                         title: event.isTentative ? "\(event.title), not set" : event.title,
                         note: event.assistantNote,
                         tone: event.isTentative ? .accent : (event.flags.isEmpty ? nil : .approval),
                         dashed: event.isTentative)
        if let proposalId = model.proposalId(for: event) {
            NavigationLink {
                ProposalReviewView(service: service, proposalId: proposalId)
            } label: {
                label
            }
            .buttonStyle(.plain)
        } else {
            Button { model.detailEvent = event } label: { label }
                .buttonStyle(.plain)
        }
    }

    private func card(top: String, title: String, note: ProdAssistantNote?, tone: ForkTone?, dashed: Bool) -> some View {
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        return VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: top).font(.footnote.weight(.semibold))
            Text(verbatim: title).font(.subheadline)
            if let note { AssistantNoteLine(note: note).lineLimit(3) }
        }
        .foregroundStyle(tone.map { ForkColor.tone($0) } ?? ForkColor.textPrimary)
        .padding(ForkSpacing.s8)
        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
        .background(shape.fill(tone.map { ForkColor.toneFill($0) } ?? ForkColor.card))
        .overlay {
            shape.strokeBorder(tone.map { ForkColor.tone($0).opacity(0.5) } ?? ForkColor.controlBorder,
                               style: StrokeStyle(lineWidth: 1, dash: dashed ? [5, 4] : []))
        }
        .contentShape(shape)
    }

    /// One line about the day: a flag first, then what is due, the events, the routines.
    private func headline(_ day: ProdDay) -> String {
        if let flag = day.events.flatMap(\.flags).first { return flag.rawValue }
        if !day.due.isEmpty { return "\(day.due.count) due" }
        if !day.events.isEmpty { return day.events.count == 1 ? "1 event" : "\(day.events.count) events" }
        if !day.routines.isEmpty { return day.routines.count == 1 ? "1 routine" : "\(day.routines.count) routines" }
        return "Nothing planned"
    }

    @ViewBuilder
    private func planning(_ days: [ProdDay]) -> some View {
        let wanted: Set<ProdFlag> = [.noTimeSetAside, .missingPreparation]
        let items = days.flatMap { day in
            day.due.filter { !wanted.isDisjoint(with: $0.flags) }.map {
                Planning(id: $0.id, title: $0.title,
                         detail: "Due \(ProdFormat.day(day.date)). \($0.flags.map(\.rawValue).joined(separator: ", "))")
            } + day.events.filter { !wanted.isDisjoint(with: $0.flags) }.map {
                Planning(id: $0.id, title: $0.title,
                         detail: "\(ProdFormat.day(day.date)). \($0.flags.map(\.rawValue).joined(separator: ", "))")
            }
        }
        if !items.isEmpty {
            VStack(alignment: .leading, spacing: ForkSpacing.s8) {
                Text("Worth planning now")
                    .font(.headline)
                    .accessibilityAddTraits(.isHeader)
                VStack(spacing: 0) {
                    ForEach(Array(items.prefix(5).enumerated()), id: \.element.id) { index, item in
                        if index > 0 { Divider() }
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: item.title).font(ForkType.rowTitle)
                            Text(verbatim: item.detail)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(ForkSpacing.s12)
                        .accessibilityElement(children: .combine)
                    }
                }
                .forkCard()
            }
        }
    }
}
