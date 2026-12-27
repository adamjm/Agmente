import ACPClient
import SwiftUI

// The sections of a New Session form, shared by the gateway sheet, the assistant sheet and the plain server sheet
// (plan 27.2, item 8). Only the headings, footers and section views are shared. Each sheet keeps its own model,
// and a sheet shows only the sections it has.
enum NewSessionCopy {
    static let placeHeader = "Place"
    static let placeFooter = "The folder the agent works in for this session."
    static let agentHeader = "Agent"
    static let runnerLabel = "Agent"
    static let agentFooter = "The agent you pick sets how far it can reach on your Mac."
    static let approvalHeader = "Approval"
    static let approvalFooter = "Auto-approve answers this session's tool calls without asking your phone. It is the same power as the project switch."
    static let modelHeader = "Model and mode"
    static let mcpHeader = "MCP servers"
    static let mcpAskFirst = "Tools you have not reviewed ask you first."
    /// The workspace never lists a tool nobody has reviewed (FR-55).
    static let mcpWorkspace = "Tools you have not reviewed stay off."
    static let mcpDirect = "This agent gets the servers directly, so tool choices do not apply."

    /// The tool-rule line of the MCP footer. Only a runner with the gateway proxy applies tool rules (D-168).
    static func mcpReviewLine(runnerHasProxy: Bool) -> String {
        runnerHasProxy ? mcpAskFirst : mcpDirect
    }

    /// The isolation of the chosen agent in words, since the closed menu shows only its name.
    static func isolationLine(_ runners: [GatewayRunner], id: String?) -> String? {
        guard let id, let runner = runners.first(where: { $0.id == id }),
              let level = GatewayIsolationLevel(wire: runner.isolation) else { return nil }
        return "\(runner.name): \(level.label)."
    }

    /// The runner with this id, when the sheet has it and it runs through the gateway proxy.
    static func runnerHasProxy(_ runners: [GatewayRunner], id: String?) -> Bool {
        guard let id else { return false }
        return runners.first { $0.id == id }?.mcpProxy ?? false
    }
}

/// One titled section of a New Session form. Header and footer come from `NewSessionCopy`.
struct NewSessionSection<Content: View, Footer: View>: View {
    let header: String
    @ViewBuilder let content: () -> Content
    @ViewBuilder let footer: () -> Footer

    var body: some View {
        Section {
            content()
        } header: {
            ForkSectionHeader(title: header)
        } footer: {
            footer()
        }
    }
}

extension NewSessionSection where Footer == EmptyView {
    init(header: String, @ViewBuilder content: @escaping () -> Content) {
        self.header = header
        self.content = content
        self.footer = { EmptyView() }
    }
}

/// The Runner picker of the Agent section. Both sheets that choose a runner use it.
struct NewSessionRunnerPicker: View {
    let runners: [GatewayRunner]
    @Binding var selection: String
    let identifier: String

    var body: some View {
        Picker(NewSessionCopy.runnerLabel, selection: $selection) {
            ForEach(runners, id: \.id) { runner in
                RunnerIsolationLabel(runner: runner).tag(runner.id)
            }
        }
        .accessibilityIdentifier(identifier)
    }
}
