import SwiftUI

/// Edits every argument of a proposal as text. Save sends a new revision, and Approve is still needed.
struct ProposalEditView: View {
    let original: [ProdProposal.Argument]
    let onSave: ([ProdProposal.Argument]) -> Void
    let onCancel: () -> Void

    @State private var draft: [ProdProposal.Argument]

    init(arguments: [ProdProposal.Argument],
         onSave: @escaping ([ProdProposal.Argument]) -> Void,
         onCancel: @escaping () -> Void) {
        self.original = arguments
        self.onSave = onSave
        self.onCancel = onCancel
        _draft = State(initialValue: arguments)
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    ForEach(draft.indices, id: \.self) { index in
                        let key = ProposalReviewModel.visible(draft[index].key)
                        let isProse = ["subject", "body"].contains(draft[index].key.lowercased())
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: key)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                                .accessibilityHidden(true)
                            TextField(key, text: $draft[index].value, axis: .vertical)
                                .font(.body)
                                .autocorrectionDisabled(!isProse)
                                .textInputAutocapitalization(isProse ? .sentences : .never)
                                .forkHitTarget()
                                .accessibilityLabel(Text(verbatim: key))
                        }
                    }
                } footer: {
                    Text("Saving makes a new revision. It still needs Approve.")
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
            .forkPage()
            .navigationTitle("Edit")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel", action: onCancel)
                        .forkHitTarget()
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") { onSave(draft) }
                        .disabled(draft == original)
                        .forkHitTarget()
                }
            }
        }
    }
}
