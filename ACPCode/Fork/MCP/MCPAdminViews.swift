import SwiftUI
import ACPClient

// The gateway's MCP servers, managed from the phone when the gateway offers `mcpAdmin` (FR-94 to FR-96). The
// list shows what the gateway holds and never a value, a command or an argument. Changes go through the editor,
// which states exactly what will be saved before Face ID.

/// The words of the list. Each is short and says what happens.
enum GatewayMCPAdminCopyText {
    static let hostOnly = "Runs without a sandbox. Change it on the Mac."
    static let saved = "Saved, not shown"
    static let agentMade = "An agent brought this server. Import a new version of the agent to change it."
    static let onlyOnPhone = "Only on \(DeviceWords.here)"
    static let moveHint = "Moves this entry to the gateway. Type its secret values again."
    static let alsoOnGateway = "Also on the gateway. This copy can fail in a sandboxed session."
    static let removeCopy = "Remove"
    static let removeCopyTitle = "Remove the copy on \(DeviceWords.here)?"
    static let removeCopyMessage = "The gateway keeps its own. Header values saved with this copy are deleted from \(DeviceWords.here)."
    static let deleteTitle = "Delete this server?"
    static let deleteMessage = "Sessions stop using it from their next message. Its values are removed from the gateway."

    /// The row's second line: the address or "Program on the Mac", the sandbox and the source.
    static func detail(_ server: GatewayMCPServer) -> String {
        var parts: [String] = []
        if server.transport == "stdio" {
            parts.append(server.runsOutsideSandbox ? "Program on the Mac" : "Program in the sandbox")
        } else {
            parts.append(server.host ?? "Web address")
        }
        if let source = server.source, source.hasPrefix("agent:") {
            parts.append("Added by an agent")
        }
        return parts.joined(separator: " · ")
    }
}

/// The list screen. Shown when the gateway offers `mcpAdmin`.
struct GatewayMCPAdminView: View {
    @StateObject private var admin: GatewayMCPAdminModel
    @StateObject private var phoneList: MCPServersModel
    @State private var showingNew = false
    /// The entry whose move is open. The editor hangs on the list, not on the row: the row goes away when it is saved.
    @State private var moving: MCPServerEntry?
    @State private var removing: MCPServerEntry?
    @State private var removeFailure: String?
    @State private var toolCounts: [String: Int] = [:]
    let productivity: (any ProductivityService)?
    let serverId: UUID

    init(serverId: UUID, clientProvider: @escaping () -> GatewayClient?, productivity: (any ProductivityService)?) {
        self.serverId = serverId
        self.productivity = productivity
        _admin = StateObject(wrappedValue: GatewayMCPAdminModel(serverId: serverId, clientProvider: clientProvider))
        _phoneList = StateObject(wrappedValue: MCPServersModel(fileURL: MCPEntryPoint.listFileURL(serverId: serverId)))
    }

