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
            if model.runnerChoices.count >= 2 {
                NewSessionSection(header: NewSessionCopy.agentHeader, content: {
                    NewSessionRunnerPicker(runners: model.runnerChoices, selection: Binding(
                        get: { model.runnerId ?? model.runnerChoices[0].id },
                        set: { model.chooseRunner($0) }
                    ), identifier: "assistantRunner")
                }, footer: {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(NewSessionCopy.agentFooter)
                        ProjectIsolationNote(runners: model.runnerChoices)
                    }
                })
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
                .forkCardRow(.only)
            }
            NewSessionSection(header: NewSessionCopy.mcpHeader, content: {
                if model.isLoading && !model.hasLoaded {
                    ProgressView("Loading tools")
                        .forkCardRow(.only)
                }
                if model.hasLoaded && model.servers.isEmpty {
                    Text("No tool servers yet. Add one on your Mac, or start without tools.")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkCardRow(.only)
                }
                ForEach(Array(model.servers.enumerated()), id: \.element.id) { index, server in
                    Toggle(isOn: toolBinding(server.id)) {
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: server.name)
                                .font(ForkType.rowTitle)
                            Text(verbatim: model.subtitle(for: server))
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                        .tint(ForkColor.buttonPrimary)
                    .disabled(!server.isReachable)
                    .forkCardRow(ForkCardPosition(index: index, count: model.servers.count))
                }
            }, footer: {
                Text(NewSessionCopy.mcpWorkspace)
            })
            Section {
                sandboxRow(title: "Files", detail: NewAssistantSessionModel.filesDetail, value: "Limited", symbol: "folder")
                    .forkCardRow(ForkCardPosition(index: 0, count: 3))
                sandboxRow(title: "Network", detail: NewAssistantSessionModel.networkDetail, value: "Limited", symbol: "network")
                    .forkCardRow(ForkCardPosition(index: 1, count: 3))
                Toggle(isOn: shellBinding) {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text("Shell commands")
                            .font(ForkType.rowTitle)
                        Text(NewAssistantSessionModel.shellDetail)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }
                    .tint(ForkColor.buttonPrimary)
                .disabled(!model.shellAllowed)
                .forkCardRow(ForkCardPosition(index: 2, count: 3))
            } header: {
                ForkSectionHeader(title: "Sandbox")
            }
            Section {
                Text(NewAssistantSessionModel.sandboxNote)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        .forkCardList()
        .navigationTitle("New session")
        .task {
            model.setRunnerChoices(BuilderAvailability.shared.productivityRunners)
            await model.load()
        }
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
        .forkFooter {
            Button {
                Task { await model.start(onStart: onStart) }
            } label: {
                Text(model.isStarting ? "Starting" : (model.startedSessionId == nil ? "Start session" : "Session started"))
                    .frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(!model.canStart)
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
