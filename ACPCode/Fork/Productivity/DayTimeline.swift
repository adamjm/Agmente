import SwiftUI

/// The day beside Today on a wide screen (plan 6.16). A tentative event is dashed and said to be proposed.
struct DayTimeline: View {
    let events: [ProdEvent]
    let service: any ProductivityService
    let onOpen: (ProdEvent) -> Void
    @ScaledMetric(relativeTo: .footnote) private var hourHeight: CGFloat = 66

    private let gutter: CGFloat = 52
    private var calendar: Calendar { ProdFormat.calendar }

    var body: some View {
        let hours = DayTimelineLayout.hours(events: events, calendar: calendar)
        let blocks = DayTimelineLayout.blocks(events: events, calendar: calendar)
        ScrollView {
            GeometryReader { proxy in
                let area = max(0, proxy.size.width - gutter - ForkSpacing.s12)
                ZStack(alignment: .topLeading) {
                    ForEach(Array(hours), id: \.self) { hour in
                        HStack(spacing: ForkSpacing.s8) {
                            Text(verbatim: String(format: "%02d:00", hour % 24))
                                .font(.caption)
                                .monospacedDigit()
                                .foregroundStyle(ForkColor.textSecondary)
                                .frame(width: gutter - ForkSpacing.s8, alignment: .trailing)
                            Rectangle().fill(ForkColor.divider).frame(height: 1)
                        }
                        .frame(height: 16)
                        .offset(y: CGFloat(hour - hours.lowerBound) * hourHeight)
                        .accessibilityHidden(true)
                    }
                    ForEach(blocks) { block in
                        let laneWidth = area / CGFloat(block.lanes)
                        link(block)
                            .frame(width: max(0, laneWidth - 4),
                                   height: CGFloat(block.endMinute - block.startMinute) / 60 * hourHeight - 2,
                                   alignment: .topLeading)
                            .offset(x: gutter + CGFloat(block.lane) * laneWidth,
                                    y: CGFloat(block.startMinute - hours.lowerBound * 60) / 60 * hourHeight + 8)
                    }
                }
            }
            .frame(height: CGFloat(hours.upperBound - hours.lowerBound) * hourHeight + 24)
            .padding(.vertical, ForkSpacing.s12)
        }
        .background(ForkColor.card)
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Day timeline")
    }

    @ViewBuilder
    private func link(_ block: DayTimelineLayout.Block) -> some View {
        if block.event.isTentative, let proposalId = block.event.proposalId {
            NavigationLink {
                ProposalReviewView(service: service, proposalId: proposalId)
            } label: {
                card(block.event)
            }
            .buttonStyle(.plain)
        } else {
            Button { onOpen(block.event) } label: { card(block.event) }
                .buttonStyle(.plain)
        }
    }

    private func card(_ event: ProdEvent) -> some View {
        let tone: ForkTone? = event.isTentative ? .accent : (event.flags.isEmpty ? nil : .approval)
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        // A short block shows what fits; the event's detail and VoiceOver have the whole note.
        return VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: event.isTentative ? "\(event.title), proposed" : event.title)
                .font(.footnote.weight(.semibold))
                .foregroundStyle(tone.map { ForkColor.tone($0) } ?? ForkColor.textPrimary)
            if let note = event.assistantNote {
                Text(verbatim: TodayRows.assistantNoteLabel(note))
                    .font(.caption)
                    .foregroundStyle(ForkColor.textSecondary)
                    .lineLimit(2)
            }
        }
            .padding(.horizontal, ForkSpacing.s8)
            .padding(.vertical, ForkSpacing.s4)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(shape.fill(tone.map { ForkColor.toneFill($0) } ?? ForkColor.card))
            .overlay {
                shape.strokeBorder(tone.map { ForkColor.tone($0).opacity(0.5) } ?? ForkColor.controlBorder,
                                   style: StrokeStyle(lineWidth: 1, dash: event.isTentative ? [5, 4] : []))
            }
            .clipShape(shape)
            .contentShape(shape)
            .accessibilityLabel(label(event))
    }

    private func label(_ event: ProdEvent) -> String {
        var parts = ["\(ProdFormat.time(event.start)) to \(ProdFormat.time(event.end))", event.title]
        if event.isTentative { parts.append("proposed") }
        parts.append(contentsOf: event.flags.map(\.rawValue))
        if let note = event.assistantNote { parts.append(TodayRows.assistantNoteLabel(note)) }
        return parts.joined(separator: ", ")
    }
}
