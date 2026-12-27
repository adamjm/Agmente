import SwiftUI
import ACPClient

/// One server on the Tools screen (simplify 4.2): on or off for new sessions, each tool's choice, the review of new
/// tools, a test, and edit and delete. Choices are saved together, after Face ID, against the revision on screen.
struct ToolServerView: View {
    @StateObject private var model: ToolServerModel
    @StateObject private var sources: ToolServerSourcesModel
    @ObservedObject var admin: GatewayMCPAdminModel
    private let serverId: String
    /// The tool row a proposal points to. The list scrolls to it once the review sheet is closed.
    @State private var scrollTarget: String?

    @State private var allowingFor: ToolAllowTarget?
    @State private var expanded: Set<String> = []
    @State private var showingAllFor: Set<String> = []
    @State private var saveFailure: String?
    @State private var testing = false
    @State private var testResult: GatewayMCPTestResult?
    @State private var testFailure: String?
    @State private var confirmDelete = false
    @State private var deleting = false
    @State private var deleteFailure: String?
    @State private var confirmDiscard = false
    @Environment(\.dismiss) private var dismiss

    /// The tool an Allow answer is being asked for.
    struct ToolAllowTarget: Identifiable {
        let name: String
        let title: String
        /// The definition on screen when the question was asked.
        let schemaHash: String
        var id: String { name }
        var question: String { "Can \(title) run without asking?" }
    }

    init(serverId: String, service: any ToolsService, gate: any ProductivityGate, admin: GatewayMCPAdminModel) {
        self.serverId = serverId
        self.admin = admin
        _model = StateObject(wrappedValue: ToolServerModel(service: service, gate: gate, serverId: serverId))
        _sources = StateObject(wrappedValue: ToolServerSourcesModel(
            serverId: serverId, service: service, gate: gate,
            signUse: { kind, proposal in
                try await admin.useForAgenda(serverId: serverId, kind: kind, proposal: proposal)
            }))
    }

