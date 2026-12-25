import SwiftUI
import PhotosUI
import Photos
import ACPClient
import ACP
#if os(macOS)
import AppKit
#endif

/// What the "Review" sheet shows. A sheet driven by an item reads it when it opens, so it is never empty.
struct FileChangesReviewPayload: Identifiable {
    let id = UUID()
    let items: [FileChangeSummaryItem]
}

struct SessionDetailView: View {
    @ObservedObject var model: AppViewModel
    @ObservedObject var serverViewModel: ServerViewModel
    @ObservedObject var sessionViewModel: ACPSessionViewModel
    @FocusState private var isTextEditorFocused: Bool
    @State private var showingWorkingDirectoryPicker = false
    @State private var showingImagePicker = false
    @State private var selectedPhotoItems: [PhotosPickerItem] = []
    @State private var showPhotoPermissionAlert = false
    @State private var showDeleteSessionConfirm = false
    /// The session whose "On" auto-approve is waiting for the owner to confirm (D-128). Nil when none is waiting.
    @State private var autoApproveConfirmSessionId: String?
    @State private var deleteSessionError: String?
    @State private var expandedThoughts: Set<UUID> = []
    @State private var fileChangesReviewPayload: FileChangesReviewPayload?
    @State private var htmlPreviewPayload: AgentHTMLPreviewPayload?
    /// Files on a gateway with `files2` (FR-86, FR-87): the project's file browser, the session's created files,
    /// and the file a tool row asked to open.
    @State private var showingProjectFiles = false
    @State private var showingCreatedFiles = false
    @State private var filePreview: FileOpenTarget?
    @State private var showUndoUnavailableAlert = false
    @State private var transcriptState = ChatTranscriptState()
    @State private var scrollViewHeight: CGFloat = 0
    @State private var isAtBottom = true
    @State private var composerStackHeight: CGFloat = 0
    @State private var showingBuilderReview = false
    @State private var runningStripHeight: CGFloat = 0
    @State private var scrollToBottomAction: (() -> Void)?
    @State private var scrollPosition: UUID?

    /// The agent's title when it sent one (FR-33), else the gateway's (it names a session from its first prompt),
    /// else the session summary's title.
    private var sessionDisplayTitle: String {
        if let title = sessionViewModel.forkMeta.title { return title }
        let id = serverViewModel.sessionId
        if serverViewModel.isGatewayServer,
           let title = model.gatewayHome.sessions.first(where: { $0.sessionId == id })?.title, !title.isEmpty {
            return title
        }
        return serverViewModel.sessionSummaries.first(where: { $0.id == id })?.title ?? "Session"
    }

    /// The session's runner (and branch, for a worktree project) on a gateway that lists two or more runners.
    private var gatewayRunnerLabel: String? {
        guard serverViewModel.isGatewayServer else { return nil }
        let id = serverViewModel.sessionId
        guard let session = model.gatewayHome.sessions.first(where: { $0.sessionId == id }) else { return nil }
        let project = model.gatewayHome.projects.first { $0.id == session.projectId }
        return GatewaySessionRunnerRules.sessionLabel(session, project: project, runners: model.selectedGatewayInfo?.runners ?? [])
    }

    /// True for a session in the builder's own project, which builds agents (plan 25.2). Its bar offers the review.
    /// The project is the one the builder prepared on this server, not any project with the same name (fix 5).
    private var isAgentsSession: Bool {
        guard serverViewModel.isGatewayServer, BuilderAvailability.shared.offered else { return false }
        guard let serverId = model.selectedServerId, let builderProject = BuilderProjectMemory.projectId(serverId: serverId) else {
            return false
        }
        guard let session = model.gatewayHome.sessions.first(where: { $0.sessionId == serverViewModel.sessionId }) else { return false }
        return session.projectId == builderProject
    }

    /// The project of this gateway session, for its file names and Files menu (FR-86). Nil unless the gateway
    /// lists `files2`, so an older gateway shows nothing new.
    private var gatewayFileContext: ToolRowFileContext? {
        guard serverViewModel.isGatewayServer, model.selectedGatewayInfo?.supports("files2") == true else { return nil }
        guard let session = model.gatewayHome.sessions.first(where: { $0.sessionId == serverViewModel.sessionId }),
              let project = model.gatewayHome.projects.first(where: { $0.id == session.projectId }) else { return nil }
        return ToolRowFileContext(projectId: project.id, projectPath: project.path)
    }

    private var gatewayProjectName: String {
        guard let context = gatewayFileContext else { return "Files" }
        return model.gatewayHome.projects.first(where: { $0.id == context.projectId })?.name ?? "Files"
    }

    /// The badge when this session's effective auto-approve is on: its own setting, else its project's switch.
    /// Shown only on a gateway server, so a non-gateway server sees nothing new.
    private var gatewayAutoApproveOn: Bool? {
        guard serverViewModel.isGatewayServer else { return nil }
        let id = serverViewModel.sessionId
        guard let session = model.gatewayHome.sessions.first(where: { $0.sessionId == id }) else { return nil }
        let projectOn = model.gatewayHome.projects.first { $0.id == session.projectId }?.autoApprove ?? false
        return session.autoApprove ?? projectOn
    }

    private var selectedCommand: SessionCommand? {
        sessionViewModel.availableCommands.first { $0.name == sessionViewModel.selectedCommandName }
    }

    private var promptPlaceholderText: String {
        if let command = selectedCommand {
            return command.inputHint ?? command.description
        }
        return "Message the agent…"
    }

