import SwiftUI

/// The honest offline state (docs/design/productivity-area-plan.md 6.4). It is the first row of a screen and is
/// announced when it appears. The moon glyph is decorative: the words carry the state.
struct OfflineBanner: View {
    let lastAnswered: Date?
    var detail: String?
    let retry: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            HStack(alignment: .top, spacing: ForkSpacing.s8) {
                Image(systemName: "moon.zzz.fill")
                    .foregroundStyle(ForkColor.tone(.error))
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                    Text(verbatim: Self.headline(lastAnswered: lastAnswered))
                        .font(ForkType.rowTitle)
                    if let detail, !detail.isEmpty {
                        Text(verbatim: detail)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }
            }
            Button(action: retry) {
                Text("Try again")
                    .frame(maxWidth: .infinity)
                    .forkHitTarget()
            }
            .buttonStyle(.forkSecondary)
        }
        .padding(ForkSpacing.s16)
        .forkCard(border: ForkColor.tone(.error))
        .accessibilityElement(children: .contain)
        .onAppear {
            AccessibilityNotification.Announcement(Self.headline(lastAnswered: lastAnswered)).post()
        }
    }

    /// "Your Mac last answered at 22:14", or a line for a Mac that has never answered on this phone.
    static func headline(lastAnswered: Date?) -> String {
        guard let lastAnswered else { return "Your Mac hasn't answered on this phone yet" }
        return "Your Mac last answered at \(moment(lastAnswered))"
    }

    /// The time, with the day when it was not today: a copy can be up to seven days old.
    static func moment(_ date: Date, now: Date = Date()) -> String {
        let time = ProdFormat.time(date)
        return ProdFormat.calendar.isDate(date, inSameDayAs: now) ? time : "\(time) on \(ProdFormat.day(date))"
    }
}
