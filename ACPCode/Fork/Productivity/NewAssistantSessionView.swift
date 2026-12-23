import SwiftUI

/// The New sandboxed session screen (plan 6.8): pick tools and the shell switch, then start.
struct NewAssistantSessionView: View {
    @StateObject private var model: NewAssistantSessionModel
    private let onStart: (String) -> Void

    init(service: any ProductivityService, onStart: @escaping (String) -> Void) {
        _model = StateObject(wrappedValue: NewAssistantSessionModel(service: service))
        self.onStart = onStart
    }

    var body: some View {
        List {
            if model.isOffline {
                Section {
                    Label("Your Mac can't be reached. You can't start a session now.", systemImage: "wifi.slash")
                        .font(ForkType.rowMeta)
                }
            }
            if let message = model.errorMessage, !model.isOffline {
                Section {
                    Label(message, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(ForkColor.tone(.error))
                }
            }
            Section {
                HStack(spacing: ForkSpacing.s12) {
                    Image(systemName: "sparkles")
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(NewAssistantSessionModel.assistantTitle)
                            .font(ForkType.rowTitle)
                        Text(NewAssistantSessionModel.assistantDetail)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }
                .accessibilityElement(children: .combine)
            }
            Section("Tools") {
                if model.isLoading && !model.hasLoaded {
                    ProgressView("Loading tools")
                }
                if model.hasLoaded && model.servers.isEmpty {
                    Text("No tool servers yet. Add one on your Mac, or start without tools.")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                ForEach(model.servers, id: \.id) { server in
                    Toggle(isOn: toolBinding(server.id)) {
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: server.name)
                                .font(ForkType.rowTitle)
                            Text(verbatim: model.subtitle(for: server))
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                    .disabled(!server.isReachable)
                }
            }
            Section("Sandbox") {
                sandboxRow(title: "Files", detail: NewAssistantSessionModel.filesDetail, value: "Limited", symbol: "folder")
                sandboxRow(title: "Network", detail: NewAssistantSessionModel.networkDetail, value: "Limited", symbol: "network")
                Toggle(isOn: shellBinding) {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text("Shell commands")
                            .font(ForkType.rowTitle)
                        Text(NewAssistantSessionModel.shellDetail)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }
            }
            Section {
                Text(NewAssistantSessionModel.sandboxNote)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
        .navigationTitle("New session")
        .task { await model.load() }
        .refreshable { await model.load() }
        .confirmationDialog(
            NewAssistantSessionModel.shellConfirmationTitle,
            isPresented: shellDialogBinding,
            titleVisibility: .visible
        ) {
            Button("Turn on") { model.confirmShell() }
            Button("Cancel", role: .cancel) { model.cancelShell() }
        } message: {
            Text(NewAssistantSessionModel.shellConfirmationText)
        }
        .safeAreaInset(edge: .bottom) {
            Button {
                Task { await model.start(onStart: onStart) }
            } label: {
                Text(model.isStarting ? "Starting" : (model.startedSessionId == nil ? "Start session" : "Session started"))
                    .frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(!model.canStart)
            .padding(ForkSpacing.s16)
            .background(.bar)
        }
    }

    private func toolBinding(_ id: String) -> Binding<Bool> {
        Binding(get: { model.isOn(id) }, set: { model.setEnabled(id, $0) })
    }

    private var shellBinding: Binding<Bool> {
        Binding(get: { model.shellOn }, set: { model.requestShell($0) })
    }

    private var shellDialogBinding: Binding<Bool> {
        Binding(get: { model.shellConfirmationPending }, set: { if !$0 { model.cancelShell() } })
    }

    private func sandboxRow(title: String, detail: String, value: String, symbol: String) -> some View {
        HStack(spacing: ForkSpacing.s12) {
            Image(systemName: symbol)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(title)
                    .font(ForkType.rowTitle)
                Text(verbatim: detail)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            Spacer(minLength: ForkSpacing.s8)
            Text(value)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        .accessibilityElement(children: .combine)
    }
}
