import SwiftUI
import ACPClient

/// The words, accessibility text and colour of a project's agent state (D-102). Unknown has no words and
/// shows nothing.
enum GatewayAgentStatePresentation {
    static func label(_ agent: GatewayAgentState) -> String? {
        switch agent {
        case .stopped: return "Idle"
        case .starting: return "Starting"
        case .running: return "Running"
        case .stopping: return "Stopping"
        case .unknown: return nil
        }
    }

    static func accessibilityLabel(_ agent: GatewayAgentState) -> String? {
        switch agent {
        case .stopped: return "Agent idle"
        case .starting: return "Agent starting"
        case .running: return "Agent running"
        case .stopping: return "Agent stopping"
        case .unknown: return nil
        }
    }

    /// Only a running agent shows a progress indicator.
    static func showsProgress(_ agent: GatewayAgentState) -> Bool { agent == .running }
}

/// A project's agent state on its header in the gateway home.
struct GatewayAgentStateLabel: View {
    let projectId: String
    let agent: GatewayAgentState

    var body: some View {
        if let text = GatewayAgentStatePresentation.label(agent) {
            HStack(spacing: 5) {
                if GatewayAgentStatePresentation.showsProgress(agent) {
                    ProgressView()
                        .controlSize(.mini)
                }
                Text(text)
                    .font(.caption.weight(.semibold))
            }
            .foregroundStyle(agent == .running ? Color.blue : Color.secondary)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(GatewayAgentStatePresentation.accessibilityLabel(agent) ?? text)
            .accessibilityIdentifier("gatewayProjectState.\(projectId)")
        }
    }
}

/// Sessions grouped by project, newest first, with a status badge and an unread count (FR-26).
struct GatewayHomeSections: View {
    @ObservedObject var home: GatewayHomeModel
    let search: String
    var git: GitStore?
    let open: (String) -> Void
    /// The runners the gateway lists. With two or more, session rows show their runner.
    var runners: [GatewayRunner] = []
    /// The project whose Upload File sheet is open (D-115).
    @State private var uploadProject: GatewayProject?

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            if let message = home.errorMessage {
                Label(message, systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(.orange)
                    .accessibilityIdentifier("gatewayHomeError")
            }
            let sections = home.sections(search: search)
            if sections.isEmpty && home.hasLoaded {
                Text(search.isEmpty ? "No projects yet. Register one on the gateway to start a session." : "No matching sessions")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity)
                    .padding(.top, 28)
                    .accessibilityIdentifier("gatewayHomeEmpty")
            }
            ForEach(sections) { section in
                VStack(alignment: .leading, spacing: 10) {
                    HStack(spacing: 8) {
                        Image(systemName: "folder")
                        Text(section.title).font(.headline)
                        if section.unread > 0 {
                            Text("\(section.unread)")
                                .font(.caption2.weight(.bold))
                                .padding(.horizontal, 7).padding(.vertical, 2)
                                .background(Capsule().fill(ForkColor.buttonPrimary))
                                .foregroundStyle(.white)
                        }
                        if let agent = home.agentState(for: section.id) {
                            GatewayAgentStateLabel(projectId: section.id, agent: agent)
                        }
                        Spacer()
                        if let git, section.project != nil, git.supportsGit {
                            GitHomeChip(store: git, projectId: section.id)
                        }
                        if let project = section.project {
                            Menu {
                                Button("Upload File", systemImage: "square.and.arrow.up") { uploadProject = project }
                                    .accessibilityIdentifier("gatewayUploadFile.\(project.id)")
                            } label: {
                                Image(systemName: "ellipsis.circle")
                            }
                            .accessibilityLabel("Project actions for \(project.name)")
                            .accessibilityIdentifier("gatewayProjectActions.\(project.id)")
                        }
                    }
                    .foregroundStyle(.secondary)
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("gatewayProject.\(section.id)")
                    if section.sessions.isEmpty {
                        Text("No sessions yet").font(.footnote).foregroundStyle(.tertiary)
                    }
                    ForEach(section.sessions) { session in
                        Button { open(session.sessionId) } label: { GatewaySessionRow(session: session, secondary: GatewaySessionRunnerRules.sessionLabel(session, project: section.project, runners: runners)).overlay(alignment: .bottom) { GatewayContextBar(usage: home.usage[session.sessionId]) } }
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("gatewaySession.\(session.sessionId)")
                    }
                }
            }
        }
        .sheet(item: $uploadProject) { project in
            GatewayFileUploadSheet(projectId: project.id, projectName: project.name, clientProvider: { home.uploadClient() }, onClose: { uploadProject = nil })
        }
    }
}