    var body: some View {
        ScrollViewReader { proxy in
        List {
            toolsSection
            ToolServerSourcesRows(model: sources, admin: admin)
            if let saveFailure {
                Section {
                    Text(saveFailure).foregroundStyle(ForkColor.tone(.error))
                }
            }
            if let entry = model.entry {
                actionsSection(entry)
            }
            if let error = model.errorMessage {
                Section {
                    Text(error).foregroundStyle(ForkColor.tone(.error))
                }
            }
        }
        .navigationTitle(model.server.map { ToolText.line($0.name) } ?? "Server")
        .navigationBarTitleDisplayMode(.inline)
        // Leaving with unsaved choices asks first; the swipe back is off while there are any.
        .navigationBarBackButtonHidden(!model.edits.isEmpty)
        .toolbar {
            // Save stays in sight: a choice made near the top of a long list must not be left behind unseen.
            if model.canSave || model.isSaving {
                ToolbarItem(placement: .confirmationAction) {
                    Button(model.isSaving ? "Saving" : "Save") {
                        Task { await save() }
                    }
                    .disabled(!model.canSave)
                    .accessibilityIdentifier("toolsSave")
                }
            }
            if !model.edits.isEmpty {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Back") { confirmDiscard = true }
                        .accessibilityIdentifier("toolsBack")
                }
            }
        }
        .confirmationDialog("Leave without saving?", isPresented: $confirmDiscard, titleVisibility: .visible) {
            Button("Discard changes", role: .destructive) { dismiss() }
            Button("Keep editing", role: .cancel) {}
        }
        .holdsProductivityReloads()
        .task {
            await model.load()
            await sources.load()
            if admin.approval == .unknown { await admin.refreshApproval() }
        }
        .refreshable {
            await model.load()
            await sources.load()
        }
        .confirmationDialog(
            allowingFor?.question ?? "",
            isPresented: Binding(get: { allowingFor != nil }, set: { if !$0 { allowingFor = nil } }),
            titleVisibility: .visible,
            presenting: allowingFor
        ) { target in
            ForEach(ToolAllowAnswer.allCases, id: \.self) { answer in
                Button(ToolAllowQuestion.title(for: answer)) {
                    model.answerAllow(answer, for: target.name, shownHash: target.schemaHash)
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: { _ in
            Text(ToolAllowQuestion.question)
        }
        .confirmationDialog(GatewayMCPAdminCopyText.deleteTitle, isPresented: $confirmDelete, titleVisibility: .visible) {
            Button("Delete", role: .destructive) { Task { await runDelete() } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(GatewayMCPAdminCopyText.deleteMessage)
        }
        .sheet(item: $sources.review) { _ in
            SourceReviewSheet(model: sources, admin: admin, onShowTool: { name in
                model.query = "" // a search could hide the row
                scrollTarget = "toolRow.\(name)"
            })
        }
        .onChange(of: scrollTarget) { _, target in
            guard let target else { return }
            withAnimation { proxy.scrollTo(target, anchor: .center) }
            scrollTarget = nil
        }
        }
    }

    // MARK: Tools

    @ViewBuilder
    private var toolsSection: some View {
        Section {
            if ToolsSearch.shows(toolCount: model.tools.count) {
                TextField("Search tools", text: $model.query)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .accessibilityIdentifier("toolsSearch")
            }
            ForEach(model.visibleTools) { tool in
                toolRow(tool)
            }
            if model.loaded.isEmpty, !model.isLoading {
                Text("This server has no tools yet. Test it to list them.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        } header: {
            Text("Tools")
        } footer: {
            Text("A new tool asks until you review it. Save applies every choice here and asks for Face ID.")
        }
    }

    /// One tool. The choice sits at the trailing edge beside the title when it fits, and below the title at large text
    /// sizes (simplify 7b). "New" sits beside the name, and the Details control has no empty space above it.
    private func toolRow(_ tool: ProdTool) -> some View {
        let title = ToolText.line(tool.title)
        return VStack(alignment: .leading, spacing: 4) {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .firstTextBaseline, spacing: 12) {
                    toolTitleBlock(tool, title: title)
                    Spacer(minLength: 8)
                    choiceMenu(tool, title: title)
                }
                VStack(alignment: .leading, spacing: 4) {
                    toolTitleBlock(tool, title: title)
                    choiceMenu(tool, title: title)
                }
            }
            if !tool.canAllow {
                Text(ToolServerModel.stillAsksSentence)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            if !tool.definition.isEmpty || !tool.schema.isEmpty {
                detailsView(tool)
            }
        }
        .id("toolRow.\(tool.name)")
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("toolRow.\(tool.name)")
    }

    /// The title, the name the agent calls, and the marks that say what is pending.
    private func toolTitleBlock(_ tool: ProdTool, title: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 6) {
                Text(title).font(ForkType.rowTitle)
                if tool.isNew {
                    Text("New").font(ForkType.rowMeta).foregroundStyle(ForkColor.tone(.approval))
                }
            }
            // The name the agent calls. A title alone could pass one tool off as another.
            if tool.name != tool.title {
                Text(ToolText.line(tool.name))
                    .font(ForkType.rowMeta.monospaced())
                    .foregroundStyle(ForkColor.textSecondary)
            }
            if model.isEdited(tool.name) {
                Text("Not saved").font(ForkType.rowMeta).foregroundStyle(ForkColor.tone(.approval))
            }
        }
    }

    private func choiceMenu(_ tool: ProdTool, title: String) -> some View {
        let label = "\(title), \(ProdToolCopy.word(tool.rule))"
        return Menu {
            Button {
                model.choose(.off, for: tool.name)
            } label: {
                Label("Off", systemImage: "nosign")
            }
            Button {
                model.choose(.asks, for: tool.name)
            } label: {
                Label("Ask", systemImage: "exclamationmark.circle")
            }
            Button {
                allowingFor = ToolAllowTarget(name: tool.name, title: title, schemaHash: tool.schemaHash)
            } label: {
                Label("Allow", systemImage: "checkmark")
            }
            .disabled(!tool.canAllow)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: ProdToolCopy.glyph(tool.rule))
                Text(ProdToolCopy.word(tool.rule))
                Image(systemName: "chevron.up.chevron.down").font(.caption2)
            }
            .foregroundStyle(ForkColor.tone(ProdToolCopy.tone(tool.rule)))
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .disabled(model.isSaving)
        .accessibilityLabel(label)
        .accessibilityIdentifier("toolChoice.\(tool.name)")
    }

    /// The description and input schema are the server's own text: plain, shortened, and opened with More.
    @ViewBuilder
    private func detailsView(_ tool: ProdTool) -> some View {
        Button(expanded.contains(tool.name) ? "Hide details" : "Details") {
            if expanded.contains(tool.name) { expanded.remove(tool.name) } else { expanded.insert(tool.name) }
        }
        .font(ForkType.rowMeta)
        .buttonStyle(.borderless)
        // The text sits at the top of the touch target, so the empty part of it falls below, not above (simplify 7b).
        .frame(minHeight: 44, alignment: .top)
        .accessibilityIdentifier("toolDetails.\(tool.name)")
        if expanded.contains(tool.name) {
            let full = showingAllFor.contains(tool.name)
            let parts = [tool.definition, tool.schema.isEmpty ? "" : "Input: \(tool.schema)"].filter { !$0.isEmpty }
            let text = ToolText.block(parts.joined(separator: "\n\n"))
            let shortened = ToolDescriptionText.shortened(text)
            Text(verbatim: full ? text : shortened.text)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            if shortened.isCut, !full {
                Button("More") { showingAllFor.insert(tool.name) }
                    .font(ForkType.rowMeta)
                    .buttonStyle(.borderless)
                    .frame(minHeight: 44)
            }
        }
    }

    // MARK: Actions

    @ViewBuilder
    private func actionsSection(_ entry: GatewayMCPServer) -> some View {
        Section {
            Button {
                Task { await runTest() }
            } label: {
                Label(testing ? "Testing..." : "Test", systemImage: "checkmark.seal")
            }
            .disabled(testing || entry.runsOutsideSandbox)
            .accessibilityIdentifier("mcpAdminTest")
            if let testFailure {
                Text(testFailure).foregroundStyle(ForkColor.tone(.error))
            } else if let testResult {
                ForEach(testResult.tools) { tool in
                    Text(verbatim: ToolText.line(tool.name))
                }
            }
            if entry.runsOutsideSandbox {
                Text(GatewayMCPAdminCopyText.hostOnly).foregroundStyle(ForkColor.textSecondary)
            } else if entry.madeByAgent {
                Text(GatewayMCPAdminCopyText.agentMade).foregroundStyle(ForkColor.textSecondary)
            } else if admin.canSign {
                NavigationLink("Edit") {
                    GatewayMCPServerEditor(admin: admin, original: entry, prefill: nil) {
                        Task { await model.load() }
                    }
                }
                .accessibilityIdentifier("mcpAdminEdit")
            }
        }
        Section {
            Button("Delete server", role: .destructive) { confirmDelete = true }
                .disabled(deleting || !admin.canSign)
                .accessibilityIdentifier("mcpAdminDelete")
            if let deleteFailure {
                Text(deleteFailure).foregroundStyle(ForkColor.tone(.error))
            }
        } footer: {
            if !admin.canSign {
                Text("Approve with \(DeviceWords.here) on the Tools screen to edit or delete.")
            }
        }
    }

    private func save() async {
        saveFailure = nil
        let saved = await model.save()
        if !saved, model.errorMessage == nil {
            saveFailure = "Nothing was saved."
        }
    }

    private func runTest() async {
        guard let entry = model.entry else { return }
        testing = true
        testFailure = nil
        defer { testing = false }
        do {
            let result = try await admin.test(id: entry.id)
            if let failure = result.failureSentence {
                testFailure = failure
                testResult = nil
            } else {
                testResult = result
            }
        } catch {
            testFailure = GatewayMCPAdminError.sentence(for: error)
        }
    }

    private func runDelete() async {
        guard let entry = model.entry else { return }
        deleting = true
        deleteFailure = nil
        defer { deleting = false }
        do {
            try await admin.delete(id: entry.id)
            dismiss()
        } catch {
            deleteFailure = GatewayMCPAdminError.sentence(for: error)
        }
    }
}
