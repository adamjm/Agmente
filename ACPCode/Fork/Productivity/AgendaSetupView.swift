import SwiftUI

/// Shown in place of Today's day, Upcoming's days and Tasks when the gateway has no calendar or task server mapped
/// (`configured` is false). The step is a command on the Mac; the phone cannot do it.
struct AgendaSetupView: View {
    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Set up on your Mac")
                .font(ForkType.rowTitle)
            Text("Your calendar and task lists are not connected yet. On your Mac, map each server once with:")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            Text(verbatim: "acpcode-gateway --config <file> mcp-server mapping put <id>")
                .font(.system(.footnote, design: .monospaced))
                .foregroundStyle(ForkColor.textPrimary)
                .textSelection(.enabled)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("agendaSetup")
        .forkPageRow()
    }
}