struct GatewaySessionRow: View {
    let session: GatewaySession
    /// The runner (and branch) label, shown only with two or more runners.
    var secondary: String?

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text(session.title ?? SessionTitle.untitled)
                    .font(.body.weight(.semibold))
                    .lineLimit(1)
                if let date = session.lastActivityDate {
                    Text(date, style: .relative)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if let secondary {
                    Text(secondary)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .accessibilityIdentifier("sessionRunnerLabel")
                }
            }
            Spacer()
            ForkStatusPill(kind: ForkStatusKind(session.status))
            if session.unread > 0 {
                Text("\(session.unread)")
                    .font(.caption2.weight(.bold))
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(Capsule().fill(ForkColor.buttonPrimary))
                    .foregroundStyle(.white)
                    .accessibilityLabel("\(session.unread) unread")
            }
            Image(systemName: "chevron.right")
                .font(.footnote.weight(.semibold))
                .foregroundStyle(.tertiary)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .sessionCardStyle()
    }
}

/// New session for a gateway server: pick a project, not a path (FR-26). The first project is the
/// default; Create stays off while there is no project to start in.
struct GatewayNewSessionSheet: View {
    let projects: [GatewayProject]
    /// True when the connection's working directory is blank: the sheet starts on the gateway's working_dir project.
    let blankWorkingDirectory: Bool
    let onCancel: () -> Void
    /// Starts the session. Returns the gateway's message when it could not be started (a worktree that was refused),
    /// else nil and the caller closes the sheet.
    let onCreate: (GatewayProject, [String]?, GatewayNewSessionChoice) async -> String?
    /// The runners the gateway lists and its default (per-session runner). The Agent picker shows with two or more.
    let runners: [GatewayRunner]
    let defaultRunner: String?
    /// The project for which a prepared first message waits (an agent's), or nil.
    let preparedMessageProjectId: String?
    @State private var selection: String?
    @State private var runnerState: GatewayNewSessionRunnerState
    /// What the person typed as the first message. Start sends it. It is kept while the person looks at Options and
    /// comes back (the sheet keeps its state).
    @State private var firstMessage = ""
    /// Left before Options opens: a keyboard that comes back on return covers the rows below it and the list does
    /// not scroll past it.
    @FocusState private var messageFocused: Bool
    /// The approval of this session (simplify 5). It starts at "Ask me" each time and is never remembered.
    @State private var approval: GatewayApprovalChoice = .askMe
    @State private var controlChoice = RunnerControlChoice(model: nil, mode: nil)
    private let controlOffer: (String) -> RunnerControlMemory.Offer?
    @State private var startMessage: String?
    @State private var isStarting = false
    @StateObject private var mcp: GatewayMCPCatalogModel

    /// `initialSelection` is the project the home has selected (D-091), when it is still listed.
    /// `mcpClient` gives the gateway client for the MCP servers section (D-107).
    init(
        projects: [GatewayProject],
        initialSelection: String? = nil,
        blankWorkingDirectory: Bool = false,
        mcpClient: @escaping () -> GatewayClient? = { nil },
        runners: [GatewayRunner] = [],
        defaultRunner: String? = nil,
        controlOffer: @escaping (String) -> RunnerControlMemory.Offer? = { _ in nil },
        preparedMessageProjectId: String? = nil,
        onCancel: @escaping () -> Void,
        onCreate: @escaping (GatewayProject, [String]?, GatewayNewSessionChoice) async -> String?
    ) {
        self.projects = projects
        self.blankWorkingDirectory = blankWorkingDirectory
        self.runners = runners
        self.defaultRunner = defaultRunner
        self.controlOffer = controlOffer
        self.preparedMessageProjectId = preparedMessageProjectId
        self.onCancel = onCancel
        self.onCreate = onCreate
        _selection = State(initialValue: initialSelection)
        _runnerState = State(initialValue: GatewayNewSessionRunnerState(
            runners: runners,
            defaultRunner: defaultRunner,
            project: gatewayNewSessionChosenProject(projects, selection: initialSelection, blankWorkingDirectory: blankWorkingDirectory)
        ))
        _mcp = StateObject(wrappedValue: GatewayMCPCatalogModel(clientProvider: mcpClient))
    }

