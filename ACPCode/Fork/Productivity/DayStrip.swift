import SwiftUI

/// The row of days above the Upcoming list. Each cell shows the day and its item count (no number when zero).
/// Tapping a cell asks the parent to scroll to that day's section.
struct DayStrip: View {
    let days: [ProdDay]
    let activeDay: Date?
    let count: (ProdDay) -> Int?
    let label: (ProdDay) -> String
    let onSelect: (ProdDay) -> Void

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: ForkSpacing.s4) {
                ForEach(days) { day in
                    let isActive = day.date == activeDay
                    Button {
                        onSelect(day)
                    } label: {
                        DayStripCell(weekday: UpcomingLogic.stripWeekday(day),
                                     number: UpcomingLogic.stripDayNumber(day),
                                     count: count(day),
                                     isActive: isActive)
                    }
                    .buttonStyle(.plain)
                    .forkHitTarget()
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(label(day))
                    .accessibilityAddTraits(isActive ? .isSelected : [])
                }
            }
            .padding(.horizontal, ForkSpacing.s12)
            .padding(.vertical, ForkSpacing.s4)
        }
    }
}

private struct DayStripCell: View {
    let weekday: String
    let number: String
    let count: Int?
    let isActive: Bool

    var body: some View {
        VStack(spacing: 2) {
            Text(verbatim: weekday)
                .font(ForkType.rowMeta)
            Text(verbatim: number)
                .font(ForkType.rowTitle)
            Text(verbatim: count.map(String.init) ?? " ")
                .font(ForkType.sectionHeader)
        }
        .foregroundStyle(isActive ? ForkColor.tone(.accent) : ForkColor.textPrimary)
        .frame(minWidth: 48)
        .padding(.vertical, ForkSpacing.s4)
        .background(
            RoundedRectangle(cornerRadius: 10)
                .fill(isActive ? ForkColor.toneFill(.accent) : Color.clear)
        )
    }
}
