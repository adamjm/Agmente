import SwiftUI
import ACPClient

// The editor for the gateway's MCP servers, and the words it uses (FR-94 to FR-96). The Tools screens are in
// `Fork/Tools`. The editor states exactly what will be saved before Face ID, and it never shows a stored value.

/// The words of the gateway's MCP servers. Each is short and says what happens.
enum GatewayMCPAdminCopyText {
    static let hostOnly = "Runs without a sandbox. Change it on the Mac."
    static let saved = "Saved, not shown"
    static let agentMade = "An agent brought this server. Import a new version of the agent to change it."
    static let alsoOnGateway = "Already on the gateway, so this copy is not needed."
    static let deleteTitle = "Delete this server?"
    static let deleteMessage = "Sessions stop using it from their next message. Its values are removed from the gateway."
}

/// The editor for a new server or an edit. It checks the form, shows the summary, and saves after Face ID.
struct GatewayMCPServerEditor: View {
    @StateObject private var editor: MCPServerEditorModel
    @ObservedObject var admin: GatewayMCPAdminModel
    @Environment(\.dismiss) private var dismiss
    @State private var showingSummary = false
    @State private var failure: String?
    /// Runs once the gateway has the server.
    private let onSaved: () -> Void

    init(admin: GatewayMCPAdminModel, original: GatewayMCPServer?, prefill: GatewayMCPEntryDraft?,
         onSaved: @escaping () -> Void = {}) {
        self.admin = admin
        self.onSaved = onSaved
        _editor = StateObject(wrappedValue: MCPServerEditorModel(original: original, admin: admin, prefill: prefill))
    }

    var body: some View {
        Form {
            if !admin.canSign {
                Section {
                    Text(GatewayMCPAdminError.notEnrolled.sentence)
                    NavigationLink("Approve with \(DeviceWords.here)") {
                        DeviceEnrolmentView(serverId: admin.serverId, clientProvider: { admin.client })
                    }
                }
            }
            Section("Name") {
                TextField("Name", text: $editor.name)
                    .accessibilityIdentifier("mcpEditorName")
            }
            if editor.isEditing {
                Section { LabeledContent("Type", value: editor.transport == "http" ? "Web address" : "Program") }
            } else {
                Section {
                    Picker("Type", selection: $editor.transport) {
                        Text("Web address").tag("http")
                        Text("Program").tag("stdio")
                    }
                    .pickerStyle(.segmented)
                }
            }
            if editor.transport == "http" {
                Section("Address") {
                    TextField("https://", text: $editor.url)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .accessibilityIdentifier("mcpEditorURL")
                }
            } else if editor.keepsProgram {
                Section {
                    Text("This program came with an agent. Change it in the Agents project and import it again.")
                        .foregroundStyle(ForkColor.textSecondary)
                }
            } else {
                Section {
                    TextField("Program path or command", text: $editor.command)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextEditor(text: $editor.argumentsText)
                        .font(.system(.body, design: .monospaced))
                        .frame(minHeight: 60)
                        .literalText()
                        .accessibilityLabel("Arguments, one per line")
                } header: {
                    Text("Program")
                } footer: {
                    Text("One argument per line. The program runs on the Mac, inside its sandbox.")
                }
            }
            if editor.transport == "http" {
                pairSection("Headers", rows: $editor.headers, valueLabel: "Header value")
            } else if !editor.keepsProgram {
                pairSection("Variables", rows: $editor.env, valueLabel: "Variable value")
            }
            if editor.transport != "http" {
                Section {
                    TextEditor(text: $editor.hostsText)
                        .font(.system(.body, design: .monospaced))
                        .frame(minHeight: 60)
                        .literalText()
                        .accessibilityLabel("Allowed hosts, one per line")
                } header: {
                    Text("Allowed hosts")
                } footer: {
                    Text("One host per line, for example mail.example.com. The server can reach only these.")
                }
            }
            Section {
                Toggle("On by default", isOn: $editor.defaultEnabled)
                    .tint(ForkColor.buttonPrimary)
            }
            if !editor.problems.isEmpty {
                Section("Fix these first") {
                    ForEach(editor.problems, id: \.self) { problem in
                        Text(problem).foregroundStyle(ForkColor.tone(.error))
                    }
                }
            }
            if let failure {
                Section { Text(failure).foregroundStyle(ForkColor.tone(.error)) }
            }
        }
        .navigationTitle(editor.isEditing ? "Edit server" : "New server")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) {
                Button("Review") {
                    failure = nil
                    if editor.check() { showingSummary = true }
                }
                .disabled(editor.saving)
                .accessibilityIdentifier("mcpEditorReview")
            }
        }
        .alert("Save this server?", isPresented: $showingSummary) {
            Button("Save with Face ID") { Task { await save() } }
                .disabled(!admin.canSign)
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(editor.summary().joined(separator: "\n"))
        }
        .onDisappear { editor.clearSecrets() }
        .task { await admin.refreshApproval() }
    }

    private func pairSection(_ title: String, rows: Binding<[MCPEditablePair]>, valueLabel: String) -> some View {
        Section {
            ForEach(rows) { $row in
                VStack(alignment: .leading, spacing: 4) {
                    TextField("Name", text: $row.name)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    if row.stored {
                        Text(GatewayMCPAdminCopyText.saved)
                            .font(.caption)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                    SecureField(row.stored ? "New value (leave empty to keep)" : valueLabel, text: $row.value)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
            }
            .onDelete { rows.wrappedValue.remove(atOffsets: $0) }
            Button("Add a row") {
                if editor.transport == "http" {
                    editor.headers.append(MCPEditablePair(name: "", value: "", stored: false))
                } else {
                    editor.env.append(MCPEditablePair(name: "", value: "", stored: false))
                }
            }
        } header: {
            Text(title)
        }
    }

    private func save() async {
        do {
            _ = try await editor.confirmSave()
            onSaved()
            dismiss()
        } catch {
            failure = GatewayMCPAdminError.sentence(for: error)
        }
    }
}

private extension View {
    /// Text a program reads as typed. The keyboard must not turn "--flag" or a quote into other characters.
    func literalText() -> some View {
        keyboardType(.asciiCapable)
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
    }
}
