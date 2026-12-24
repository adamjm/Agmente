import SwiftUI

/// The assistant's note under an event or task. It is labelled as the assistant's, and its text is plain: no markdown
/// and no link detection (`Text(verbatim:)`), because the text is model output that mail can influence.
struct AssistantNoteLine: View {
    let note: ProdAssistantNote

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            Text(verbatim: TodayRows.assistantNoteHeading)
                .font(ForkType.rowMeta.weight(.semibold))
                .foregroundStyle(ForkColor.textSecondary)
            Text(verbatim: note.text)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        // A row that ignores its children names the note in its own label (TodayRows); others read it from here.
        .accessibilityElement(children: .combine)
    }
}