    private var chosen: GatewayProject? {
        gatewayNewSessionChosenProject(projects, selection: selection, blankWorkingDirectory: blankWorkingDirectory)
    }

    /// The runner the session will use, by its real id: the one named, else the project's own (FR-89). The memory
    /// and the menus use this key, so "project default" is never a separate record.
    private var resolvedRunnerKey: String {
        RunnerControlMemory.key(namedRunner: runnerState.choice().runner, projectRunner: chosen?.runner ?? defaultRunner)
    }

    /// The second line of the Options row: what differs from the default, or "Default" (simplify 5).
    private var optionsSummary: String {
        let offer = controlOffer(resolvedRunnerKey)
        let modelName = controlChoice.model.flatMap { id in offer?.modelChoices.first { $0.id == id }?.name }
        let modeName = controlChoice.mode.flatMap { id in offer?.modes?.availableModes.first { $0.id == id }?.name }
        let defaults = Set(mcp.servers.filter(\.defaultEnabled).map(\.id))
        return NewSessionOptionsSummary.line(
            modelName: modelName,
            modeName: modeName,
            toolsDiffer: mcp.showsSection && NewSessionOptionsSummary.toolsDiffer(enabled: Set(mcp.enabled), defaults: defaults),
            toolsFailed: mcp.phase == .failed,
            approval: approval,
            separateCopy: runnerState.worktree
        )
    }

