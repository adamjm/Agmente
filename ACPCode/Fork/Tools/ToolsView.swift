import SwiftUI
import ACPClient

/// The Tools screen (simplify 4.2): the MCP servers the gateway holds, for Settings and Productivity alike. It also
/// lists old entries still kept on this phone, so the owner can move each one to the gateway.
struct ToolsView: View {
    @StateObject private var model: ToolsModel
    @StateObject private var admin: GatewayMCPAdminModel
    private let service: any ToolsService
    private let gate: any ProductivityGate
    private let serverId: UUID?
    /// False for a gateway older than this app: it has no rule choices, so the screen says so and changes nothing.
    private let toolChoiceSupported: Bool

    @State private var legacy: [LegacyPhoneMCPEntry] = []
    @State private var legacyFailure: String?
    @State private var deleting: DeleteTarget?
    @State private var editing: EditorTarget?

    /// What a delete of the old entries asks about before it happens.
    enum DeleteTarget: Equatable {
        case one(LegacyPhoneMCPEntry)
        case all
    }

    /// The editor sheet: a new server, or an old entry being moved.
    struct EditorTarget: Identifiable {
        let id = UUID()
        var move: LegacyPhoneMCPEntry?
    }

    init(service: any ToolsService,
         gate: any ProductivityGate = BiometricProductivityGate(),
         serverId: UUID? = nil,
         toolChoiceSupported: Bool = true,
         clientProvider: @escaping () -> GatewayClient? = { nil }) {
        self.service = service
        self.gate = gate
        self.serverId = serverId
        self.toolChoiceSupported = toolChoiceSupported
        _model = StateObject(wrappedValue: ToolsModel(service: service))
        _admin = StateObject(wrappedValue: GatewayMCPAdminModel(serverId: serverId ?? UUID(), clientProvider: clientProvider))
    }

    var body: some View {
        List {
            Section {
                Text(ToolsModel.intro)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
            if !toolChoiceSupported {
                Section {
                    Label(ToolsModel.oldGatewayText, systemImage: "arrow.up.circle")
                        .font(ForkType.rowMeta)
                        .forkPageRow()
                }
            }
            if serverId != nil, !admin.canSign {
                Section {
                    NavigationLink("Approve with \(DeviceWords.here)") {
                        DeviceEnrolmentView(serverId: admin.serverId, clientProvider: { admin.client })
                    }
                    .accessibilityIdentifier("toolsApprove")
                } footer: {
                    Text("Adding, moving, editing and deleting servers need this approval.")
                }
            }
            if !legacy.isEmpty {
                legacySection
            }
            if model.isOffline {
                Section {
                    Label(model.servers.isEmpty ? "Your Mac can't be reached." : "Your Mac can't be reached. Showing the last list.", systemImage: "wifi.slash")
                        .font(ForkType.rowMeta)
                        .forkPageRow()
                }
            }
            if let message = model.errorMessage, !model.isOffline {
                Section {
                    Label(message, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(ForkColor.tone(.error))
                        .forkPageRow()
                }
            }
            if !model.hasLoaded && model.isLoading {
                Section {
                    ProgressView("Loading tools")
                        .forkPageRow()
                }
            }
            if model.hasLoaded, model.servers.isEmpty, model.errorMessage == nil {
                Section {
                    Text(ToolsModel.emptyText)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkPageRow()
                }
            }
            if toolChoiceSupported {
                ForEach(model.servers) { row in
                    serverSection(row)
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("Tools")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if serverId != nil, toolChoiceSupported {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        editing = EditorTarget()
                    } label: {
                        Label("Add server", systemImage: "plus")
                    }
                    .disabled(!admin.canSign)
                    .accessibilityIdentifier("toolsAddServer")
                }
            }
        }
        .sheet(item: $editing) { target in
            NavigationStack {
                GatewayMCPServerEditor(admin: admin, original: nil, prefill: target.move.map(GatewayMCPPhoneMove.draft)) {
                    if let entry = target.move { removeLegacy(entry) }
                    Task { await model.load() }
                }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("Cancel") { editing = nil }
                    }
                }
            }
        }
        .task {
            // An older gateway has no rule choices, so nothing is read from it (simplify 4.1).
            if toolChoiceSupported { await model.load() }
            reloadLegacy()
            await reloadAdmin()
        }
        .refreshable {
            if toolChoiceSupported { await model.load() }
            reloadLegacy()
            await reloadAdmin()
        }
        .confirmationDialog(
            deleting == .all ? "Delete the old entries from \(DeviceWords.here)?" : "Delete this entry from \(DeviceWords.here)?",
            isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
            titleVisibility: .visible,
            presenting: deleting
        ) { target in
            Button("Delete", role: .destructive) { delete(target) }
            Button("Cancel", role: .cancel) {}
        } message: { _ in
            Text("The stored values are deleted too. Servers already on the gateway are not changed.")
        }
    }

