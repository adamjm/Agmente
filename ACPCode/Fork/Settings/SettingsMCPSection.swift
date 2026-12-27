import SwiftUI
import ACPClient

/// The Tools part of Settings (simplify 4.2). It shows for the same connections as the More menu's Tools row
/// (`MCPEntryPoint.settingsMode`), and it is one row: the Tools screen holds the servers and their tools.
struct SettingsMCPSection: View {
    @ObservedObject var model: AppViewModel

    var body: some View {
        let mode = MCPEntryPoint.settingsMode(
            hasSelection: model.selectedServerId != nil,
            isGateway: model.selectedServerViewModel?.isGatewayServer ?? false
        )
        if mode != .hidden {
            VStack(alignment: .leading, spacing: 8) {
                SettingsSectionLabel("Tools")
                SettingsCard {
                    if mode == .servers, let serverId = model.selectedServerId, let service = model.toolsService() {
                        SettingsToolsLink(
                            serverId: serverId,
                            service: service,
                            supportsToolChoice: MCPEntryPoint.supportsToolChoice(model.selectedServerViewModel?.gatewayInfo),
                            clientProvider: { [weak model] in model?.selectedGatewayClient() }
                        )
                        .id(serverId)
                    } else {
                        SettingsRow(icon: "puzzlepiece.extension",
                                    title: mode == .selectConnection ? "Select a connection first" : "Connect to the gateway first",
                                    titleColor: .secondary)
                            .accessibilityIdentifier("settingsMCPSelectConnectionFirst")
                    }
                }
            }
        }
    }
}

/// The row that opens the Tools screen for one gateway.
private struct SettingsToolsLink: View {
    let serverId: UUID
    let service: any ToolsService
    let supportsToolChoice: Bool
    let clientProvider: () -> GatewayClient?

    var body: some View {
        NavigationLink {
            ToolsView(
                service: service,
                serverId: serverId,
                toolChoiceSupported: supportsToolChoice,
                clientProvider: clientProvider
            )
        } label: {
            SettingsRow(icon: "puzzlepiece.extension", title: "Tools", showsChevron: true)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("settingsTools")
    }
}
