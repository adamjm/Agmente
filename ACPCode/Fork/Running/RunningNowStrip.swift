import SwiftUI
import ACP
import ACPClient

/// The "Running now" strip under the session transcript: the running tool calls and open approvals of the
/// current turn. It draws nothing when there is no running work. It never shows raw tool output.
///
/// An approval the agent is waiting on shows its options here, so the person can answer without scrolling
/// the transcript to find the card. A tap sends the same answer as the card (`onAnswer`); nothing is answered
/// without a tap (D-009).
struct RunningNowStrip: View {
    /// Computed once by the session view model (cached by transcript revision), not from the messages here.
    let work: RunningWork
    let approvals: [OpenApproval]
    var onAnswer: (ACP.ID, String) -> Void = { _, _ in }
    @State private var reviewing: Review?

    private struct Review: Identifiable {
        let id = UUID()
        let requestId: ACP.ID
        let approval: ProductivityToolApproval
        let options: [ACPPermissionOption]
    }

    var body: some View {
        if !work.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                if work.runningToolCount > 0 {
                    Label("Running now: \(work.runningToolCount) \(work.runningToolCount == 1 ? "tool" : "tools")", systemImage: "gearshape.2")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(ForkColor.tone(.running))
                        .accessibilityIdentifier("runningNow.count")

                    ForEach(Array(work.listedTools.enumerated()), id: \.offset) { _, tool in
                        Text(tool.title)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }

                    if work.hiddenToolCount > 0 {
                        Text("and \(work.hiddenToolCount) more")
                            .font(.caption)
                            .foregroundStyle(ForkColor.textSecondary)
                    }
                }

                if work.openApprovals > 0 {
                    Label(
                        work.openApprovals == 1 ? "Awaiting approval" : "\(work.openApprovals) awaiting approval",
                        systemImage: "hand.raised"
                    )
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(ForkColor.tone(.approval))
                    .accessibilityIdentifier("runningNow.approval")
                }

                ForEach(Array(approvals.enumerated()), id: \.offset) { _, approval in
                    approvalRow(approval)
                }

                Text("Subagent work is not shown.")
                    .font(.caption2)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(10)
            .background(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(ForkColor.card)
                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(ForkColor.border, lineWidth: 1))
            )
            .padding(.horizontal, 12)
            .padding(.bottom, 6)
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("runningNow.strip")
            .sheet(item: $reviewing) { review in
                ProductivityApprovalSheet(
                    approval: review.approval,
                    choices: review.options.map {
                        ProductivityApprovalChoice(optionId: $0.optionId, name: $0.name,
                                                   isAllow: $0.kind != .rejectOnce && $0.kind != .rejectAlways)
                    }
                ) { onAnswer(review.requestId, $0) }
            }
        }
    }

    /// The tool's title and one button per option the agent offered for it.
    @ViewBuilder
    private func approvalRow(_ approval: OpenApproval) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(verbatim: approval.productivity == nil ? approval.title : ProposalReviewModel.visible(approval.title))
                .font(.system(.caption, design: .monospaced))
                .lineLimit(1)
                .truncationMode(.middle)
            if let productivity = approval.productivity {
                Button("Review and answer") {
                    reviewing = Review(requestId: approval.requestId, approval: productivity, options: approval.options)
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .accessibilityIdentifier("runningNow.review")
            } else {
                HStack(spacing: 8) {
                    ForEach(approval.options, id: \.optionId) { option in
                        Button(option.name.truncatedLabel(maxChars: 24)) {
                            onAnswer(approval.requestId, option.optionId)
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                        .lineLimit(1)
                        .accessibilityIdentifier("runningNow.approve.\(option.optionId)")
                    }
                }
            }
        }
        .accessibilityIdentifier("runningNow.approvalRow")
    }
}
