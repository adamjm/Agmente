import SwiftUI

/// The lines under an approval's title: the argument preview first, then the assistant's note as its own labelled
/// block. The note never replaces the arguments (TodayRows.argumentPreview).
struct ProposalPreviewLines: View {
    let preview: String
    /// The assistant's note text. Empty when there is none, and then no note block is shown.
    let note: String

    init(preview: String, note: String) {
        self.preview = preview
        self.note = note
    }

    init(proposal: ProdProposal) {
        self.init(preview: TodayRows.argumentPreview(proposal), note: proposal.summary)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            // Already marked and split into lines by TodayRows.argumentPreview.
            Text(verbatim: preview)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            if !note.isEmpty {
                AssistantNoteLine(note: ProdAssistantNote(text: TodayRows.oneLine(note), created: nil))
            }
        }
    }
}
