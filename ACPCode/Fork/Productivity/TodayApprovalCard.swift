import SwiftUI

/// An approval on the wide Today screen (plan 6.16). Closed, it is one line. Open, it shows the whole action
/// and offers the answer. An action too long to show here offers only the full review.
struct TodayApprovalCard: View {
    let service: any ProductivityService
    let proposal: ProdProposal
    let isExpanded: Bool
    let toggle: () -> Void
    /// Opens the full review. A link inside a list row would make the whole row navigate, so the owner does it.
    let review: () -> Void
    let onChanged: () -> Void

    /// The most an open card shows. Past this, the person reads it on the review screen.
    static func fitsInline(_ proposal: ProdProposal) -> Bool {
        let values = proposal.arguments.map { $0.key + $0.value }
        let length = values.reduce(0) { $0 + $1.count }
        let lines = values.reduce(0) { $0 + $1.split(separator: "\n", omittingEmptySubsequences: false).count }
        return proposal.arguments.count <= 6 && length <= 400 && lines <= 10
    }

    var body: some View {
        let row = TodayApprovalRow(proposal)
        VStack(alignment: .leading, spacing: 0) {
            Button(action: toggle) {
                HStack(alignment: .top, spacing: ForkSpacing.s12) {
                    Image(systemName: row.glyph)
                        .foregroundStyle(ForkColor.tone(.approval))
                        .accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: ProposalReviewModel.visible(row.title)).font(ForkType.rowTitle)
                        if !row.summary.isEmpty {
                            Text(verbatim: ProposalReviewModel.visible(row.summary))
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                    Spacer(minLength: 0)
                    Image(systemName: isExpanded ? "chevron.up" : "chevron.down")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityHidden(true)
                }
                .padding(ForkSpacing.s12)
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(row.accessibilityLabel)
            .accessibilityHint(isExpanded ? "Closes the details" : "Shows the details")

            if isExpanded {
                Divider()
                TodayApprovalDetail(service: service, proposalId: proposal.id, review: review, onChanged: onChanged)
                    .id(proposal.id)
            }
        }
        .background(RoundedRectangle(cornerRadius: 14, style: .continuous).fill(ForkColor.card))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(isExpanded ? ForkColor.buttonPrimary : ForkColor.border, lineWidth: isExpanded ? 2 : 1)
        }
        .padding(.vertical, ForkSpacing.s4)
    }
}

/// The open part of a card. It reads the proposal again, and what it shows is what Approve sends the hash of.
private struct TodayApprovalDetail: View {
    @StateObject private var model: ProposalReviewModel
    private let review: () -> Void
    private let onChanged: () -> Void

    init(service: any ProductivityService, proposalId: String, review: @escaping () -> Void,
         onChanged: @escaping () -> Void) {
        self.review = review
        self.onChanged = onChanged
        _model = StateObject(wrappedValue: ProposalReviewModel(service: service, proposalId: proposalId))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            if let proposal = model.proposal {
                let fits = TodayApprovalCard.fitsInline(proposal)
                Text(verbatim: ProposalReviewModel.visible(proposal.whatRuns))
                    .font(.subheadline)
                if fits {
                    ForEach(proposal.arguments) { argument in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: ProposalReviewModel.visible(argument.key))
                                .font(.caption)
                                .foregroundStyle(ForkColor.textSecondary)
                            Text(verbatim: ProposalReviewModel.visible(argument.value))
                                .font(.footnote.monospaced())
                        }
                        .accessibilityElement(children: .combine)
                    }
                } else {
                    Text("Too long to show here. Review it before you approve.")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                ForEach(model.warnings, id: \.self) { warning in
                    Label(warning, systemImage: "exclamationmark.triangle")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.tone(.approval))
                }
                status
                HStack(spacing: ForkSpacing.s8) {
                    Button("Discard") {
                        Task {
                            await model.discard()
                            onChanged()
                        }
                    }
                    .buttonStyle(ForkButtonStyle(kind: .destructive, fillsWidth: false))
                    .disabled(!model.canAct)
                    Button("Review", action: review)
                    .buttonStyle(ForkButtonStyle(kind: .secondary, fillsWidth: !fits))
                    if fits {
                        Button(model.approveTitle) {
                            Task {
                                await model.approve()
                                onChanged()
                            }
                        }
                        .buttonStyle(.forkPrimary)
                        .disabled(!model.canApprove)
                        .accessibilityLabel(model.approveAccessibilityLabel)
                    }
                }
            } else {
                status
                if model.phase == .loading { ProgressView() }
            }
        }
        .padding(ForkSpacing.s12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .task { await model.load() }
    }

    @ViewBuilder
    private var status: some View {
        if let notice = model.notice {
            Text(verbatim: ProposalReviewModel.visible(notice))
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        if case .sent(let at) = model.phase {
            Label("Sent at \(at)", systemImage: "checkmark.circle")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.tone(.ok))
        }
    }
}
