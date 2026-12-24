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
                        let position = cardPosition(of: piece.id)
                        VStack(alignment: .leading, spacing: 2) {
                            if let key = piece.key {
                                if !position.isTop { Divider().overlay(ForkColor.divider) }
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
                        .modifier(ArgumentCardSlice(position: position))
                        // Takes back the stack spacing, so that the slices make one card.
                        .padding(.bottom, position.isBottom ? 0 : -10)
                    }
                    // The end of the arguments.
                    Divider().overlay(ForkColor.divider).onAppear { argumentsShown = true }
                    notice(approval.blockReason, "exclamationmark.triangle", "productivityApprovalBlocked")
                    ForEach(choices) { choice in
                        // Only the first allowing choice is filled: one main action.
                        let style: ForkButtonStyle = !choice.isAllow ? .forkDestructive
                            : choice.id == choices.first(where: \.isAllow)?.id ? .forkPrimary : .forkSecondary
                        Button {
                            onAnswer(choice.optionId)
                            dismiss()
                        } label: {
                            Text(verbatim: ProposalReviewModel.visible(choice.name))
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(style)
                        .disabled(!gate.isEnabled(allowOption: choice.isAllow))
                        .accessibilityIdentifier("productivityApproval.option.\(choice.optionId)")
                    }
                }
                .padding(16)
            }
            .background(ForkColor.page)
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
                .foregroundStyle(ForkColor.tone(.approval))
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier(identifier)
        }
    }

    private func cardPosition(of id: ProductivityToolApproval.Piece.ID) -> ForkCardPosition {
        let pieces = approval.displayPieces
        let index = pieces.firstIndex { $0.id == id } ?? 0
        return ForkCardPosition(index: index, count: pieces.count)
    }

    private var gate: ProductivityApprovalGate {
        ProductivityApprovalGate(reviewRequired: true, argumentsShown: argumentsShown, blocked: approval.blockReason != nil)
    }
}

/// One argument piece's share of the arguments card. Each piece stays its own view in the lazy stack.
private struct ArgumentCardSlice: ViewModifier {
    let position: ForkCardPosition

    func body(content: Content) -> some View {
        let top = position.isTop ? ForkLayout.cardRadius : 0
        let bottom = position.isBottom ? ForkLayout.cardRadius : 0
        content
            .padding(.horizontal, ForkSpacing.s12)
            .padding(.top, position.isTop ? ForkSpacing.s12 : 5)
            .padding(.bottom, position.isBottom ? ForkSpacing.s12 : 5)
            .background(
                UnevenRoundedRectangle(topLeadingRadius: top, bottomLeadingRadius: bottom,
                                       bottomTrailingRadius: bottom, topTrailingRadius: top)
                    .fill(ForkColor.card)
                    .overlay(ForkCardEdge(position: position).stroke(ForkColor.border, lineWidth: 1))
            )
    }
}
