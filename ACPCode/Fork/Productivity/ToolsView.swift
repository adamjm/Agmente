import SwiftUI

/// The Tools screen (plan 6.6): the servers the gateway has, their state, and the routines that use them.
struct ToolsView: View {
    @StateObject private var model: ToolsModel
    private let service: any ProductivityService
    private let gate: any ProductivityGate

    private let onStart: (String) -> Void

    /// `onStart` receives the new session's id, so the host can open it.
    init(service: any ProductivityService,
         gate: any ProductivityGate = BiometricProductivityGate(),
         onStart: @escaping (String) -> Void = { _ in }) {
        self.service = service
        self.gate = gate
        self.onStart = onStart
        _model = StateObject(wrappedValue: ToolsModel(service: service))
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
                Text(ToolsModel.footer)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        .forkCardList()
        .navigationTitle("Tools")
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
                    ProdPill(text: badge.text, glyph: badge.glyph, tone: badge.tone)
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
