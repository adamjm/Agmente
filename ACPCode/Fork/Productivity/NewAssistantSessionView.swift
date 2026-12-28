import SwiftUI

/// The New sandboxed session screen (plan 6.8): pick tools and the shell switch, then start.
struct NewAssistantSessionView: View {
    @StateObject private var model: NewAssistantSessionModel
    private let onStart: (String) -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    /// A row's value goes under its title at the large text sizes: beside it, both broke into single words.
    private var rowLayout: AnyLayout {
        typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s4))
            : AnyLayout(HStackLayout(spacing: ForkSpacing.s12))
    }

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
                        .forkCardRow(.only)
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        note(NewSessionCopy.agentFooter)
                        ProjectIsolationNote(runners: model.runnerChoices)
                    }
                    .forkPageRow()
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
                    rowLayout {
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: server.name)
                                .font(ForkType.rowTitle)
                            Text(verbatim: model.subtitle(for: server))
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        if !typeSize.isAccessibilitySize { Spacer(minLength: ForkSpacing.s8) }
                        // Read only: the Tools screen holds the switch (simplify 5).
                        Text(verbatim: serverStatus(server))
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                    .accessibilityElement(children: .combine)
                    .forkCardRow(ForkCardPosition(index: index, count: model.servers.count))
                }
                // A page row, not a section footer: a plain list draws a footer as a white band.
                note(NewSessionCopy.mcpToolsSwitchFooter)
                    .forkPageRow()
            })
            Section {
                sandboxRow(title: "Files", detail: NewAssistantSessionModel.filesDetail, value: "Limited", symbol: "folder")
                    .forkCardRow(ForkCardPosition(index: 0, count: 3))
                sandboxRow(title: "Network", detail: NewAssistantSessionModel.networkDetail, value: "Limited", symbol: "network")
                    .forkCardRow(ForkCardPosition(index: 1, count: 3))
                NavigationLink {
                    AssistantSessionOptionsView(model: model)
                } label: {
                    HStack(spacing: ForkSpacing.s12) {
                        Image(systemName: "slider.horizontal.3")
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text("Options")
                                .font(ForkType.rowTitle)
                                .foregroundStyle(ForkColor.textPrimary)
                            Text(model.optionsLine)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                }
                .accessibilityIdentifier("assistantOptions")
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

    /// What a server's row says about a new session: whether it gets the server, from the Tools switch.
    private func serverStatus(_ server: ProdServer) -> String {
        guard server.isReachable else { return "Unreachable" }
        return model.getsServer(server.id) ? "On for new sessions" : "Off"
    }

    private func note(_ text: String) -> some View {
        Text(verbatim: text)
            .font(ForkType.rowMeta)
            .foregroundStyle(ForkColor.textSecondary)
    }

    private func sandboxRow(title: String, detail: String, value: String, symbol: String) -> some View {
        rowLayout {
            if !typeSize.isAccessibilitySize {
                Image(systemName: symbol)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityHidden(true)
            }
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(title)
                    .font(ForkType.rowTitle)
                Text(verbatim: detail)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            if !typeSize.isAccessibilitySize { Spacer(minLength: ForkSpacing.s8) }
            Text(value)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        .accessibilityElement(children: .combine)
    }
}

/// The Options screen of a Productivity session: "Allow shell commands", off each time (simplify 5). Its own view, so
/// it follows the model while pushed, and the confirmation is presented from the screen the switch is on.
private struct AssistantSessionOptionsView: View {
    @ObservedObject var model: NewAssistantSessionModel

    var body: some View {
        List {
            Section {
                Toggle(isOn: Binding(get: { model.shellOn }, set: { model.requestShell($0) })) {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text("Allow shell commands")
                            .font(ForkType.rowTitle)
                        Text(NewAssistantSessionModel.shellDetail)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }
                .tint(ForkColor.buttonPrimary)
                .disabled(!model.shellAllowed)
                .accessibilityIdentifier("assistantAllowShell")
                .forkCardRow(.only)
                Text(verbatim: model.shellNote)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
        }
        .forkCardList()
        .navigationTitle("Options")
        .confirmationDialog(
            NewAssistantSessionModel.shellConfirmationTitle,
            isPresented: Binding(get: { model.shellConfirmationPending }, set: { if !$0 { model.cancelShell() } }),
            titleVisibility: .visible
        ) {
            Button("Turn on") { model.confirmShell() }
            Button("Cancel", role: .cancel) { model.cancelShell() }
        } message: {
            Text(NewAssistantSessionModel.shellConfirmationText)
        }
    }
}
