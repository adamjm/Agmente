import SwiftUI

/// One session in the sidebar: a chat icon, the title on one line, and a trailing indicator. A running
/// row gets a light grey rounded highlight. The row is one accessibility element whose label carries
/// the status words, so the dot does not need to be seen to know the state.
struct SidebarSessionRow: View {
    let title: String
    let status: ForkStatusKind
    var unread: Int = 0
    var isHighlighted: Bool = false
    /// Extra text for VoiceOver only (a last message, a folder). It is not drawn.
    var accessibilityExtras: [String] = []
    /// The session's connection colour (D-113). Nil draws the plain icon.
    var serverColour: Color?
    /// Whether the session's connection is open. Nil draws no connection dot.
    var isConnected: Bool?
    /// A small second line under the title: the project or time, then the runner when there is a choice.
    var secondary: String?
    /// The drawer's rows have no leading icon (D-152).
    var showsIcon = true
    /// The session acts without asking (simplify 5): a shield, the same sign as its header badge.
    var actsWithoutAsking = false

    private var indicator: SidebarRowIndicator {
        SidebarPresentation.indicator(status: status, unread: unread)
    }

    var body: some View {
        HStack(spacing: 12) {
            if showsIcon {
                Image(systemName: "bubble.left")
                    .font(.body)
                    .foregroundStyle(serverColour ?? .secondary)
                    .frame(width: SidebarStyle.rowIconWidth)
                    .accessibilityHidden(true)
            }

            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                    .font(.body)
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                if let secondary {
                    Text(secondary)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .accessibilityIdentifier("sessionRunnerLabel")
                }
            }

            Spacer(minLength: 8)

            if actsWithoutAsking {
                Image(systemName: "checkmark.shield")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(ForkColor.tone(.approval))
                    .accessibilityHidden(true)
                    .accessibilityIdentifier("sessionActsWithoutAsking")
            }

            indicatorView

            if let isConnected {
                ConnectionDot(state: isConnected ? .connected : .offline)
                    .accessibilityHidden(true)
            }
        }
        .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
        .padding(.vertical, SidebarStyle.rowVerticalPadding)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background {
            if isHighlighted {
                RoundedRectangle(cornerRadius: SidebarStyle.rowCornerRadius, style: .continuous)
                    .fill(SidebarStyle.rowHighlight)
            }
        }
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(SidebarPresentation.accessibilityLabel(
            title: title,
            status: status,
            unread: unread,
            extras: (actsWithoutAsking ? [GatewayApprovalChoice.headerWord] : []) + accessibilityExtras + (secondary.map { [$0] } ?? [])
        ))
    }

    /// A status that needs a look is a pill with its word; unread alone is a dot.
    @ViewBuilder
    private var indicatorView: some View {
        if status == .running || indicator == .approval || indicator == .failed {
            ForkStatusPill(kind: status)
        } else if indicator == .dot {
            Circle()
                .fill(SidebarStyle.activeDot)
                .frame(width: 9, height: 9)
                .accessibilityHidden(true)
        }
    }
}
