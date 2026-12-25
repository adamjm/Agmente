import SwiftUI

/// Shown in place of Today's day, Upcoming's days and Tasks when the gateway has no calendar or task server mapped
/// (`configured` is false). Servers can be added on the phone; the mapping is written on the Mac.
struct AgendaSetupView: View {
    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Connect your calendar and tasks")
                .font(ForkType.rowTitle)
            Text("1. Add their MCP servers in Settings, under MCP servers.\n2. On your Mac, map each server with acpcode-gateway mcp-server mapping put.\nUntil then this screen stays empty.")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("agendaSetup")
        .forkPageRow()
    }
}
