import SwiftUI
import ACPClient

/// Review of one agent folder before import (plan 25.2). Every file is shown in full. Import needs no problems,
/// every tool file shown, and the gateway's answer.
struct BuilderReviewView: View {
    @StateObject private var model: BuilderReviewModel
    /// Lengths above this get a "Show all" button; the rest is shown at once.
    static let collapseOver = 4_000
    @State private var expanded: Set<String> = []

    /// Opens the rehearsal of the imported routine (handled by the Routines screen).
    private let onRehearse: (String) -> Void
    private let onDone: () -> Void
    /// The productivity service, for the choices of the new tools. Nil when the area is not available.
    private let productivity: ProductivityService?
    /// The server the review belongs to, and its client, for the "Approve with this iPhone" screen.
    private let serverId: UUID
    private let client: GatewayClient

    init(model: BuilderReviewModel, productivity: ProductivityService?, serverId: UUID, client: GatewayClient,
         onRehearse: @escaping (String) -> Void, onDone: @escaping () -> Void = {}) {
        _model = StateObject(wrappedValue: model)
        self.productivity = productivity
        self.serverId = serverId
        self.client = client
        self.onRehearse = onRehearse
        self.onDone = onDone
    }

    var body: some View {
        List {
            switch model.phase {
            case .loading:
                Section { ProgressView("Reading the agent") }
            case .failed(let message):
                Section {
                    Text(message).foregroundStyle(.red)
                    Button("Try again") { Task { await model.load() } }
                }
            case .importing:
                Section { ProgressView("Importing") }
            case .imported(let version, let routineId):
                Section {
                    Text("Saved as version \(version), turned off. Rehearse it before you turn it on.")
                        .font(ForkType.rowTitle)
                    Button("Rehearse it") { onRehearse(routineId) }
                        .accessibilityIdentifier("builderRehearse")
                    ForEach(model.importedTools, id: \.id) { tool in
                        if let productivity {
                            NavigationLink("Choose what \(ToolText.line(tool.name)) may do") {
                                BuilderToolRulesView(gatewayId: serverId, toolServerId: tool.id, service: productivity,
                                                     clientProvider: { client })
                            }
                            .accessibilityIdentifier("builderToolRules.\(tool.id)")
                        }
                    }
                    Button("Done", action: onDone)
                }
            case .loaded:
                if let check = model.check {
                    loadedBody(check)
                }
            }
            if let notice = model.notice {
                Section { Text(notice).foregroundStyle(.secondary) }
            }
        }
        .navigationTitle("Review")
        .task { await model.appear() }
    }

    @ViewBuilder
    private func loadedBody(_ check: GatewayAgentCheck) -> some View {
        if !check.problems.isEmpty {
            Section("Problems") {
                ForEach(check.problems, id: \.self) { Text($0).foregroundStyle(.red) }
            }
        }
        Section("Agent") {
            Text(check.name.isEmpty ? check.slug : check.name).font(ForkType.rowTitle)
            if !check.description.isEmpty { Text(check.description) }
            if let schedule = GatewayScheduleWords.describe(check.schedule) {
                LabeledContent("Schedule", value: schedule)
            } else {
                LabeledContent("Schedule", value: "Not set")
            }
        }
        Section("Servers") {
            if check.servers.isEmpty { Text("No servers").foregroundStyle(.secondary) }
            ForEach(check.servers, id: \.name) { server in
                LabeledContent(server.name, value: server.found ? (server.isTool ? "Tool in this agent" : "Found") : "Missing on this gateway")
            }
        }
        if !check.tools.isEmpty {
            Section("Tools (start Off)") {
                ForEach(check.tools, id: \.name) { tool in
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(tool.name).font(ForkType.rowTitle)
                        Text("Program: \(tool.command), entry: \(tool.entry)").font(ForkType.rowMeta)
                        Text("Allowed hosts: " + (tool.allowedDomains.isEmpty ? "none" : tool.allowedDomains.joined(separator: ", ")))
                            .font(ForkType.rowMeta)
                    }
                }
            }
        }
        if let changes = check.changes, !changes.isEmpty {
            Section("Changed since the last import") {
                ForEach(changes.added, id: \.self) { Text("Added: \($0)") }
                ForEach(changes.changed, id: \.self) { Text("Changed: \($0)") }
                ForEach(changes.removed, id: \.self) { Text("Removed: \($0)") }
            }
        }
        Section("Files") {
            ForEach(check.files, id: \.path) { file in
                fileRow(file)
            }
        }
        Section {
            if let hint = model.pendingToolFileHint {
                Text(hint).font(ForkType.rowMeta).foregroundStyle(.secondary)
            }
            if model.needsDeviceKey {
                NavigationLink("Approve with \(DeviceWords.here)") {
                    DeviceEnrolmentView(serverId: serverId, clientProvider: { client })
                }
                .accessibilityIdentifier("builderApproveDevice")
                Text("A tool needs \(DeviceWords.here)'s approval before it can be imported.")
                    .font(ForkType.rowMeta).foregroundStyle(.secondary)
            }
            Button {
                Task { await model.importAgent() }
            } label: {
                Label("Import", systemImage: "square.and.arrow.down").frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(!model.canImport)
            .accessibilityIdentifier("builderImport")
        }
    }

    /// A tool file counts as shown only when its whole text is on screen, so a collapsed one does not count.
    private func markShownIfWhole(_ file: GatewayAgentFile) {
        guard BuilderReviewModel.isToolFile(file.path) else { return }
        let whole = file.content.map { $0.count <= Self.collapseOver || expanded.contains(file.path) } ?? true
        if whole { model.markShown(file.path) }
    }

    @ViewBuilder
    private func fileRow(_ file: GatewayAgentFile) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text(file.path).font(ForkType.rowTitle)
            if file.binary || file.content == nil {
                Text("Not text, \(file.bytes) bytes. SHA-256 \(file.sha256 ?? "unknown")")
                    .font(.system(.footnote, design: .monospaced))
            } else if let content = file.content {
                let isLong = content.count > Self.collapseOver
                let shown = isLong && !expanded.contains(file.path) ? String(content.prefix(Self.collapseOver)) : content
                Text(shown)
                    .font(.system(.footnote, design: .monospaced))
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .textSelection(.enabled)
                if isLong && !expanded.contains(file.path) {
                    Text("Hidden: \(content.count - Self.collapseOver) characters")
                        .font(ForkType.rowMeta).foregroundStyle(.orange)
                    Button("Show all") { expanded.insert(file.path) }
                }
            }
        }
        .onAppear { markShownIfWhole(file) }
        .onChange(of: expanded) { _, _ in markShownIfWhole(file) }
    }
}

/// One imported tool's server, opened from the builder review (simplify 4.2). The admin model is held here, so it
/// survives the screen's redraws.
private struct BuilderToolRulesView: View {
    @StateObject private var admin: GatewayMCPAdminModel
    private let toolServerId: String
    private let service: any ToolsService

    init(gatewayId: UUID, toolServerId: String, service: any ToolsService, clientProvider: @escaping () -> GatewayClient?) {
        self.toolServerId = toolServerId
        self.service = service
        _admin = StateObject(wrappedValue: GatewayMCPAdminModel(serverId: gatewayId, clientProvider: clientProvider))
    }

    var body: some View {
        ToolServerView(serverId: toolServerId, service: service, gate: BiometricProductivityGate(), admin: admin)
    }
}