    /// The gateway's list, and whether this iPhone may sign a change to it.
    private func reloadAdmin() async {
        guard serverId != nil else { return }
        await admin.reload()
        await admin.refreshApproval()
    }

    // MARK: Rows

    private func serverSection(_ row: ToolsServer) -> some View {
        Section {
            NavigationLink {
                ToolServerView(serverId: row.id, service: service, gate: gate, admin: admin)
            } label: {
                serverRow(row)
            }
            .accessibilityIdentifier("toolsServer.\(row.id)")
            if let on = model.isOnForNewSessions(row.id) {
                Toggle("On for new sessions", isOn: Binding(
                    get: { on },
                    set: { new in Task { await model.setOnForNewSessions(new, serverId: row.id) } }
                ))
                .tint(ForkColor.buttonPrimary)
                .disabled(model.isSwitching(row.id) || model.isOffline)
                .accessibilityIdentifier("toolsServerDefault.\(row.id)")
            }
            if let failure = model.switchFailures[row.id] {
                Text(failure).foregroundStyle(ForkColor.tone(.error))
            }
        } footer: {
            if row.id == model.servers.last?.id {
                Text(ToolsModel.footer)
            }
        }
    }

    private func serverRow(_ row: ToolsServer) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(alignment: .firstTextBaseline) {
                Image(systemName: ProdToolCopy.symbol(for: row.server))
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityHidden(true)
                Text(ToolText.line(row.server.name))
                    .font(ForkType.rowTitle)
            }
            if row.server.toReview > 0 {
                Text("\(row.server.toReview) to review")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.tone(.approval))
            }
            Text(Self.summary(row.server))
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            if !row.server.isReachable {
                Text("Not reachable")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.tone(.error))
            }
        }
    }

    /// "2 allowed · 1 ask · 3 off" for the tools on the server.
    static func summary(_ server: ProdServer) -> String {
        "\(server.count(.runs)) allowed · \(server.count(.asks)) ask · \(server.count(.off)) off"
    }

    // MARK: Old entries

    private var legacySection: some View {
        Section {
            ForEach(legacy) { entry in
                legacyRow(entry)
            }
            if legacy.count > 1 {
                Button("Delete all from \(DeviceWords.here)", role: .destructive) { deleting = .all }
                    .accessibilityIdentifier("toolsLegacyRemoveAll")
            }
            if let legacyFailure {
                Text(legacyFailure).foregroundStyle(ForkColor.tone(.error))
            }
        } header: {
            Text(legacy.count == 1 ? "Move 1 server to the gateway" : "Move \(legacy.count) servers to the gateway")
        } footer: {
            Text("These are only on \(DeviceWords.here) and are no longer sent to any session. To move one, type its secret values again.")
        }
    }

    private func legacyRow(_ entry: LegacyPhoneMCPEntry) -> some View {
        let onGateway = GatewayMCPPhoneMove.isOnGateway(entry, servers: admin.servers)
        return VStack(alignment: .leading, spacing: 4) {
            Text(ToolText.line(entry.name)).font(ForkType.rowTitle)
            Text(entry.isHTTP ? ToolText.line(entry.url ?? "Web address") : "Program on the Mac")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            if onGateway {
                Text(GatewayMCPAdminCopyText.alsoOnGateway)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            // Borderless, or the whole row would press both.
            if !onGateway {
                Button("Move to the gateway") { editing = EditorTarget(move: entry) }
                    .buttonStyle(.borderless)
                    .frame(minHeight: 44)
                    .disabled(!admin.canSign)
                    .accessibilityIdentifier("toolsLegacyMove.\(entry.id)")
            }
            Button("Delete from \(DeviceWords.here)", role: .destructive) { deleting = .one(entry) }
                .buttonStyle(.borderless)
                .frame(minHeight: 44)
                .accessibilityIdentifier("toolsLegacyRemove.\(entry.id)")
        }
    }

    private func reloadLegacy() {
        guard let serverId else {
            legacy = []
            return
        }
        legacy = LegacyPhoneMCPStore.entries(serverId: serverId)
    }

    private func removeLegacy(_ entry: LegacyPhoneMCPEntry) {
        guard let serverId else { return }
        do {
            try LegacyPhoneMCPStore.remove(entry.id, serverId: serverId)
            legacyFailure = nil
        } catch {
            legacyFailure = "The entry could not be removed from \(DeviceWords.here). Nothing else changed."
        }
        reloadLegacy()
    }

    private func delete(_ target: DeleteTarget) {
        switch target {
        case .one(let entry):
            removeLegacy(entry)
        case .all:
            guard let serverId else { return }
            do {
                try LegacyPhoneMCPStore.removeAll(serverId: serverId)
                legacyFailure = nil
            } catch {
                legacyFailure = "The entries could not be removed from \(DeviceWords.here)."
            }
            reloadLegacy()
        }
    }
}