    var body: some View {
        List {
            approvalSection
            gatewaySection
            phoneSection
            if let notice = admin.notice {
                Section { Text(notice).font(.footnote).foregroundStyle(ForkColor.textSecondary) }
            }
        }
        .navigationTitle("MCP servers")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { showingNew = true } label: { Label("Add server", systemImage: "plus") }
                    .accessibilityIdentifier("mcpAdminAdd")
            }
        }
        .navigationDestination(isPresented: $showingNew) {
            GatewayMCPServerEditor(admin: admin, original: nil, prefill: nil)
        }
        .navigationDestination(isPresented: Binding(get: { moving != nil }, set: { if !$0 { moving = nil } })) {
            if let moving {
                // A copy left behind would still be sent with every session, so a move takes it away.
                GatewayMCPServerEditor(admin: admin, original: nil, prefill: GatewayMCPPhoneMove.draft(from: moving),
                                       onSaved: { removeFromPhone(moving) })
            }
        }
        .task {
            await admin.reload()
            await admin.refreshApproval()
        }
        .refreshable {
            await admin.reload()
            await admin.refreshApproval()
        }
    }

    private var approvalSection: some View {
        Section {
            NavigationLink {
                DeviceEnrolmentView(serverId: serverId, clientProvider: { admin.client })
            } label: {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Approve with \(DeviceWords.here)")
                    Text(approvalLine).font(.caption).foregroundStyle(ForkColor.textSecondary)
                }
            }
            .accessibilityIdentifier("mcpAdminApproval")
        } footer: {
            Text("Changes to this list need an approval from \(DeviceWords.here), confirmed with Face ID or your passcode.")
        }
    }

    private var approvalLine: String {
        switch admin.approval {
        case .enrolled: return admin.canSign ? "Set up" : "One step left: paste the gateway id"
        case .unknown: return "Checking..."
        case .noKey, .notEnrolled, .keyMismatch: return "Not set up yet"
        case .unreachable: return "Could not check"
        }
    }

    private var gatewaySection: some View {
        Section {
            switch admin.phase {
            case .loading:
                ProgressView()
            case .failed(let text):
                Text(text).foregroundStyle(ForkColor.textSecondary)
                Button("Try again") { Task { await admin.reload() } }
            case .loaded:
                if admin.servers.isEmpty {
                    Text("No servers yet. Add one, or ask an agent to add one.").foregroundStyle(ForkColor.textSecondary)
                }
                ForEach(admin.servers) { server in
                    NavigationLink {
                        GatewayMCPServerDetail(admin: admin, server: server, productivity: productivity,
                                               toolCount: toolCounts[server.id]) { count in toolCounts[server.id] = count }
                    } label: {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(server.name)
                            Text(GatewayMCPAdminCopyText.detail(server))
                                .font(.caption)
                                .foregroundStyle(ForkColor.textSecondary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                    .accessibilityIdentifier("mcpAdminRow.\(server.name)")
                }
            }
        } header: {
            Text("Gateway servers")
        } footer: {
            Text(GatewayMCPCopy.askFirst)
        }
    }

    private var phoneSection: some View {
        Section {
            if phoneList.servers.isEmpty {
                Text("Nothing here.").foregroundStyle(ForkColor.textSecondary)
            }
            if let removeFailure {
                Text(removeFailure).foregroundStyle(ForkColor.tone(.error))
            }
            ForEach(phoneList.servers) { entry in
                phoneRow(entry)
            }
            NavigationLink("Manage on \(DeviceWords.here)") {
                MCPServersView(model: phoneList, isGateway: true)
            }
        } header: {
            Text(GatewayMCPAdminCopyText.onlyOnPhone)
        } footer: {
            Text("These entries are sent with each new session from \(DeviceWords.here). Moving one to the gateway is safer.")
        }
        .confirmationDialog(GatewayMCPAdminCopyText.removeCopyTitle, isPresented: Binding(
            get: { removing != nil }, set: { if !$0 { removing = nil } }
        ), titleVisibility: .visible, presenting: removing) { entry in
            Button("Remove", role: .destructive) { removeFromPhone(entry) }
            Button("Cancel", role: .cancel) {}
        } message: { _ in
            Text(GatewayMCPAdminCopyText.removeCopyMessage)
        }
    }

    private func phoneRow(_ entry: MCPServerEntry) -> some View {
        let isCopy = GatewayMCPPhoneMove.isOnGateway(entry, servers: admin.servers)
        return HStack {
            VStack(alignment: .leading, spacing: 2) {
                Text(entry.name)
                Text(isCopy ? GatewayMCPAdminCopyText.alsoOnGateway : (entry.transport == .http ? "Web address" : "Program"))
                    .font(.caption)
                    .foregroundStyle(isCopy ? ForkColor.tone(.approval) : ForkColor.textSecondary)
            }
            Spacer()
            if isCopy {
                Button(GatewayMCPAdminCopyText.removeCopy) { removing = entry }
                    .buttonStyle(.borderless)
                    .accessibilityLabel("Remove \(entry.name) from \(DeviceWords.here)")
                    .accessibilityIdentifier("mcpPhoneCopyRemove.\(entry.name)")
            } else {
                Button("Move to gateway") { moving = entry }
                    .buttonStyle(.borderless)
                    .accessibilityHint(GatewayMCPAdminCopyText.moveHint)
            }
        }
    }

    private func removeFromPhone(_ entry: MCPServerEntry) {
        do {
            try phoneList.remove(id: entry.id)
            removeFailure = nil
        } catch {
            removeFailure = "The copy on \(DeviceWords.here) could not be removed. Try again."
        }
    }
}

/// Turns a phone entry into a draft for the editor. Only names carry over: the phone's values are in its Keychain
/// and are typed again, so no secret is copied by the move.
enum GatewayMCPPhoneMove {
    /// True when the gateway already has this web address. A session would then get the server twice: once through
    /// the gateway, and once as an entry the agent opens itself, which a sandbox refuses. A program is never matched:
    /// the gateway does not show its command.
    static func isOnGateway(_ entry: MCPServerEntry, servers: [GatewayMCPServer]) -> Bool {
        guard entry.transport == .http, let url = entry.url.flatMap(address) else { return false }
        return servers.contains { $0.transport == "http" && $0.url.flatMap(address) == url }
    }

    /// The address without the differences that do not matter: case of the scheme and host, and a last slash.
    private static func address(_ text: String) -> String? {
        guard var parts = URLComponents(string: text.trimmingCharacters(in: .whitespaces)) else { return nil }
        parts.scheme = parts.scheme?.lowercased()
        parts.host = parts.host?.lowercased()
        if parts.path.hasSuffix("/") { parts.path.removeLast() }
        return parts.string
    }

    static func draft(from entry: MCPServerEntry) -> GatewayMCPEntryDraft {
        let isHTTP = entry.transport == .http
        return GatewayMCPEntryDraft(
            name: entry.name,
            transport: isHTTP ? "http" : "stdio",
            url: isHTTP ? entry.url : nil,
            command: isHTTP ? nil : entry.command,
            args: isHTTP ? nil : entry.args,
            headers: isHTTP ? entry.headerNames.map { GatewayMCPPair(name: $0, value: nil) } : [],
            env: isHTTP ? [] : entry.envNames.map { GatewayMCPPair(name: $0, value: nil) },
            defaultEnabled: entry.isEnabled,
            allowedDomains: [],
            signInHelp: nil
        )
    }
}

/// One server: its facts, Test, Edit, tool rules and Delete. A server that runs outside the sandbox is read-only.
struct GatewayMCPServerDetail: View {
    @ObservedObject var admin: GatewayMCPAdminModel
    let server: GatewayMCPServer
    let productivity: (any ProductivityService)?
    let toolCount: Int?
    let onToolCount: (Int) -> Void

    @State private var testing = false
    @State private var testResult: GatewayMCPTestResult?
    @State private var testFailure: String?
    @State private var confirmDelete = false
    @State private var deleting = false
    @State private var deleteFailure: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        List {
            Section("Server") {
                LabeledContent("Type", value: server.transportLabel)
                if let host = server.host { LabeledContent("Address", value: host) }
                if server.transportLabel != "HTTP" { // a web address runs nothing on the Mac
                    LabeledContent("Sandbox", value: server.runsOutsideSandbox ? "Off" : "On")
                }
                if !server.allowedDomains.isEmpty {
                    LabeledContent("Allowed hosts", value: server.allowedDomains.joined(separator: ", "))
                }
                if !server.headerNames.isEmpty {
                    LabeledContent("Headers", value: server.headerNames.joined(separator: ", "))
                }
                if !server.envNames.isEmpty {
                    LabeledContent("Variables", value: server.envNames.joined(separator: ", "))
                }
                if server.transportLabel != "HTTP" || !server.headerNames.isEmpty {
                    LabeledContent("Values", value: GatewayMCPAdminCopyText.saved)
                }
                LabeledContent("On by default", value: server.defaultEnabled ? "Yes" : "No")
            }
            if server.runsOutsideSandbox {
                Section { Text(GatewayMCPAdminCopyText.hostOnly).foregroundStyle(ForkColor.textSecondary) }
            } else if server.madeByAgent {
                Section { Text(GatewayMCPAdminCopyText.agentMade).foregroundStyle(ForkColor.textSecondary) }
            } else {
                Section {
                    NavigationLink("Edit") {
                        GatewayMCPServerEditor(admin: admin, original: server, prefill: nil)
                    }
                    .accessibilityIdentifier("mcpAdminEdit")
                }
            }
            Section("Tools") {
                Button {
                    Task { await runTest() }
                } label: {
                    Label(testing ? "Testing..." : "Test", systemImage: "checkmark.seal")
                }
                .disabled(testing || server.runsOutsideSandbox)
                .accessibilityIdentifier("mcpAdminTest")
                if let failure = testFailure {
                    Text(failure).foregroundStyle(ForkColor.tone(.error))
                } else if let result = testResult {
                    ForEach(result.tools) { tool in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(tool.name)
                            if !tool.description.isEmpty {
                                Text(tool.description).font(.caption).foregroundStyle(ForkColor.textSecondary)
                            }
                        }
                    }
                } else if let toolCount {
                    Text("\(toolCount) tools found in the last test")
                } else {
                    Text("Not tested yet").foregroundStyle(ForkColor.textSecondary)
                }
                NavigationLink("Set tool rules") {
                    if let productivity {
                        ToolRulesView(service: productivity, serverId: server.id)
                    } else {
                        ToolRulesUnavailableView()
                    }
                }
                .accessibilityIdentifier("mcpAdminRules")
            }
            Section {
                Button("Delete server", role: .destructive) { confirmDelete = true }
                    .disabled(deleting)
                    .accessibilityIdentifier("mcpAdminDelete")
                if let deleteFailure {
                    Text(deleteFailure).foregroundStyle(ForkColor.tone(.error))
                }
            }
        }
        .navigationTitle(server.name)
        .navigationBarTitleDisplayMode(.inline)
        .confirmationDialog(GatewayMCPAdminCopyText.deleteTitle, isPresented: $confirmDelete, titleVisibility: .visible) {
            Button("Delete", role: .destructive) { Task { await runDelete() } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(GatewayMCPAdminCopyText.deleteMessage)
        }
    }

    private func runTest() async {
        testing = true
        testFailure = nil
        defer { testing = false }
        do {
            let result = try await admin.test(id: server.id)
            if let failure = result.failureSentence {
                testFailure = failure
                testResult = nil
            } else {
                testResult = result
                onToolCount(result.tools.count)
            }
        } catch {
            testFailure = GatewayMCPAdminError.sentence(for: error)
        }
    }

    private func runDelete() async {
        deleting = true
        deleteFailure = nil
        defer { deleting = false }
        do {
            try await admin.delete(id: server.id)
            dismiss()
        } catch {
            deleteFailure = GatewayMCPAdminError.sentence(for: error)
        }
    }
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

/// Shown for "Set tool rules" on a gateway with no productivity workspace. The rules are kept with that workspace, so
/// there is nothing to set here yet.
struct ToolRulesUnavailableView: View {
    var body: some View {
        List {
            Section {
                Text("Tool rules are kept by the productivity workspace. This gateway has none, so its rules cannot be set from this phone yet.")
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
        .navigationTitle("Tool rules")
        .navigationBarTitleDisplayMode(.inline)
    }
}
