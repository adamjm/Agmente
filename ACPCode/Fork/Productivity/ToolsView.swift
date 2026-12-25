import SwiftUI
import ACPClient

/// The Tools screen (plan 6.6): the servers the gateway has, their state, and the routines that use them.
struct ToolsView: View {
    @StateObject private var model: ToolsModel
    private let service: any ProductivityService
    private let gate: any ProductivityGate

    private let onStart: (String) -> Void
    /// The gateway's MCP admin (goals Phase 24): when set, the screen's "Add server" opens the same editor as Settings.
    private let mcpServerId: UUID?
    @StateObject private var mcpAdmin: GatewayMCPAdminModel
    @State private var showingNewServer = false

    /// `onStart` receives the new session's id, so the host can open it. `mcpServerId` is set only for a gateway
    /// that offers `mcpAdmin`.
    init(service: any ProductivityService,
         gate: any ProductivityGate = BiometricProductivityGate(),
         onStart: @escaping (String) -> Void = { _ in },
         mcpServerId: UUID? = nil,
         mcpClient: @escaping () -> GatewayClient? = { nil }) {
        self.service = service
        self.gate = gate
        self.onStart = onStart
        self.mcpServerId = mcpServerId
        _model = StateObject(wrappedValue: ToolsModel(service: service))
        _mcpAdmin = StateObject(wrappedValue: GatewayMCPAdminModel(serverId: mcpServerId ?? UUID(), clientProvider: mcpClient))
    }

    var body: some View {
        List {
            Section {
                Text(ToolsModel.intro)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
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
            if !model.ready.isEmpty {
                serverSection("Set up", model.ready)
            }
            if !model.needsAttention.isEmpty {
                serverSection("Needs attention", model.needsAttention)
            }
            if let title = model.routineTitle {
                Section {
                    NavigationLink {
                        RoutinesView(service: service, gate: gate)
                    } label: {
                        HStack(spacing: ForkSpacing.s12) {
                            Image(systemName: "arrow.2.squarepath")
                                .foregroundStyle(ForkColor.textSecondary)
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                                Text(verbatim: title)
                                    .font(ForkType.rowTitle)
                                if let detail = model.routineDetail {
                                    Text(verbatim: detail)
                                        .font(ForkType.rowMeta)
                                        .foregroundStyle(ForkColor.textSecondary)
                                }
                            }
                        }
                        .accessibilityElement(children: .combine)
                    }
                    .disabled(model.isOffline)
                    .forkCardRow(.only)
                } header: {
                    ForkSectionHeader(title: "Used by")
                }
            }
            Section {
                Text(mcpServerId == nil ? ToolsModel.footer : ToolsModel.footerWithAdmin)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        .forkCardList()
        .navigationTitle("Tools")
        .toolbar {
            if mcpServerId != nil {
                ToolbarItem(placement: .primaryAction) {
                    Button { showingNewServer = true } label: { Label("Add server", systemImage: "plus") }
                        .accessibilityIdentifier("toolsAddServer")
                }
            }
        }
        .navigationDestination(isPresented: $showingNewServer) {
            GatewayMCPServerEditor(admin: mcpAdmin, original: nil, prefill: nil)
        }
        .task { await model.load() }
        .refreshable { await model.load() }
        .forkFooter {
            NavigationLink {
                NewAssistantSessionView(service: service, onStart: onStart)
            } label: {
                Text("Start a session with tools")
                    .frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(model.isOffline)
        }
    }

    @ViewBuilder
    private func serverSection(_ title: String, _ servers: [ProdServer]) -> some View {
        Section {
            ForEach(Array(servers.enumerated()), id: \.element.id) { index, server in
                serverRow(server)
                    .forkCardRow(ForkCardPosition(index: index, count: servers.count))
            }
        } header: {
            ForkSectionHeader(title: title)
        }
    }

    @ViewBuilder
    private func serverRow(_ server: ProdServer) -> some View {
        NavigationLink {
            ToolRulesView(service: service, serverId: server.id, gate: gate)
        } label: {
            HStack(alignment: .top, spacing: ForkSpacing.s12) {
                Image(systemName: ProdToolCopy.symbol(for: server))
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                    Text(verbatim: server.name)
                        .font(ForkType.rowTitle)
                    Text(verbatim: model.detail(for: server))
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                Spacer(minLength: ForkSpacing.s8)
                if let badge = model.badge(for: server) {
                    ForkBadge(text: badge.text, glyph: badge.glyph, tone: badge.tone)
                }
            }
            .accessibilityElement(children: .combine)
            .accessibilityLabel(accessibilityLabel(for: server))
        }
        .disabled(model.isOffline)
    }

    private func accessibilityLabel(for server: ProdServer) -> String {
        var parts = [server.name]
        if let attention = model.attentionText(for: server) {
            parts.append(attention)
        } else {
            parts.append(model.summary(for: server))
        }
        if let badge = model.badge(for: server) {
            parts.append(badge.text)
        }
        return parts.joined(separator: ", ")
    }
}