    var body: some View {
        ZStack {
            ForkChatSurface.page
                .ignoresSafeArea()

            VStack(spacing: 12) {
                if let label = gatewayRunnerLabel {
                    Text(label)
                        .font(.caption)
                        .foregroundStyle(ForkColor.textSecondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .accessibilityIdentifier("sessionHeaderRunner")
                }
                if gatewayAutoApproveOn == true {
                    // D-128: the same badge as the project's, for this session's effective value.
                    Label("Auto-approve", systemImage: "checkmark.shield")
                        .labelStyle(.titleAndIcon)
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .background(Capsule().fill(ForkColor.toneFill(.approval)))
                        .foregroundStyle(ForkColor.tone(.approval))
                        .accessibilityLabel("Auto-approve is on for this session")
                        .accessibilityIdentifier("gatewayAutoApprove.\(serverViewModel.sessionId)")
                }
                if let planEntries = sessionViewModel.forkMeta.plan {
                    SessionPlanView(entries: planEntries)
                }
                transcriptContent
                    .readableColumn()
                    .frame(maxHeight: .infinity)
                    .safeAreaInset(edge: .top) {
                        if serverViewModel.gatewayHasEarlierHistory(serverViewModel.sessionId) {
                            // Older turns of a session opened with a tail (goals plan 23.5, part D).
                            Button("Load earlier messages") {
                                serverViewModel.loadEarlierGatewayHistory(serverViewModel.sessionId)
                            }
                            .font(.footnote.weight(.semibold))
                            .frame(maxWidth: .infinity, minHeight: 44)
                            .accessibilityIdentifier("loadEarlierMessages")
                        }
                    }
                    .safeAreaInset(edge: .bottom) {
                        // Measured so the scroll-to-bottom arrow can clear it (zero height when empty).
                        VStack(spacing: 0) {
                            RunningNowStrip(work: sessionViewModel.runningWork, approvals: sessionViewModel.runningApprovals) { requestId, optionId in
                                model.sendPermissionResponse(requestId: requestId, optionId: optionId)
                            }
                        }
                        .background(
                            GeometryReader { proxy in
                                Color.clear
                                    .onAppear { runningStripHeight = proxy.size.height }
                                    .onChange(of: proxy.size.height) { _, newValue in
                                        runningStripHeight = newValue
                                    }
                            }
                        )
                    }

                // Composer and context chip are measured together: the chip sits below the composer,
                // so the scroll-to-bottom arrow must clear both.
                VStack(spacing: 12) {
                    if isAgentsSession {
                        BuilderImportBar { showingBuilderReview = true }
                            .readableColumn()
                    }
                    composer
                        .readableColumn()
                        .padding(.horizontal, 12)
                        .padding(.bottom, 10)
                        .fixedSize(horizontal: false, vertical: true)
                    ContextUsageChip(usage: sessionViewModel.forkMeta.usage)
                        .readableColumn()
                }
                .background(
                    GeometryReader { proxy in
                        Color.clear
                            .onAppear { composerStackHeight = proxy.size.height }
                            .onChange(of: proxy.size.height) { _, newValue in
                                composerStackHeight = newValue
                            }
                    }
                )
            }
        }
        .navigationTitle(sessionDisplayTitle)
        .onChange(of: ApprovalKeyboardRule.awaitingApprovalCount(in: sessionViewModel.chatMessages)) { oldCount, newCount in
            // A new approval appeared: drop the keyboard so its buttons can be seen and tapped.
            if ApprovalKeyboardRule.shouldDismiss(previousCount: oldCount, currentCount: newCount) {
                #if canImport(UIKit)
                ForkKeyboard.dismiss()
                #endif
            }
        }
        .overlay(alignment: .bottomTrailing) {
            if shouldShowScrollToBottomButton {
                Button(action: scrollTranscriptToBottom) {
                    if #available(iOS 26, macOS 26, *) {
                        Image(systemName: "arrow.down")
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.primary)
                            .padding(12)
                            .glassEffect(.regular.interactive(), in: .circle)
                    } else {
                        Image(systemName: "arrow.down")
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.primary)
                            .padding(10)
                            .background(.ultraThinMaterial, in: Circle())
                    }
                }
                .forkHitTarget()
                .padding(.trailing, 16)
                // Bottom edge sits above the chip and composer (composerStackHeight), above the running
                // strip when it shows (its height plus the 12 pt VStack spacing), plus a 16 pt gap.
                .padding(.bottom, composerStackHeight + (runningStripHeight > 0 ? runningStripHeight + 12 : 0) + 16)
                .accessibilityLabel("Scroll to bottom")
                .zIndex(2)
            }
        }
        .sheet(isPresented: $showingBuilderReview) {
            BuilderSessionReviewSheet(serverId: serverViewModel.id, sessionId: serverViewModel.sessionId) { showingBuilderReview = false }
        }
        .sheet(isPresented: $showingWorkingDirectoryPicker) {
            WorkingDirectoryPickerSheet(model: model, isPresented: $showingWorkingDirectoryPicker)
                .presentationDetents([.medium])
        }
        .sheet(item: $fileChangesReviewPayload) { payload in
            FileChangesReviewSheet(items: payload.items)
        }
        .agentHTMLPreviewSheet($htmlPreviewPayload)
        .filePreviewSheet($filePreview, source: model.selectedGatewayClient())
        .sheet(isPresented: $showingProjectFiles) {
            if let context = gatewayFileContext, let source = model.selectedGatewayClient() {
                FileBrowserSheet(projectId: context.projectId, title: gatewayProjectName, source: source)
            }
        }
        .sheet(isPresented: $showingCreatedFiles) {
            if let source = model.selectedGatewayClient() {
                ArtifactsSheet(scope: .session(serverViewModel.sessionId), title: "Created in this session", source: source)
            }
        }
        .gitSessionToolbar(store: model.gitStore, sessionId: serverViewModel.sessionId,
                           enabled: serverViewModel.isGatewayServer && model.gitStore.supportsGit)
        .toolbar {
            // D-107: the session's MCP set, for a gateway session this phone created or changed.
            if serverViewModel.isGatewayServer, !serverViewModel.sessionId.isEmpty,
               GatewayMCPMemoryStore.sessionIDs(sessionId: serverViewModel.sessionId) != nil {
                ToolbarItem(placement: .automatic) {
                    GatewayMCPSessionButton(
                        sessionId: serverViewModel.sessionId,
                        clientProvider: { [weak model] in model?.selectedGatewayClient() }
                    )
                    .id(serverViewModel.sessionId)
                }
            }
            if model.canDeleteSessionsLocally || serverViewModel.isGatewayServer, !serverViewModel.sessionId.isEmpty {
                let placement: ToolbarItemPlacement = {
#if os(macOS)
                    .primaryAction
#else
                    .topBarTrailing
#endif
                }()
                ToolbarItem(placement: placement) {
                    Menu {
                        if serverViewModel.isGatewayServer {
                            // D-128: this session's auto-approve. "On" asks first; the gateway applies it to the next request.
                            Menu {
                                let sessionId = serverViewModel.sessionId
                                let current = model.gatewayHome.sessions.first { $0.sessionId == sessionId }?.autoApprove
                                ForEach(GatewayAutoApproveChoice.allCases, id: \.self) { choice in
                                    Toggle(choice.title, isOn: Binding(
                                        get: { choice.value == current },
                                        set: { _ in
                                            if choice.needsConfirmation {
                                                autoApproveConfirmSessionId = sessionId
                                            } else {
                                                Task { await model.gatewayHome.setSessionAutoApprove(sessionId: sessionId, enabled: choice.value) }
                                            }
                                        }
                                    ))
                                    .accessibilityIdentifier("gatewayAutoApprove.\(choice)")
                                }
                            } label: {
                                Label("Auto-approve", systemImage: "checkmark.shield")
                            }
                            .accessibilityIdentifier("gatewayAutoApprove.menu")
                        }
                        if gatewayFileContext != nil {
                            Button {
                                showingProjectFiles = true
                            } label: {
                                Label("Files", systemImage: "folder")
                            }
                            .accessibilityIdentifier("sessionFilesMenuItem")
                            Button {
                                showingCreatedFiles = true
                            } label: {
                                Label("Created in this session", systemImage: "doc.badge.plus")
                            }
                            .accessibilityIdentifier("sessionCreatedFilesMenuItem")
                        }
                        if serverViewModel.isGatewayServer {
                            // D-106: stops the running turn. If it does not end, the root view offers the agent stop.
                            Button {
                                let sessionId = serverViewModel.sessionId
                                Task { await model.gatewaySessionActions.stopTurn(sessionId: sessionId) }
                            } label: {
                                Label(GatewayStopCopy.stopTitle, systemImage: "stop.circle")
                            }
                            .accessibilityIdentifier("sessionStopMenuItem")
                        }
                        if serverViewModel.isGatewayServer {
                            // The gateway removes the session for every device and asks the agent too. The root
                            // view shows the confirmation, and a running session is refused there.
                            Button(role: .destructive) {
                                let sessionId = serverViewModel.sessionId
                                let title = sessionViewModel.forkMeta.title
                                    ?? model.gatewayHome.sessions.first(where: { $0.sessionId == sessionId })?.title
                                model.gatewaySessionActions.requestDelete(sessionId: sessionId, title: title)
                            } label: {
                                Label(GatewayDeleteCopy.button, systemImage: "trash")
                            }
                            .accessibilityIdentifier("sessionDeleteMenuItem")
                        } else if model.canDeleteSessionsLocally {
                            Button(role: .destructive) {
                                showDeleteSessionConfirm = true
                            } label: {
                                Label("Delete Session", systemImage: "trash")
                            }
                        }
                    } label: {
                        Image(systemName: "ellipsis")
                            .accessibilityLabel("More actions")
                    }
                }
            }
        }
        .confirmationDialog(
            "Auto-approve every tool call in this session?",
            isPresented: Binding(
                get: { autoApproveConfirmSessionId != nil },
                set: { if !$0 { autoApproveConfirmSessionId = nil } }
            ),
            titleVisibility: .visible
        ) {
            Button("Turn on auto-approve", role: .destructive) {
                guard let sessionId = autoApproveConfirmSessionId else { return }
                autoApproveConfirmSessionId = nil
                Task { await model.gatewayHome.setSessionAutoApprove(sessionId: sessionId, enabled: true) }
            }
            Button("Cancel", role: .cancel) { autoApproveConfirmSessionId = nil }
        }
        .confirmationDialog(
            "Delete Session?",
            isPresented: $showDeleteSessionConfirm,
            titleVisibility: .visible
        ) {
            Button("Delete Session", role: .destructive) {
                let idToDelete = serverViewModel.sessionId
                guard !idToDelete.isEmpty else { return }
                Task {
                    do {
                        try await model.deleteSessionOnAgent(idToDelete)
                    } catch {
                        deleteSessionError = ACPAgentErrorText.text(for: error)
                    }
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("This removes the session and its cached chat history from this device. If the agent supports it, the session is also deleted on the agent.")
        }
        .alert("Session not deleted", isPresented: .init(
            get: { deleteSessionError != nil },
            set: { if !$0 { deleteSessionError = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(deleteSessionError ?? "")
        }
        .alert("Undo not available", isPresented: $showUndoUnavailableAlert) {
            Button("OK", role: .cancel) {}
        } message: {
            Text("ACP Code can't undo file changes yet.")
        }
    }
}

private extension SessionDetailView {
    @ViewBuilder
    var transcriptContent: some View {
#if os(iOS)
        highPerformanceChatTranscript
#else
        chatTranscript
#endif
    }

    func scrollTranscriptToBottom() {
#if os(iOS)
        transcriptState.scrollToBottom(animated: true)
        transcriptState.isAtBottom = true
#else
        scrollToBottomAction?()
#endif
        isAtBottom = true
    }

    var chatTranscript: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 12) {
                    ForEach(sessionViewModel.chatMessages) { message in
                        chatBubble(for: message)
                            .id(message.id)
                    }
                }
                .applyScrollTargetLayoutIfAvailable()
                .frame(maxWidth: .infinity)
                .padding(.vertical, 18)
                .padding(.horizontal, 12)
                .background(ChatContentMetricsReader())
            }
            .applyScrollPositionIfAvailable(id: $scrollPosition)
            .coordinateSpace(name: ChatScrollCoordinateSpace.name)
            .background(ChatScrollViewHeightReader())
            .onAppear {
                isAtBottom = true
                scrollToLastMessage(proxy: proxy, animated: false)
            }
            .onChange(of: serverViewModel.sessionId) { _, _ in
                isAtBottom = true
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
                    scrollToLastMessage(proxy: proxy, animated: false)
                }
            }
            .onChange(of: sessionViewModel.chatMessages.count) { _, _ in
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) {
                    scrollToLastMessageIfPinned(proxy: proxy, animated: true)
                }
            }
            .onChange(of: sessionViewModel.chatMessages.last?.content) { _, _ in
                scrollToLastMessageIfPinned(proxy: proxy, animated: false)
            }
            .onChange(of: sessionViewModel.chatMessages.last?.segments.count) { _, _ in
                scrollToLastMessageIfPinned(proxy: proxy, animated: false)
            }
            .onChange(of: isTextEditorFocused) { _, focused in
                if focused {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) {
                        scrollToLastMessageIfPinned(proxy: proxy, animated: true)
                    }
                }
            }
            .onChatScrollViewHeightChange { height in
                scrollViewHeight = height
            }
            .onChatContentMetricsChange { metrics in
                if #available(iOS 17.0, *) {
                    return
                }
                updateIsAtBottom(contentHeight: metrics.height, contentMinY: metrics.minY)
            }
            .onChange(of: scrollPosition) { newValue in
                guard let lastId = sessionViewModel.chatMessages.last?.id else {
                    isAtBottom = true
                    return
                }
                isAtBottom = (newValue == lastId)
            }
            .id(serverViewModel.sessionId) // Reset scroll state when session changes
            .overlay(alignment: .top) {
                if sessionViewModel.chatMessages.isEmpty {
                    if serverViewModel.pendingSessionLoad == serverViewModel.sessionId {
                        ProgressView("Loading session...")
                            .padding(.top, 60)
                    } else {
                        VStack(spacing: 12) {
                            PixelBot()
                            Text("Start building here")
                                .font(.subheadline)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        .padding(.top, 60)
                    }
                }
            }
            .onAppear {
                scrollToBottomAction = { scrollToLastMessage(proxy: proxy, animated: true) }
            }
        }
    }

    private func scrollToLastMessage(proxy: ScrollViewProxy, animated: Bool) {
        guard let lastMessage = sessionViewModel.chatMessages.last else { return }
        if animated {
            withAnimation(.easeOut(duration: 0.2)) {
                proxy.scrollTo(lastMessage.id, anchor: .bottom)
            }
        } else {
            proxy.scrollTo(lastMessage.id, anchor: .bottom)
        }
    }

    private func scrollToLastMessageIfPinned(proxy: ScrollViewProxy, animated: Bool) {
        guard isAtBottom else { return }
        scrollToLastMessage(proxy: proxy, animated: animated)
    }

    private func updateIsAtBottom(contentHeight: CGFloat, contentMinY: CGFloat) {
        guard scrollViewHeight > 0, contentHeight > 0 else { return }
        let threshold: CGFloat = 80
        let distanceFromBottom = contentHeight + contentMinY - scrollViewHeight
        let atBottom = distanceFromBottom <= threshold
        if isAtBottom != atBottom {
            isAtBottom = atBottom
        }
    }

    private var shouldShowScrollToBottomButton: Bool {
        !isAtBottom && !sessionViewModel.chatMessages.isEmpty
    }

    var highPerformanceChatTranscript: some View {
        ChatTranscriptContainerView(
            state: transcriptState,
            messages: sessionViewModel.chatMessages,
            revision: sessionViewModel.chatRevision,
            contentInsets: .zero,
            actionHandlers: ChatEntryActionHandlers(
                onACPPermissionResponse: { requestId, optionId in
                    model.sendPermissionResponse(requestId: requestId, optionId: optionId)
                },
                onJSONRPCPermissionResponse: nil,
                onApproveRequest: nil,
                onDeclineRequest: nil,
                onUndoFileChanges: {
                    showUndoUnavailableAlert = true
                },
                onReviewFileChanges: { items in
                    guard !items.isEmpty else { return }
                    fileChangesReviewPayload = FileChangesReviewPayload(items: items)
                },
                canTurnDiff: { messageId in
                    guard let message = sessionViewModel.chatMessages.first(where: { $0.id == messageId }) else { return false }
                    return turnDiffAction(for: message) != nil
                },
                onTurnDiff: { messageId in
                    guard let message = sessionViewModel.chatMessages.first(where: { $0.id == messageId }) else { return }
                    turnDiffAction(for: message)?()
                },
                onPreviewHTML: { html in
                    htmlPreviewPayload = AgentHTMLPreviewPayload(html: html)
                },
                fileContext: gatewayFileContext,
                onOpenFile: { path in
                    guard let context = gatewayFileContext else { return }
                    filePreview = FileOpenTarget(projectId: context.projectId, path: path)
                }
            ),
            onAtBottomChanged: { value in
                isAtBottom = value
            },
            // The window over the rows is not anchored while history replays (long-thread plan, section 3).
            isReplayingHistory: serverViewModel.isGatewayReplayPending(sessionId: serverViewModel.sessionId)
                || serverViewModel.currentSessionViewModel?.followsNewestRows == true
        )
        .overlay(alignment: .top) {
            if sessionViewModel.chatMessages.isEmpty {
                if serverViewModel.pendingSessionLoad == serverViewModel.sessionId {
                    ProgressView("Loading session...")
                        .padding(.top, 60)
                } else {
                    VStack(spacing: 12) {
                        PixelBot()
                        Text("Start building here")
                            .font(.subheadline)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                    .padding(.top, 60)
                }
            }
        }
        .onAppear {
            transcriptState.isAtBottom = true
            isAtBottom = true
        }
    }

    private func sendACPPrompt() {
        isTextEditorFocused = false

        // Capture state before clearing
        let promptText = sessionViewModel.promptText
        let images = sessionViewModel.attachedImages
        let commandName = sessionViewModel.selectedCommandName

        // Clear composer immediately for responsiveness
        sessionViewModel.promptText = ""
        sessionViewModel.clearImageAttachments()
        sessionViewModel.selectedCommandName = nil

        serverViewModel.sendPrompt(
            promptText: promptText,
            images: images,
            commandName: commandName
        )
    }

    private func cancelACPPrompt() {
        guard serverViewModel.isStreaming && !serverViewModel.sessionId.isEmpty else { return }
        model.sendCancel()
    }

    var composer: some View {
        let isReady = model.connectionState == .connected
            && !serverViewModel.sessionId.isEmpty
            && !serverViewModel.isStreaming
        let hasImages = !sessionViewModel.attachedImages.isEmpty
        let hasCommand = sessionViewModel.selectedCommandName != nil
        let canCancelPrompt = serverViewModel.isStreaming && !serverViewModel.sessionId.isEmpty

        return VStack(alignment: .leading, spacing: 8) {
            if let selectedCommand {
                selectedCommandView(for: selectedCommand)
                    .padding(.horizontal, 10)
            }

            if !sessionViewModel.attachedImages.isEmpty {
                imageAttachmentPreview
                    .padding(.horizontal, 10)
            }

            // One card: the prompt on top, controls and send along the bottom (design pass).
            VStack(alignment: .leading, spacing: 6) {
                ComposerEditor(
                    draft: sessionViewModel.draft,
                    isFocused: $isTextEditorFocused,
                    isReady: isReady,
                    hasImages: hasImages,
                    hasCommand: hasCommand,
                    canCancel: canCancelPrompt,
                    placeholder: promptPlaceholderText,
                    style: .acp,
                    onSend: sendACPPrompt,
                    onCancel: cancelACPPrompt
                )

                HStack(spacing: 10) {
                    // Attach and send stay outside the scroll view so they are always visible and hittable.
                    imageAttachmentButton

                    // Pickers scroll sideways on a narrow width (a 393 pt iPhone), so none of them can push Send off screen.
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 10) {
                            if !sessionViewModel.availableCommands.isEmpty {
                                commandPicker
                            }

                            Button {
                                showingWorkingDirectoryPicker = true
                            } label: {
                                Image(systemName: "folder")
                                    .font(.footnote.weight(.semibold))
                                    .foregroundStyle(model.currentSessionCwd.isEmpty ? ForkColor.textSecondary : .primary)
                                    .frame(width: 32, height: 32)
                                    .background(Circle().fill(ForkColor.sidebarSelected))
                                    .forkHitTarget()
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel("Working directory")

                            if !sessionViewModel.availableModes.isEmpty {
                                modePicker
                            }

                            SessionModelMenu(
                                sessionViewModel: sessionViewModel,
                                sessionId: serverViewModel.sessionId,
                                serverId: model.selectedServerId
                            )

                            ForEach(sessionViewModel.visibleConfigOptions(), id: \.id) { option in
                                configOptionControl(for: option)
                            }
                        }
                        .padding(.horizontal, 4)
                    }

                    ComposerSendButton(
                        draft: sessionViewModel.draft,
                        isReady: isReady,
                        hasImages: hasImages,
                        hasCommand: hasCommand,
                        isStreaming: serverViewModel.isStreaming,
                        isConnected: model.connectionState == .connected,
                        canCancel: canCancelPrompt,
                        send: sendACPPrompt,
                        cancel: cancelACPPrompt
                    )
                }
                // The controls sit in fixed circles, so their symbols stop growing before they spill out.
                .dynamicTypeSize(...DynamicTypeSize.xxLarge)
            }
            .padding(.horizontal, 12)
            .padding(.top, 10)
            .padding(.bottom, 8)
            .background(
                RoundedRectangle(cornerRadius: 22, style: .continuous)
                    .fill(ForkColor.card)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 22, style: .continuous)
                    .stroke(ForkColor.controlBorder, lineWidth: 0.5)
            )
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 4)
        .padding(.vertical, 8)
        .onChange(of: selectedPhotoItems) { _, newItems in
            Task {
                await loadSelectedPhotos(newItems)
                selectedPhotoItems = []
            }
        }
    }

    // MARK: - Slash Commands
    
    var commandPicker: some View {
        Menu {
            ForEach(sessionViewModel.availableCommands, id: \SessionCommand.id) { (command: SessionCommand) in
                Button {
                    sessionViewModel.selectedCommandName = command.name
                } label: {
                    HStack(alignment: .top, spacing: 10) {
                        VStack(alignment: .leading, spacing: 4) {
                            HStack(spacing: 6) {
                                Text("/\(command.name)")
                                    .font(.body.weight(.semibold))
                                    .foregroundStyle(.primary)
                                if sessionViewModel.selectedCommandName == command.name {
                                    Image(systemName: "checkmark")
                                        .font(.footnote.weight(.semibold))
//                                        .foregroundStyle(.accentColor)
                                }
                            }
                            Text(command.description)
                                .font(.subheadline)
                                .foregroundStyle(ForkColor.textSecondary)
                            if let hint = command.inputHint {
                                Text(hint)
                                    .font(.caption)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                        }
                        Spacer()
                    }
                    .padding(.vertical, 6)
                }
            }
        } label: {
            Image(systemName: "slash.circle")
                .font(.footnote.weight(.semibold))
                .padding(8)
                .background(
                    ForkColor.sidebarSelected
                )
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .forkHitTarget()
                .accessibilityLabel("Commands")
        }
        .menuStyle(.borderlessButton)
        
    }

    func selectedCommandView(for command: SessionCommand) -> some View {
        HStack(alignment: .center, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Image(systemName: "slash.circle.fill")
                        .font(.footnote.weight(.semibold))
                    Text("/\(command.name)")
                        .font(.footnote.weight(.semibold))
                }
                Text(command.description)
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                if let hint = command.inputHint {
                    Text(hint)
                        .font(.caption)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }

            Spacer()

            Button {
                withAnimation(.easeOut(duration: 0.2)) {
                    sessionViewModel.selectedCommandName = nil
                }
            } label: {
                Image(systemName: "xmark.circle.fill")
                    .font(.title3)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkHitTarget()
                    .accessibilityLabel("Clear selected command")
            }
            .buttonStyle(.plain)
        }
        .padding(.vertical, 8)
        .padding(.horizontal, 10)
        .background(ForkColor.card)
        .clipShape(RoundedRectangle(cornerRadius: 10))
    }

    // MARK: - Image Attachment Button
    
    @ViewBuilder
    var imageAttachmentButton: some View {
        let supportsImages = sessionViewModel.supportsImageAttachment
        let canAttach = sessionViewModel.canAttachMoreImages
        let maxSelection = ImageProcessor.maxAttachments - sessionViewModel.attachedImages.count

        Button {
            Task {
                let granted = await requestPhotoLibraryAccess()
                await MainActor.run {
                    if granted {
                        showingImagePicker = true
                    } else {
                        showPhotoPermissionAlert = true
                    }
                }
            }
        } label: {
            Image(systemName: "photo")
                .font(.footnote.weight(.semibold))
                .foregroundStyle(supportsImages ? .primary : .quaternary)
                .frame(width: 32, height: 32)
                .background(Circle().fill(supportsImages ? ForkColor.sidebarSelected : ForkColor.card))
                .forkHitTarget()
                .accessibilityLabel("Attach image")
        }
        .forkHitTarget()
        .buttonStyle(.plain)
        .disabled(!canAttach)
        .photosPicker(
            isPresented: $showingImagePicker,
            selection: $selectedPhotoItems,
            maxSelectionCount: maxSelection,
            matching: .images,
            photoLibrary: .shared()
        )
        .alert("Allow ACP Code to access your photos?", isPresented: $showPhotoPermissionAlert) {
            Button("OK", role: .cancel) { }
        }
    }
    
    // MARK: - Image Attachment Preview
    
    var imageAttachmentPreview: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(sessionViewModel.attachedImages) { attachment in
                    ZStack(alignment: .topTrailing) {
                        Image(platformImage: attachment.thumbnail())
                            .resizable()
                            .aspectRatio(contentMode: .fill)
                            .frame(width: 60, height: 60)
                            .clipShape(RoundedRectangle(cornerRadius: 8))
                            .overlay(
                                RoundedRectangle(cornerRadius: 8)
                                    .stroke(ForkColor.controlBorder, lineWidth: 1)
                            )
                        
                        // Remove button
                        Button {
                            withAnimation(.easeOut(duration: 0.2)) {
                                sessionViewModel.removeImageAttachment(attachment.id)
                            }
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .font(.title3)
                                .foregroundStyle(.white, Color(.systemGray))
                                .background(Circle().fill(ForkColor.card).padding(2))
                                .accessibilityLabel("Remove image")
                                .forkHitTarget()
                        }
                        .offset(x: 6, y: -6)
                    }
                }
            }
            .padding(.vertical, 4)
        }
    }
    
    // MARK: - Photo Loading
    
    private func loadSelectedPhotos(_ items: [PhotosPickerItem]) async {
        for item in items {
            guard sessionViewModel.canAttachMoreImages else { break }
            
            do {
                if let data = try await item.loadTransferable(type: Data.self),
                   let image = UIImage(data: data) {
                    _ = await MainActor.run {
                        sessionViewModel.addImageAttachment(image)
                    }
                }
            } catch {
            }
        }
    }

    private func requestPhotoLibraryAccess() async -> Bool {
        let currentStatus = PHPhotoLibrary.authorizationStatus(for: .readWrite)

        switch currentStatus {
        case .authorized, .limited:
            return true
        case .notDetermined:
            let status = await PHPhotoLibrary.requestAuthorization(for: .readWrite)
            return status == .authorized || status == .limited
        case .restricted, .denied:
            return false
        @unknown default:
            return false
        }
    }

    @ViewBuilder
    func chatBubble(for message: ChatMessage) -> some View {
        switch message.role {
        case .user:
            userBubble(content: message.content, images: message.images)
        case .assistant:
            assistantBubble(message: message)
        case .system:
            if message.isError {
                errorBubble(content: message.content)
            } else {
                systemBubble(content: message.content)
            }
        }
    }

    func userBubble(content: String, images: [ChatImageData] = []) -> some View {
        UserBubble(content: content, images: images)
    }

    func assistantBubble(message: ChatMessage) -> some View {
        assistantContentView(message: message)
            .padding(.horizontal, 2)
    }

    @ViewBuilder
    func assistantContentView(message: ChatMessage) -> some View {
        let segments = displaySegments(for: message)
        let fileChangeSegments = segments.filter {
            FileChangeSummary.isFileChangeSegment($0) && !FileChangeSummary.hasOpenApproval($0)
        }
        let contentSegments = segments
            .filter { !FileChangeSummary.isFileChangeSegment($0) || FileChangeSummary.hasOpenApproval($0) }
        let displaySegments = contentSegments.groupedThoughtSegments()
        let fileChangeItems = FileChangeSummary.items(from: fileChangeSegments)
        let lastIndex = displaySegments.indices.last

        VStack(alignment: .leading, spacing: 8) {
            if displaySegments.isEmpty && message.isStreaming {
                shimmeringBubble(text: "Thinking…")
            }

            ForEach(Array(displaySegments.enumerated()), id: \.element.id) { index, display in
                switch display {
                case .thoughtGroup(let group):
                    let text = group.combinedText
                    if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        thoughtBubble(
                            text: text,
                            isStreaming: message.isStreaming && lastIndex == index,
                            isExpanded: expandedThoughts.contains(group.id)
                        ) {
                            toggleThoughtExpansion(for: group.id)
                        }
                    }
                case .message(let segment):
                    if !segment.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        MarkdownText(content: segment.text)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.vertical, 8)
                    }
                case .toolCall(let segment):
                    toolCallBubble(segment: segment, isStreaming: message.isStreaming && lastIndex == index)
                case .plan(let segment):
                    if !segment.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        MarkdownText(content: segment.text)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .background(ForkColor.accentTint)
                            .clipShape(RoundedRectangle(cornerRadius: 12))
                    }
                }
            }

            if !fileChangeItems.isEmpty {
                FileChangesSummaryView(
                    items: fileChangeItems,
                    onUndo: { showUndoUnavailableAlert = true },
                    onReview: {
                        fileChangesReviewPayload = FileChangesReviewPayload(items: fileChangeItems)
                    },
                    onTurnDiff: turnDiffAction(for: message)
                )
            }
        }
    }

    /// The "Turn diff" action for a message's file-change row: only on a gateway that offers git, and
    /// only when the message follows a user message (that gives its turn number, see GitTurnIndex).
    func turnDiffAction(for message: ChatMessage) -> (() -> Void)? {
        guard model.gitStore.supportsGit, serverViewModel.isGatewayServer, !serverViewModel.sessionId.isEmpty,
              let turn = GitTurnIndex.turn(forMessageId: message.id, in: sessionViewModel.chatMessages) else { return nil }
        let sessionId = serverViewModel.sessionId
        // The gateway counts from the first turn of its log; a tail load starts later (goals plan 23.5, part D).
        let gatewayTurn = serverViewModel.gatewayTurn(turn, sessionId: sessionId)
        return { model.gitStore.requestTurnDiff(sessionId: sessionId, turn: gatewayTurn) }
    }

    func displaySegments(for message: ChatMessage) -> [AssistantSegment] {
        if !message.segments.isEmpty {
            // Filter out empty message segments during display
            return message.segments.filter { segment in
                if segment.kind == .message || segment.kind == .thought {
                    return !segment.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                }
                return true // Always show tool calls
            }
        }

        return parseAssistantContent(message.content).compactMap { segment in
            // Skip empty non-tool-call segments
            if !segment.isToolCall && segment.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                return nil
            }
            if segment.isToolCall {
                let parsed = parseToolCallDisplay(from: segment.text)
                return AssistantSegment(
                    kind: .toolCall,
                    text: parsed.title,
                    toolCall: parsed
                )
            }
            return AssistantSegment(kind: .message, text: segment.text)
        }
    }

    struct ContentSegment {
        let text: String
        let isToolCall: Bool
    }

    func parseAssistantContent(_ content: String) -> [ContentSegment] {
        var segments: [ContentSegment] = []
        var currentText = ""

        let lines = content.components(separatedBy: "\n")
        for line in lines {
            if line.hasPrefix("Tool call:") {
                // Save any accumulated text
                if !currentText.isEmpty {
                    segments.append(ContentSegment(text: currentText.trimmingCharacters(in: .whitespacesAndNewlines), isToolCall: false))
                    currentText = ""
                }
                // Add tool call segment
                segments.append(ContentSegment(text: line, isToolCall: true))
            } else {
                if !currentText.isEmpty {
                    currentText += "\n"
                }
                currentText += line
            }
        }

        // Add remaining text
        if !currentText.isEmpty {
            segments.append(ContentSegment(text: currentText.trimmingCharacters(in: .whitespacesAndNewlines), isToolCall: false))
        }

        return segments
    }

    func parseToolCallDisplay(from text: String) -> ToolCallDisplay {
        var displayContent = text
        if displayContent.hasPrefix("Tool call: ") {
            displayContent = String(displayContent.dropFirst("Tool call: ".count))
        }

        var toolKind: String? = nil
        if displayContent.hasPrefix("["), let endBracket = displayContent.firstIndex(of: "]") {
            toolKind = String(displayContent[displayContent.index(after: displayContent.startIndex)..<endBracket])
            displayContent = String(displayContent[displayContent.index(after: endBracket)...]).trimmingCharacters(in: .whitespaces)
        }

        var status: String? = nil
        if let statusStart = displayContent.lastIndex(of: "("),
           let statusEnd = displayContent.lastIndex(of: ")"),
           statusStart < statusEnd {
            status = String(displayContent[displayContent.index(after: statusStart)..<statusEnd])
            displayContent = String(displayContent[..<statusStart]).trimmingCharacters(in: .whitespaces)
        }

        return ToolCallDisplay(toolCallId: nil, title: displayContent, kind: toolKind, status: status)
    }

    func toolCallBubble(segment: AssistantSegment, isStreaming: Bool) -> some View {
        let displayContent = segment.toolCall?.title ?? segment.text.replacingOccurrences(of: "Tool call: ", with: "")
        let toolKind = segment.toolCall?.kind
        let status = segment.toolCall?.status
        let output = segment.toolCall?.output
        let permissionOptions = segment.toolCall?.permissionOptions
        let permissionRequestId = segment.toolCall?.acpPermissionRequestId

        let iconName = iconForToolKind(toolKind)
        let iconColor = colorForToolKind(toolKind)
        let isAwaitingPermission = status == "awaiting_permission" && permissionOptions != nil && !permissionOptions!.isEmpty

        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 10) {
                Image(systemName: isAwaitingPermission ? "shield.lefthalf.filled" : iconName)
                    .font(.body.weight(.regular))
                    .foregroundStyle(isAwaitingPermission ? ForkColor.tone(.approval) : iconColor)

                Text(displayContent)
                    .font(.callout.weight(.semibold))
                    .foregroundStyle(.primary)
                    .lineLimit(2)

                Spacer()

                // Show status indicator
                if isAwaitingPermission {
                    Image(systemName: "exclamationmark.shield.fill")
                        .font(.title3.weight(.regular))
                        .foregroundStyle(ForkColor.tone(.approval))
                } else if isStreaming && (status == nil || status == "in_progress" || status == "pending") {
                    ProgressView()
                        .progressViewStyle(.circular)
                        .scaleEffect(0.6)
                } else if status == "completed" {
                    Image(systemName: "checkmark.circle.fill")
                        .font(.body.weight(.regular))
                        .foregroundStyle(ForkColor.tone(.ok))
                } else if status == "failed" {
                    Image(systemName: "xmark.circle.fill")
                        .font(.body.weight(.regular))
                        .foregroundStyle(ForkColor.tone(.error))
                }
            }

            // Show permission options if awaiting permission
            if isAwaitingPermission, segment.toolCall?.productivityApproval != nil {
                Text("Review this action in the Approvals list.")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.tone(.approval))
            } else if isAwaitingPermission, let options = permissionOptions, let requestId = permissionRequestId {
                permissionOptionsView(options: options, requestId: requestId)
            }

            // Show output if present
            if let output, !output.isEmpty {
                let displayOutput = output.truncatedToolOutput(maxLines: 6, maxChars: 1_200)
                Text(displayOutput)
                    .font(.subheadline.weight(.regular))
                    .foregroundStyle(ForkColor.textSecondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 2)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(isAwaitingPermission ? ForkColor.toneFill(.approval) : iconColor.opacity(0.1))
        .clipShape(RoundedRectangle(cornerRadius: 12))
        .overlay(
            RoundedRectangle(cornerRadius: 12)
                .stroke(isAwaitingPermission ? ForkColor.tone(.approval).opacity(0.5) : iconColor.opacity(0.3), lineWidth: isAwaitingPermission ? 2 : 1)
        )
    }

    func permissionOptionsView(options: [ACPPermissionOption], requestId: ACP.ID) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Permission required")
                .font(.footnote.weight(.semibold))
                .foregroundStyle(ForkColor.tone(.approval))
                .padding(.top, 4)
            
            HStack(spacing: 8) {
                ForEach(options, id: \.optionId) { option in
                    Button {
                        model.sendPermissionResponse(requestId: requestId, optionId: option.optionId)
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: iconForPermissionKind(option.kind))
                                .font(.body.weight(.regular))
                            Text(option.name.truncatedLabel(maxChars: 24))
                                .font(.subheadline.weight(.semibold))
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .background(backgroundForPermissionKind(option.kind))
                        .foregroundStyle(foregroundForPermissionKind(option.kind))
                        .clipShape(RoundedRectangle(cornerRadius: 8))
                    }
                    .forkHitTarget()
                    .buttonStyle(.plain)
                }
            }
        }
    }

    func iconForPermissionKind(_ kind: ACPPermissionOptionKind) -> String {
        switch kind {
        case .allowOnce, .allowAlways:
            return "checkmark.circle"
        case .rejectOnce, .rejectAlways:
            return "xmark.circle"
        case .unknown:
            return "questionmark.circle"
        }
    }

    func backgroundForPermissionKind(_ kind: ACPPermissionOptionKind) -> Color {
        switch kind {
        case .allowOnce, .allowAlways:
            return ForkColor.toneFill(.ok)
        case .rejectOnce, .rejectAlways:
            return ForkColor.toneFill(.error)
        case .unknown:
            return ForkColor.toneFill(.neutral)
        }
    }

    func foregroundForPermissionKind(_ kind: ACPPermissionOptionKind) -> Color {
        switch kind {
        case .allowOnce, .allowAlways:
            return ForkColor.tone(.ok)
        case .rejectOnce, .rejectAlways:
            return ForkColor.tone(.error)
        case .unknown:
            return .primary
        }
    }

    var modePicker: some View {
        Menu {
            let modes: [AgentModeOption] = sessionViewModel.availableModes
            ForEach(modes, id: \AgentModeOption.id) { (mode: AgentModeOption) in
                Button {
                    model.sendSetMode(mode.id)
                } label: {
                    HStack {
                        Text(mode.name)
                        if sessionViewModel.currentModeId == mode.id {
                            Image(systemName: "checkmark")
                        }
                    }
                }
            }
        } label: {
            HStack(spacing: 6) {
                Image(systemName: iconForMode(sessionViewModel.currentModeId))
                    .font(.footnote.weight(.semibold))
                Text(currentModeName)
                    .font(.footnote.weight(.medium))
                    .lineLimit(1)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.caption2)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(colorForMode(sessionViewModel.currentModeId).opacity(0.15))
            .foregroundStyle(colorForMode(sessionViewModel.currentModeId))
            .clipShape(RoundedRectangle(cornerRadius: 8))
        }
        .menuStyle(.borderlessButton)
    }

    var currentModeName: String {
        if let modeId = sessionViewModel.currentModeId,
           let mode = sessionViewModel.availableModes.first(where: { $0.id == modeId }) {
            return mode.name
        }
        return sessionViewModel.availableModes.first?.name ?? "Mode"
    }

    @ViewBuilder
    func configOptionControl(for option: ACPSessionConfigOption) -> some View {
        switch option.kind {
        case .select(let choices):
            Menu {
                ForEach(choices) { choice in
                    Button {
                        sessionViewModel.sendSetConfigOption(
                            configId: option.id,
                            value: .string(choice.id),
                            sessionId: serverViewModel.sessionId,
                            serverId: model.selectedServerId
                        )
                    } label: {
                        HStack {
                            Text(choice.name)
                            if option.currentValue.stringValue == choice.id {
                                Image(systemName: "checkmark")
                            }
                        }
                    }
                }
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: "slider.horizontal.3")
                        .font(.footnote.weight(.semibold))
                    Text(option.selectedChoiceName ?? option.name)
                        .font(.footnote.weight(.medium))
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.caption2)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(ForkColor.sidebarSelected)
                .clipShape(RoundedRectangle(cornerRadius: 8))
            }
            .menuStyle(.borderlessButton)
        case .boolean:
            Button {
                let currentValue = option.currentValue.boolValue ?? false
                sessionViewModel.sendSetConfigOption(
                    configId: option.id,
                    value: .bool(!currentValue),
                    sessionId: serverViewModel.sessionId,
                    serverId: model.selectedServerId
                )
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: (option.currentValue.boolValue ?? false) ? "checkmark.circle.fill" : "circle")
                        .font(.footnote.weight(.semibold))
                    Text(option.name)
                        .font(.footnote.weight(.medium))
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background((option.currentValue.boolValue ?? false) ? ForkColor.toneFill(.ok) : ForkColor.sidebarSelected)
                .foregroundStyle((option.currentValue.boolValue ?? false) ? ForkColor.tone(.ok) : Color.primary)
                .clipShape(RoundedRectangle(cornerRadius: 8))
            }
            .buttonStyle(.plain)
        case .unknown:
            EmptyView()
        }
    }

    func iconForMode(_ modeId: String?) -> String {
        guard let modeId = modeId?.lowercased() else { return "slider.horizontal.3" }
        
        switch modeId {
        case "plan", "architect":
            return "list.bullet.clipboard"
        case "code", "auto-edit":
            return "chevron.left.forwardslash.chevron.right"
        case "ask", "chat":
            return "bubble.left.and.bubble.right"
        case "yolo", "auto":
            return "bolt.fill"
        case "debug":
            return "ladybug"
        default:
            return "slider.horizontal.3"
        }
    }

    func colorForMode(_ modeId: String?) -> Color {
        guard let modeId = modeId?.lowercased() else { return ForkColor.tone(.running) }
        
        switch modeId {
        case "plan", "architect":
            return ForkColor.named(.violet)
        case "code", "auto-edit":
            return ForkColor.tone(.approval)
        case "ask", "chat":
            return ForkColor.tone(.running)
        case "yolo", "auto":
            return ForkColor.tone(.error)
        case "debug":
            return ForkColor.tone(.ok)
        default:
            return ForkColor.tone(.running)
        }
    }

    func thoughtBubble(text: String, isStreaming: Bool, isExpanded: Bool, toggle: @escaping () -> Void) -> some View {
        return VStack(alignment: .leading, spacing: 4) {
            Button(action: toggle) {
                HStack(alignment: .top, spacing: 6) {
                    Image(systemName: "brain")
                        .font(.caption)
                        .foregroundStyle(ForkColor.textSecondary)
                        .padding(.top, 1)

                    Text("Thinking")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(ForkColor.textSecondary)

                    Spacer()

                    Image(systemName: isExpanded ? "chevron.up" : "chevron.down")
                        .font(.caption)
                        .foregroundStyle(ForkColor.textSecondary)

                    if isStreaming {
                        ProgressView()
                            .progressViewStyle(.circular)
                            .scaleEffect(0.6)
                    }
                }
            }
            .forkHitTarget()
            .buttonStyle(.borderless)

            if isExpanded {
                MarkdownText(content: text, font: .caption)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(ForkColor.card)
        .clipShape(RoundedRectangle(cornerRadius: 12))
    }

    func toggleThoughtExpansion(for id: UUID) {
        if expandedThoughts.contains(id) {
            expandedThoughts.remove(id)
        } else {
            expandedThoughts.insert(id)
        }
    }

    func iconForToolKind(_ kind: String?) -> String {
        switch kind {
        case "read": return "doc.text.magnifyingglass"
        case "edit": return "pencil"
        case "delete": return "trash"
        case "move": return "arrow.right.doc.on.clipboard"
        case "search": return "magnifyingglass"
        case "execute": return "terminal"
        case "think": return "brain"
        case "fetch": return "arrow.down.circle"
        default: return "wrench.and.screwdriver"
        }
    }

    func colorForToolKind(_ kind: String?) -> Color {
        switch kind {
        case "read": return ForkColor.accent
        case "edit": return ForkColor.tone(.approval)
        case "delete": return ForkColor.tone(.error)
        case "execute": return ForkColor.named(.violet)
        case "search": return ForkColor.tone(.ok)
        case "think": return ForkColor.named(.indigo)
        case "fetch": return ForkColor.named(.cyan)
        default: return ForkColor.tone(.approval)
        }
    }

    func systemBubble(content: String) -> some View {
        SystemBubble(content: content)
    }

    func errorBubble(content: String) -> some View {
        ErrorBubble(content: content)
    }

    func shimmeringBubble(text: String) -> some View {
        ShimmeringBubble(text: text)
    }

}

// MARK: - Command Picker Sheet

// struct CommandPickerSheet: View {
//     let commands: [SessionCommand]
//     @Binding var selectedCommandName: String?
//     @Binding var isPresented: Bool

//     var body: some View {
//         NavigationStack {
//             if commands.isEmpty {
//                 VStack(spacing: 12) {
//                     Image(systemName: "slash.circle")
//                         .font(.system(size: 36))
//                         .foregroundStyle(ForkColor.textSecondary)
//                     Text("No commands available")
//                         .foregroundStyle(ForkColor.textSecondary)
//                 }
//                 .frame(maxWidth: .infinity, maxHeight: .infinity)
//                 .background(Color(.systemGroupedBackground))
//             } else {
//                 List(commands) { command in
//                     Button {
//                         selectedCommandName = command.name
//                         isPresented = false
//                     } label: {
//                         HStack(alignment: .top, spacing: 10) {
//                             VStack(alignment: .leading, spacing: 4) {
//                                 HStack(spacing: 6) {
//                                     Text("/\(command.name)")
//                                         .font(.body.weight(.semibold))
//                                         .foregroundStyle(.primary)
//                                     if selectedCommandName == command.name {
//                                         Image(systemName: "checkmark")
//                                             .font(.footnote.weight(.semibold))
//                                             .foregroundStyle(.accentColor)
//                                     }
//                                 }
//                                 Text(command.description)
//                                     .font(.subheadline)
//                                     .foregroundStyle(ForkColor.textSecondary)
//                                 if let hint = command.inputHint {
//                                     Text(hint)
//                                         .font(.caption)
//                                         .foregroundStyle(ForkColor.textSecondary)
//                                 }
//                             }
//                             Spacer()
//                         }
//                         .padding(.vertical, 6)
//                     }
//                     .buttonStyle(.plain)
//                 }
//                 .listStyle(.insetGrouped)
//             }
//             .navigationTitle("Slash Commands")
//             .navigationBarTitleDisplayMode(.inline)
//             .toolbar {
//                 ToolbarItem(placement: .cancellationAction) {
//                     Button("Cancel") { isPresented = false }
//                 }
//                 ToolbarItem(placement: .confirmationAction) {
//                     if selectedCommandName != nil {
//                         Button("Clear") { selectedCommandName = nil }
//                     }
//                 }
//             }
//         }
//     }
// }

// MARK: - Working Directory Picker Sheet

struct WorkingDirectoryPickerSheet: View {
    @ObservedObject var model: AppViewModel
    @Binding var isPresented: Bool
    @State private var pendingWorkingDirectory: String = ""
    
    var body: some View {
        NavigationStack {
            List {
                // Current session's working directory
                Section {
                    if model.isPendingSession {
                        TextField("Working directory", text: $pendingWorkingDirectory)
#if os(iOS)
                            .textInputAutocapitalization(.never)
#endif
                            .disableAutocorrection(true)
                            .font(.system(.body, design: .monospaced))
                    } else {
                        HStack {
                            Image(systemName: "folder.fill")
                                .foregroundStyle(ForkColor.accent)
                            Text(model.currentSessionCwd.isEmpty ? "Not set" : model.currentSessionCwd)
                                .foregroundStyle(model.currentSessionCwd.isEmpty ? ForkColor.textSecondary : .primary)
                                .lineLimit(2)
                                .truncationMode(.middle)
                        }
                    }
                } header: {
                    Text("This Session")
                } footer: {
                    if model.isPendingSession {
                        Text("Change the working directory for this pending session before sending your first message.")
                    } else {
                        Text("The working directory for the current session. This is set when the session is created and cannot be changed.")
                    }
                }
                
                // Server's default working directory
                Section {
                    if model.isPendingSession {
                        Button {
                            pendingWorkingDirectory = model.workingDirectory
                        } label: {
                            HStack {
                                Image(systemName: "folder.badge.gearshape")
                                    .foregroundStyle(ForkColor.tone(.approval))
                                Text(model.workingDirectory.isEmpty ? "Not set" : model.workingDirectory)
                                    .foregroundStyle(model.workingDirectory.isEmpty ? ForkColor.textSecondary : .primary)
                                    .lineLimit(2)
                                    .truncationMode(.middle)
                                Spacer()
                                if pendingWorkingDirectory == model.workingDirectory {
                                    Image(systemName: "checkmark")
                                        .foregroundStyle(ForkColor.accent)
                                }
                            }
                        }
                        .buttonStyle(.plain)
                    } else {
                        HStack {
                            Image(systemName: "folder.badge.gearshape")
                                .foregroundStyle(ForkColor.tone(.approval))
                            Text(model.workingDirectory.isEmpty ? "Not set" : model.workingDirectory)
                                .foregroundStyle(model.workingDirectory.isEmpty ? ForkColor.textSecondary : .primary)
                                .lineLimit(2)
                                .truncationMode(.middle)
                        }
                    }
                } header: {
                    Text("Server Default")
                } footer: {
                        Text("New sessions will use this directory. You can change this in server settings.")
                }

                let excluded = Set([
                    model.currentSessionCwd.trimmingCharacters(in: .whitespacesAndNewlines),
                    model.workingDirectory.trimmingCharacters(in: .whitespacesAndNewlines)
                ].filter { !$0.isEmpty })
                let history = model.usedWorkingDirectoryHistory.filter { !excluded.contains($0) }

                if !history.isEmpty {
                    Section {
                        ForEach(history, id: \.self) { directory in
                            if model.isPendingSession {
                                Button {
                                    pendingWorkingDirectory = directory
                                } label: {
                                    HStack {
                                        Image(systemName: "folder")
                                            .foregroundStyle(ForkColor.textSecondary)
                                        Text(directory)
                                            .font(.system(.body, design: .monospaced))
                                            .lineLimit(1)
                                            .truncationMode(.middle)
                                        Spacer()
                                        if pendingWorkingDirectory == directory {
                                            Image(systemName: "checkmark")
                                                .foregroundStyle(ForkColor.accent)
                                        }
                                    }
                                }
                                .buttonStyle(.plain)
                            } else {
                                HStack {
                                    Image(systemName: "folder")
                                        .foregroundStyle(ForkColor.textSecondary)
                                    Text(directory)
                                        .font(.system(.body, design: .monospaced))
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                    Spacer()
                                }
                                .contextMenu {
                                    Button("Copy") {
#if os(iOS)
                                        UIPasteboard.general.string = directory
#else
                                        NSPasteboard.general.clearContents()
                                        NSPasteboard.general.setString(directory, forType: .string)
#endif
                                    }
                                }
                            }
                        }
                    } header: {
                        Text("Previously Used")
                    } footer: {
                        Text(model.isPendingSession ? "Tap to fill the working directory." : "Long-press a row to copy.")
                    }
                }
            }
            .navigationTitle("Working Directory")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .onAppear {
                pendingWorkingDirectory = model.currentSessionCwd
            }
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(model.isPendingSession ? "Save" : "Done") {
                        if model.isPendingSession {
                            model.updatePendingSessionWorkingDirectory(pendingWorkingDirectory)
                        }
                        isPresented = false
                    }
                }
            }
        }
    }
}
