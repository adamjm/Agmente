import SwiftUI
import ACPClient

/// The drawer's content for the productivity area: its screens, then the workspace's recent sessions.
struct ProductivitySidebar: View {
    let selected: ProductivityPage?
    /// Held calls of workspace sessions plus stored proposals. Nil while not known.
    let waiting: Int?
    let failedRoutines: Int?
    let recent: [GatewaySession]
    /// The gateway's runners, so a session with shell commands says so (simplify 5).
    var runners: [GatewayRunner] = []
    let open: (ProductivityPage) -> Void
    let openSession: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            row(.today, "Today", "sun.max", "productivityToday") { EmptyView() }
            row(.upcoming, "Upcoming", "calendar", "productivityUpcoming") { EmptyView() }
            row(.tasks, "Tasks", "checklist", "productivityTasks") { EmptyView() }
            row(.approvals, "Approvals", "hand.raised", "productivityApprovals") {
                if let waiting, waiting > 0 {
                    Text("\(waiting)")
                        .font(.subheadline.weight(.bold))
                        .foregroundStyle(ForkColor.tone(.approval))
                        .accessibilityLabel("\(waiting) waiting")
                }
            }
            row(.routines, "Routines", "arrow.triangle.2.circlepath", "productivityRoutines") {
                if let failedRoutines, failedRoutines > 0 {
                    ForkBadge(text: "\(failedRoutines) failed", glyph: "exclamationmark.triangle", tone: .error)
                }
            }
            row(.tools, "Tools", "wrench.and.screwdriver", "productivityTools") { EmptyView() }
            row(.newSession, "New session", "plus.bubble", "productivityNewSession") { EmptyView() }

            if !recent.isEmpty {
                SidebarSectionHeader(title: "Recent")
                    .padding(.top, 12)
                ForEach(recent) { session in
                    Button { openSession(session.sessionId) } label: {
                        SidebarSessionRow(title: session.title ?? SessionTitle.untitled,
                                          status: ForkStatusKind(session.status),
                                          unread: session.unread,
                                          isHighlighted: session.status == .running,
                                          secondary: secondary(session),
                                          showsIcon: false)
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("productivitySession.\(session.sessionId)")
                }
            }
        }
    }

    /// The time, then the runner when it is one with shell commands.
    private func secondary(_ session: GatewaySession) -> String? {
        let parts = [session.lastActivityDate.map { SidebarTimeText.text($0) },
                     GatewaySessionRunnerRules.sessionLabel(session, project: nil, runners: runners)]
            .compactMap { $0 }
        return parts.isEmpty ? nil : parts.joined(separator: ", ")
    }

    private func row<Trailing: View>(_ page: ProductivityPage, _ title: String, _ glyph: String, _ identifier: String,
                                     @ViewBuilder trailing: () -> Trailing) -> some View {
        Button { open(page) } label: {
            HStack(spacing: 12) {
                Image(systemName: glyph)
                    .font(.body.weight(.medium))
                    .frame(width: SidebarStyle.rowIconWidth)
                    .accessibilityHidden(true)
                Text(title)
                    .font(selected == page ? .body.weight(.semibold) : .body)
                Spacer(minLength: 8)
                trailing()
            }
            .foregroundStyle(ForkColor.textPrimary)
            .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
            .padding(.vertical, SidebarStyle.rowVerticalPadding)
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .background {
                if selected == page {
                    RoundedRectangle(cornerRadius: SidebarStyle.rowCornerRadius).fill(ForkColor.sidebarSelected)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(identifier)
    }
}

/// "07:02" today, a weekday within the week, else the date.
enum SidebarTimeText {
    static func text(_ date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        if calendar.isDate(date, inSameDayAs: now) {
            return date.formatted(date: .omitted, time: .shortened)
        }
        if let days = calendar.dateComponents([.day], from: date, to: now).day, days < 7 {
            return date.formatted(.dateTime.weekday(.wide))
        }
        return date.formatted(.dateTime.day().month(.wide))
    }
}
