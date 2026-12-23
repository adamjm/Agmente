import SwiftUI

/// One choice the person can make on a productivity approval. Built from the options the agent offered.
struct ProductivityApprovalChoice: Identifiable, Equatable {
    let optionId: String
    let name: String
    /// False only for a plain reject. Any other kind is held like Allow.
    let isAllow: Bool
    var id: String { optionId }
}

/// The review sheet for a productivity approval: every argument, then the choices. Allow stays off until the
/// end of the arguments has appeared. Reject and Close are always on. Nothing is answered on arrival.
struct ProductivityApprovalSheet: View {
    let approval: ProductivityToolApproval
    let choices: [ProductivityApprovalChoice]
    let onAnswer: (String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var argumentsShown = false

    var body: some View {
        NavigationStack {
            ScrollView {
                // Lazy, so the marker after the last argument appears only when the person gets there.
                LazyVStack(alignment: .leading, spacing: 10) {
                    Text(verbatim: approval.heading)
                        .font(.headline)
                        .fixedSize(horizontal: false, vertical: true)
                    notice(approval.repeatNotice, "arrow.clockwise", "productivityApprovalRepeat")
                    notice(approval.lookAlikeWarning, "textformat.abc.dottedunderline", "productivityApprovalLookAlike")
                    notice(approval.hasNumbers ? ProductivityToolApproval.numberNoticeText : nil, "number", "productivityApprovalNumbers")
                    Text("Arguments")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(ForkColor.textSecondary)
                    if approval.arguments.isEmpty {
                        Text("No arguments were sent.")
                            .font(.body)
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityIdentifier("productivityApprovalNoArguments")
                    }
                    ForEach(approval.displayPieces) { piece in
                        VStack(alignment: .leading, spacing: 2) {
                            if let key = piece.key {
                                Divider()
                                Text(verbatim: key)
                                    .font(ForkType.rowMeta)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                            Text(verbatim: piece.text)
                                .font(.body)
                                .foregroundStyle(ForkColor.textPrimary)
                                .fixedSize(horizontal: false, vertical: true)
                                .textSelection(.enabled)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .accessibilityElement(children: .combine)
                        .accessibilityIdentifier("productivityApprovalArgument")
                    }
                    // The end of the arguments.
                    Divider().onAppear { argumentsShown = true }
                    notice(approval.blockReason, "exclamationmark.triangle", "productivityApprovalBlocked")
                    ForEach(choices) { choice in
                        Button {
                            onAnswer(choice.optionId)
                            dismiss()
                        } label: {
                            Text(verbatim: ProposalReviewModel.visible(choice.name))
                                .font(.subheadline.weight(.semibold))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.bordered)
                        .tint(choice.isAllow ? .green : .red)
                        .disabled(!gate.isEnabled(allowOption: choice.isAllow))
                        .accessibilityIdentifier("productivityApproval.option.\(choice.optionId)")
                    }
                }
                .padding(16)
            }
            .navigationTitle("Review action")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Close") { dismiss() } }
            }
        }
    }

    @ViewBuilder
    private func notice(_ text: String?, _ symbol: String, _ identifier: String) -> some View {
        if let text {
            Label(text, systemImage: symbol)
                .font(.footnote.weight(.semibold))
                .foregroundStyle(.orange)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier(identifier)
        }
    }

    private var gate: ProductivityApprovalGate {
        ProductivityApprovalGate(reviewRequired: true, argumentsShown: argumentsShown, blocked: approval.blockReason != nil)
    }
}