    var body: some View {
        NavigationStack {
            List {
                NewSessionSection(header: NewSessionCopy.placeHeader, content: {
                    ForEach(projects) { project in
                    Button {
                        selection = project.id
                    } label: {
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(project.name).foregroundStyle(ForkColor.textPrimary)
                                Text(project.path).font(.caption).foregroundStyle(ForkColor.textSecondary).lineLimit(1).truncationMode(.middle)
                            }
                            Spacer()
                            if chosen?.id == project.id { Image(systemName: "checkmark").foregroundStyle(Color.accentColor) }
                        }
                    }
                    .accessibilityIdentifier("gatewayProjectChoice.\(project.id)")
                }
                }, footer: {
                    Text(NewSessionCopy.placeFooter)
                })
                if !GatewaySessionRunnerRules.choices(runners).isEmpty {
                    runnerSection
                }
                messageSection
                optionsSection
                if let startMessage {
                    Section {
                        Text(startMessage)
                            .font(.footnote)
                            .foregroundStyle(.red)
                            .accessibilityIdentifier("newSessionError")
                    }
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .task { await mcp.load(projectId: chosen?.id) }
            .onChange(of: chosen?.id) { _, id in
                mcp.selectProject(id)
                runnerState.select(project: chosen)
                startMessage = nil
            }
            .onChange(of: resolvedRunnerKey) { _, _ in controlChoice = RunnerControlChoice(model: nil, mode: nil) }
            .overlay {
                if projects.isEmpty {
                    Text("No projects. Add one on the gateway.")
                        .foregroundStyle(.secondary)
                        .multilineTextAlignment(.center)
                        .padding()
                        .accessibilityIdentifier("gatewayNoProjects")
                }
            }
            .navigationTitle("New Session")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel", action: onCancel) }
                ToolbarItem(placement: .confirmationAction) {
                    Button(NewSessionFirstMessage.buttonTitle(sending: messageToSend)) {
                        if let project = chosen, gatewayNewSessionCwd(selectedProjectPath: project.path) != nil {
                            let ids = mcp.idsToSend
                            var choice = runnerState.choice(autoApprove: approval.isOn)
                            choice.controls = RunnerControlChoice(
                                model: controlChoice.model,
                                mode: controlChoice.mode,
                                runnerId: resolvedRunnerKey
                            )
                            choice.firstMessage = messageToSend ?? ""
                            isStarting = true
                            startMessage = nil
                            Task {
                                startMessage = await onCreate(project, ids, choice)
                                isStarting = false
                            }
                        }
                    }
                    .disabled(isStarting || chosen == nil || gatewayNewSessionCwd(selectedProjectPath: chosen?.path) == nil)
                    .accessibilityIdentifier("gatewayCreateSession")
                }
            }
        }
    }

    private var messageToSend: String? {
        NewSessionFirstMessage.toSend(firstMessage, preparedProjectId: preparedMessageProjectId, chosenId: chosen?.id)
    }

    /// The first message: typed here and sent by Start. Where an agent's message waits, nothing is typed.
    @ViewBuilder
    private var messageSection: some View {
        if let preparedMessageProjectId, preparedMessageProjectId == chosen?.id {
            NewSessionSection(header: NewSessionCopy.messageHeader, content: {
                Text(NewSessionCopy.preparedMessageFooter)
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("newSessionPreparedMessage")
            })
        } else {
            NewSessionSection(header: NewSessionCopy.messageHeader, content: {
                TextField("Message the agent", text: $firstMessage, axis: .vertical)
                    .lineLimit(3...8)
                    .focused($messageFocused)
                    .accessibilityIdentifier("newSessionFirstMessage")
            }, footer: {
                Text(NewSessionCopy.messageFooter)
            })
        }
    }

    /// One row that opens model, mode, tools, approval and the separate copy (simplify 5). Its second line says what
    /// differs from the default.
    @ViewBuilder
    private var optionsSection: some View {
        NewSessionSection(header: NewSessionCopy.optionsHeader, content: {
            NavigationLink {
                NewSessionOptionsView(
                    controlChoice: $controlChoice,
                    offer: controlOffer(resolvedRunnerKey),
                    approval: $approval,
                    mcp: mcp,
                    runnerHasProxy: NewSessionCopy.runnerHasProxy(runners, id: resolvedRunnerKey),
                    offersWorktree: runnerState.offersWorktree,
                    worktreeExplanation: runnerState.worktreeExplanation,
                    separateCopy: Binding(
                        get: { runnerState.worktree },
                        set: { runnerState.setWorktree($0) }
                    )
                )
                .onAppear { messageFocused = false }
            } label: {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Options")
                        .foregroundStyle(ForkColor.textPrimary)
                    Text(optionsSummary)
                        .font(.caption)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("newSessionOptionsSummary")
                }
            }
            .accessibilityIdentifier("newSessionOptions")
        }, footer: {
            Text(NewSessionCopy.optionsFooter)
        })
    }

    /// The Agent picker. The separate copy moved to Options, so this section holds only the agent and its isolation.
    @ViewBuilder
    private var runnerSection: some View {
        NewSessionSection(header: NewSessionCopy.agentHeader, content: {
            NewSessionRunnerPicker(runners: GatewaySessionRunnerRules.choices(runners), selection: Binding(
                get: { runnerState.selectedRunner ?? "" },
                set: { runnerState.select(runner: $0) }
            ), identifier: "newSessionRunner")
        }, footer: {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                if let line = NewSessionCopy.isolationLine(runners, id: runnerState.selectedRunner) {
                    Text(line).accessibilityIdentifier("newSessionIsolation")
                }
                Text(NewSessionCopy.agentFooter)
                ProjectIsolationNote(runners: runners)
            }
        })
    }
}

/// The Options screen of the new-session sheet (simplify 5): model and mode, tools, approval and the separate copy.
/// Every value is held by the sheet, so leaving this screen keeps what was chosen.
struct NewSessionOptionsView: View {
    @Binding var controlChoice: RunnerControlChoice
    let offer: RunnerControlMemory.Offer?
    @Binding var approval: GatewayApprovalChoice
    @ObservedObject var mcp: GatewayMCPCatalogModel
    let runnerHasProxy: Bool
    let offersWorktree: Bool
    let worktreeExplanation: String?
    @Binding var separateCopy: Bool
    @State private var confirmingApproval = false

