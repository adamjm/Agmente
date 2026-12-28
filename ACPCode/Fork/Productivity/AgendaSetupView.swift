import SwiftUI

/// The one line that says no calendar is in use, with a way to Tools (simplify-build-plan 5.3). Today and Upcoming show
/// it in place of the calendar. Tasks need no server, so Tasks never shows it.
struct AgendaSetupView: View {
    /// Opens Tools, where a server is used for calendar. Nil hides the button.
    var onOpenTools: (() -> Void)?
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize

    /// Beside the text, or under it at accessibility text sizes.
    private var layout: AnyLayout {
        dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s8))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: ForkSpacing.s8))
    }

    var body: some View {
        layout {
            Text("No calendar is in use. Use a server for calendar in Tools.")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
            if let onOpenTools {
                Button("Open Tools", action: onOpenTools)
                    // Only the button opens Tools, not the whole row.
                    .buttonStyle(.borderless)
                    .font(ForkType.rowMeta)
                    .forkHitTarget()
                    .accessibilityIdentifier("agendaSetupTools")
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("agendaSetup")
    }
}
