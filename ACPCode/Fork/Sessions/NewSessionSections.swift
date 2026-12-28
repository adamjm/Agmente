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
    static let messageHeader = "First message"
    static let messageFooter = "Start sends it. Leave this empty to write it in the session."
    static let preparedMessageFooter = "The agent's first message is ready. Check it in the new session, then send it."
    static let optionsHeader = "Session"
    static let optionsFooter = "Model, mode, tools, approval and a separate copy. Each is for this session only."
    static let copyHeader = "Separate copy"
    static let copyFooter = "The session works on its own branch. Merge it back yourself."
    static let approvalFooter = "Ask me sends each tool call to your phone first. Act without asking runs this session's tool calls without asking, until you turn it off."
    static let modelHeader = "Model and mode"
    static let mcpHeader = "MCP servers"
    static let mcpAskFirst = "Tools you have not reviewed ask you first."
    /// The Productivity tools list: the switch is on the Tools screen, so one switch means one thing.
    static let mcpToolsSwitchFooter = "Change which tools a new session gets on the Tools screen."
    static let shellOffEachTimeFooter = "Shell commands are off each time you start a session."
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

/// The first message typed in the gateway sheet (simplify 5): sent by Start, once the session exists.
enum NewSessionFirstMessage {
    /// What Start sends, or nil: nothing typed, or the project has a prepared message waiting (an agent's first
    /// message), which goes into the message box for the person to check.
    static func toSend(_ typed: String, preparedProjectId: String?, chosenId: String?) -> String? {
        if let preparedProjectId, preparedProjectId == chosenId { return nil }
        return typed.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? nil : typed
    }

    static func buttonTitle(sending: String?) -> String {
        sending == nil ? "Create" : "Start"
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