    var body: some View {
        List {
            controlsSection
            if mcp.showsSection {
                GatewayMCPSessionSection(model: mcp, runnerHasProxy: runnerHasProxy)
            }
            approvalSection
            if offersWorktree {
                NewSessionSection(header: NewSessionCopy.copyHeader, content: {
                    Toggle("Separate copy", isOn: $separateCopy)
                        .tint(ForkColor.buttonPrimary)
                        .accessibilityIdentifier("newSessionWorktree")
                }, footer: {
                    Text(NewSessionCopy.copyFooter)
                })
            } else if let worktreeExplanation {
                NewSessionSection(header: NewSessionCopy.copyHeader, content: {
                    Text(worktreeExplanation)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("newSessionWorktreeExplanation")
                })
            }
        }
        .navigationTitle("Options")
#if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
#endif
    }

    /// The Model and Mode menus (goals plan 23.3). They list what this runner offered on this device; with no record
    /// they say so.
    @ViewBuilder
    private var controlsSection: some View {
        NewSessionSection(header: NewSessionCopy.modelHeader, content: {
            if let models = offer?.modelChoices, !models.isEmpty {
                Picker("Model", selection: $controlChoice.model) {
                    Text("Default").tag(String?.none)
                    ForEach(models, id: \.id) { model in
                        Text(model.name).tag(Optional(model.id))
                    }
                }
                .accessibilityIdentifier("gatewayNewSessionModel")
            }
            if let modes = offer?.modes?.availableModes, !modes.isEmpty {
                Picker("Mode", selection: $controlChoice.mode) {
                    Text("Default").tag(String?.none)
                    ForEach(modes, id: \.id) { mode in
                        Text(mode.name).tag(Optional(mode.id))
                    }
                }
                .accessibilityIdentifier("gatewayNewSessionMode")
            }
            if offer?.isEmpty ?? true {
                Text(RunnerControlMemory.noRecordText)
                    .foregroundStyle(.secondary)
                    .accessibilityIdentifier("gatewayNewSessionNoControls")
            }
        })
    }

    /// Ask me or Act without asking for this session. "Act without asking" asks first (simplify 5).
    @ViewBuilder
    private var approvalSection: some View {
        NewSessionSection(header: NewSessionCopy.approvalHeader, content: {
            Picker("Approval", selection: Binding(
                get: { approval },
                set: { choice in
                    if choice.needsConfirmation {
                        confirmingApproval = true
                    } else {
                        approval = choice
                    }
                }
            )) {
                ForEach(GatewayApprovalChoice.allCases, id: \.self) { option in
                    Text(option.title).tag(option)
                }
            }
            .accessibilityIdentifier("newSessionApproval")
        }, footer: {
            Text(NewSessionCopy.approvalFooter)
        })
        .confirmationDialog(GatewayApprovalChoice.confirmationTitle, isPresented: $confirmingApproval, titleVisibility: .visible) {
            Button(GatewayApprovalChoice.confirmationButton, role: .destructive) { approval = .actWithoutAsking }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(GatewayApprovalChoice.confirmationText)
        }
    }
}

/// The text of the Options row and its screen's rules (simplify 5). Pure, so the rules are tested without a view.
enum NewSessionOptionsSummary {
    static let defaultText = "Default"

    /// The Options row's second line: what differs from the default, joined by commas, or "Default" when nothing does.
    static func line(
        modelName: String?,
        modeName: String?,
        toolsDiffer: Bool,
        toolsFailed: Bool = false,
        approval: GatewayApprovalChoice,
        separateCopy: Bool
    ) -> String {
        var parts: [String] = []
        if let modelName, !modelName.isEmpty { parts.append(modelName) }
        if let modeName, !modeName.isEmpty { parts.append(modeName) }
        // A list that did not load starts the session with no servers (D-107), so that is what differs.
        if toolsFailed {
            parts.append("No tools (not loaded)")
        } else if toolsDiffer {
            parts.append("Tools changed")
        }
        if approval.isOn { parts.append(approval.title) }
        if separateCopy { parts.append("Separate copy") }
        return parts.isEmpty ? defaultText : parts.joined(separator: ", ")
    }

    /// True when the servers on for this session are not the servers on for new sessions.
    static func toolsDiffer(enabled: Set<String>, defaults: Set<String>) -> Bool {
        enabled != defaults
    }
}
