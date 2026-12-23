import SwiftUI

/// "Review an action" (plan 6.3). Shows exactly what will run, then Approve, Edit or Discard.
/// Entry point: `ProposalReviewView(service:proposalId:)`, inside a NavigationStack.
struct ProposalReviewView: View {
    @StateObject private var model: ProposalReviewModel
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    /// True for a moment after new text appears, so that a second quick tap cannot approve unread text.
    @State private var settling = true

    init(service: any ProductivityService, proposalId: String) {
        _model = StateObject(wrappedValue: ProposalReviewModel(service: service, proposalId: proposalId))
    }

    var body: some View {
        content
            .navigationBarTitleDisplayMode(.inline)
            .task { await model.load() }
            .task(id: model.proposal?.argsHash) {
                settling = true
                try? await Task.sleep(for: .seconds(1))
                if !Task.isCancelled { settling = false }
            }
            .task(id: model.proposal?.expires) {
                guard let expires = model.proposal?.expires else { return }
                try? await Task.sleep(for: .seconds(max(0, expires.timeIntervalSinceNow)))
                if !Task.isCancelled { model.expireIfDue() }
            }
            .onChange(of: model.badge?.text) { _, text in
                if let text { AccessibilityNotification.Announcement(text).post() }
            }
            .sheet(isPresented: $model.isEditing) {
                if let proposal = model.proposal {
                    ProposalEditView(
                        arguments: proposal.arguments,
                        onSave: { arguments in Task { await model.saveEdit(arguments) } },
                        onCancel: { model.isEditing = false }
                    )
                }
            }
    }

    @ViewBuilder
    private var content: some View {
        if let proposal = model.proposal {
            VStack(spacing: 0) {
                ScrollView {
                    VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                        header(proposal)
                        if let notice = model.notice {
                            Text(verbatim: notice)
                                .font(.callout)
                                .foregroundStyle(ForkColor.textPrimary)
                                .accessibilityAddTraits(.isStaticText)
                        }
                        Text(verbatim: ProposalReviewModel.visible(proposal.title))
                            .font(.title2.weight(.bold))
                            .foregroundStyle(ForkColor.textPrimary)
                            .accessibilityAddTraits(.isHeader)
                        ForEach(model.warnings, id: \.self) { warning in
                            Label {
                                Text(verbatim: warning)
                            } icon: {
                                Image(systemName: "exclamationmark.triangle")
                            }
                            .font(.callout)
                            .foregroundStyle(ForkColor.tone(.approval))
                        }
                        ProposalArgumentsView(fields: model.fields)
                        if let source = proposal.source {
                            sourceSection(source)
                        }
                        whatRunsSection(proposal)
                    }
                    .padding(ForkSpacing.rowHorizontal)
                }
                // New text starts from the top, where the notice is.
                .id(proposal.argsHash)
                bottomBar
            }
        } else {
            switch model.phase {
            case .loadFailed(let message), .actionFailed(let message):
                VStack(spacing: ForkSpacing.s12) {
                    Text(verbatim: message)
                        .multilineTextAlignment(.center)
                    Button("Try again") { Task { await model.load() } }
                        .forkHitTarget()
                }
                .padding(ForkSpacing.rowHorizontal)
            case .gone:
                Text(verbatim: ProductivityError.notFound.message)
                    .padding(ForkSpacing.rowHorizontal)
            default:
                ProgressView()
            }
        }
    }

    private func header(_ proposal: ProdProposal) -> some View {
        HStack {
            Spacer()
            if let badge = model.badge {
                ProdPill(text: badge.text, glyph: badge.glyph, tone: badge.tone)
            }
        }
    }

    private func sourceSection(_ source: ProdProposal.Source) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            ProdSectionHeader(title: "Why this was drafted")
            card(
                glyph: "envelope",
                title: ProposalReviewModel.visible("\(source.from), \(source.time)"),
                detail: "\u{201C}\(ProposalReviewModel.visible(source.quote))\u{201D}"
            )
        }
    }

    private func whatRunsSection(_ proposal: ProdProposal) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            ProdSectionHeader(title: "What will run")
            let parts = ProposalReviewModel.visible(proposal.whatRuns).split(separator: ". ", maxSplits: 1).map(String.init)
            card(glyph: "arrow.up", title: parts.first ?? "", detail: parts.count > 1 ? parts[1] : nil)
        }
    }

    private func card(glyph: String, title: String, detail: String?) -> some View {
        HStack(spacing: ForkSpacing.s12) {
            Image(systemName: glyph)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: title)
                    .font(ForkType.rowTitle)
                    .foregroundStyle(ForkColor.textPrimary)
                if let detail {
                    Text(verbatim: detail)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(ForkSpacing.rowHorizontal)
        .background(RoundedRectangle(cornerRadius: 12).fill(ForkColor.surfaceRow))
        .accessibilityElement(children: .combine)
    }

    private var bottomBar: some View {
        VStack(spacing: ForkSpacing.s8) {
            if model.phase == .changed, let notice = model.notice {
                Text(verbatim: notice)
                    .font(.callout.weight(.semibold))
                    .foregroundStyle(ForkColor.textPrimary)
            }
            if canRetry {
                Button("Try again") { Task { await model.load() } }
                    .buttonStyle(.bordered)
                    .controlSize(.large)
            }
            if let expiry = model.expiryText {
                Text(verbatim: expiry)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .multilineTextAlignment(.center)
            }
            if model.canAct || model.phase == .sending {
                actionButtons
            }
        }
        .padding(ForkSpacing.rowHorizontal)
        .frame(maxWidth: .infinity)
        .background(ForkColor.surfaceGrouped)
    }

    /// A failed reload or a lost connection leaves the text on screen with no buttons; this reads it again.
    private var canRetry: Bool {
        switch model.phase {
        case .offline, .loadFailed: return true
        default: return false
        }
    }

    @ViewBuilder
    private var actionButtons: some View {
        let stack = dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(spacing: ForkSpacing.s8))
            : AnyLayout(HStackLayout(spacing: ForkSpacing.s8))
        // `.controlSize(.large)` keeps each button at least 44 pt high.
        stack {
            Button { Task { await model.discard() } } label: {
                Text("Discard").frame(maxWidth: .infinity)
            }
            .buttonStyle(.bordered)
            .controlSize(.large)
            .tint(.red)
            .disabled(!model.canAct || settling)
            Button { model.beginEdit() } label: {
                Text("Edit").frame(maxWidth: .infinity)
            }
            .buttonStyle(.bordered)
            .controlSize(.large)
            .disabled(!model.canAct || settling)
            Button {
                Task { await model.approve() }
            } label: {
                Group {
                    if model.phase == .sending && model.busyWord == "Sending…" {
                        Label("Sending…", systemImage: "paperplane")
                    } else {
                        Text(verbatim: model.approveTitle)
                    }
                }
                .frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(!model.canApprove || settling)
            .accessibilityLabel(Text(verbatim: model.approveAccessibilityLabel))
        }
    }
}
