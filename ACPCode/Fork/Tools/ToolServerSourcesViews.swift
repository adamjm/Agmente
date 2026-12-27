import SwiftUI
import ACPClient

/// The Agenda rows of one server's screen (simplify-build-plan 6): "Use for tasks" and "Use for calendar", or "Used for
/// tasks" with "Stop using". Shown only when the gateway says which server is used for what.
struct ToolServerSourcesRows: View {
    @ObservedObject var model: ToolServerSourcesModel
    @ObservedObject var admin: GatewayMCPAdminModel

    var body: some View {
        if model.supported {
            Section {
                sourceRow(.tasks)
                sourceRow(.events)
                if let message = model.message {
                    Text(message).foregroundStyle(ForkColor.tone(.error))
                }
            } header: {
                Text("Agenda")
            } footer: {
                Text("The gateway reads a server only through a tool set to Allow. Nothing is stored until you choose Use and approve with Face ID.")
            }
        }
    }

    @ViewBuilder
    private func sourceRow(_ kind: GatewaySourceKind) -> some View {
        let word = SourceProposalPolicy.word(kind)
        if model.isUsed(kind) {
            HStack {
                Text("Used for \(word)")
                Spacer()
                Button("Stop using") { Task { await model.stop(kind) } }
                    // Only the button stops: a tap on the row's words must not.
                    .buttonStyle(.borderless)
                    .disabled(model.isBusy)
                    .accessibilityIdentifier("sourceStop.\(kind.rawValue)")
            }
        } else {
            Button("Use for \(word)") { Task { await model.open(kind) } }
                .disabled(model.isBusy)
                .accessibilityIdentifier("sourceUse.\(kind.rawValue)")
        }
    }
}

/// The review of one proposal: the tool, a sample as plain text, what else the server can do, and the problems. Use is
/// offered only when the owner may approve it. Closing the sheet stores nothing.
struct SourceReviewSheet: View {
    @ObservedObject var model: ToolServerSourcesModel
    @ObservedObject var admin: GatewayMCPAdminModel
    /// Closes the sheet and shows the tool on the screen behind it.
    let onShowTool: (String) -> Void
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                if let review = model.review {
                    content(review)
                }
            }
            .navigationTitle(model.review.map { "Use for \(SourceProposalPolicy.word($0.kind))" } ?? "")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                        .accessibilityIdentifier("sourceCancel")
                }
            }
        }
    }

    @ViewBuilder
    private func content(_ review: ToolServerSourcesModel.Review) -> some View {
        if let notice = review.notice {
            Section { Text(notice).font(ForkType.rowMeta).foregroundStyle(ForkColor.textSecondary) }
        }
        if let failure = review.failure {
            Section { Text(failure).foregroundStyle(ForkColor.tone(.error)) }
        }
        if let proposal = review.proposal {
            if proposal.needsAllow {
                Section {
                    Text("Set \(ToolText.line(proposal.tool)) to Allow first. It only reads. Nothing has been read yet.")
                    Button("Show the tool") {
                        onShowTool(proposal.tool)
                        dismiss()
                    }
                    .accessibilityIdentifier("sourceShowTool")
                }
            } else {
                proposalSections(proposal)
            }
        } else if review.failure == nil {
            Section {
                HStack(spacing: ForkSpacing.s8) {
                    ProgressView()
                    Text("Reading the tool").foregroundStyle(ForkColor.textSecondary)
                }
            }
        }
    }

    @ViewBuilder
    private func proposalSections(_ proposal: GatewaySourceProposal) -> some View {
        let sample = SourceProposalPolicy.sampleLines(proposal)
        Section {
            Text("Reads with \(ToolText.line(proposal.tool)).")
            // By position: two rows of a sample can read the same.
            ForEach(Array(sample.enumerated()), id: \.offset) { _, line in
                Text(verbatim: line).font(ForkType.rowMeta)
            }
            if sample.isEmpty {
                Text("The tool returned no rows to show.").foregroundStyle(ForkColor.textSecondary)
            }
            ForEach(SourceProposalPolicy.writesLines(proposal), id: \.self) { line in
                Text(line)
            }
        } header: {
            Text("What it would read")
        } footer: {
            Text("Text from the server, shown as plain text. Nothing is stored yet.")
        }
        let problems = SourceProposalPolicy.problemLines(proposal)
        if !problems.isEmpty {
            Section {
                ForEach(Array(problems.enumerated()), id: \.offset) { _, line in
                    Text(verbatim: line).foregroundStyle(ForkColor.tone(.error))
                }
                Text("This server can't be used yet.").foregroundStyle(ForkColor.textSecondary)
            }
        }
        Section {
            if !admin.canSign {
                Text("Pair this iPhone first. It must approve a change before this server is used.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                NavigationLink("Approve with \(DeviceWords.here)") {
                    DeviceEnrolmentView(serverId: admin.serverId, clientProvider: { admin.client })
                }
            }
            // The text that Face ID approves, also the names of the tools that add or finish.
            DisclosureGroup("Settings to approve") {
                Text(verbatim: ToolText.block(proposal.mappingText))
                    .font(.caption.monospaced())
                    .textSelection(.enabled)
            }
            .accessibilityIdentifier("sourceSettings")
            Button("Use") { Task { await model.use() } }
                .disabled(!SourceProposalPolicy.canUse(proposal) || !admin.canSign || model.isBusy)
                .accessibilityIdentifier("sourceUseConfirm")
        } footer: {
            Text("Use asks for Face ID, then this iPhone signs these settings.")
        }
    }
}
