import SwiftUI

// Builder: files, "Edit" (docs/design/productivity-area-plan.md, 6.12). An in-app text editor, as
// the skills editor. The gate and the save are in `RoutineFilesModel`; this sheet only collects text.

struct RoutineFileEditor: View {
    typealias Save = (String) async -> Bool

    let title: String
    private let initialText: String
    private let onSave: Save
    private let failureText: () -> String?
    @Environment(\.dismiss) private var dismiss
    @State private var draft: String
    @State private var isSaving = false
    @State private var failure: String?

    init(title: String, initialText: String, failureText: @escaping () -> String? = { nil }, onSave: @escaping Save) {
        self.failureText = failureText
        self.title = title
        self.initialText = initialText
        self.onSave = onSave
        _draft = State(initialValue: initialText)
    }

    private var overLimit: Bool {
        !RoutineFileRules.isWithinLimit(draft)
    }

    private var canSave: Bool {
        !overLimit && !isSaving && draft != initialText
    }

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: ForkSpacing.s8) {
                TextEditor(text: $draft)
                    .font(.system(.body, design: .monospaced))
                    .accessibilityLabel("\(title) text")
                    .padding(ForkSpacing.s8)
                    .background(RoundedRectangle(cornerRadius: 12).fill(ForkColor.surfaceRow))

                if overLimit {
                    Label("Over 64 KiB. Shorten the file to save it.", systemImage: "exclamationmark.triangle")
                        .font(ForkType.rowMeta)
                } else {
                    Text("\(draft.utf8.count) of 65,536 bytes")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if let failure {
                    Label(failure, systemImage: "exclamationmark.triangle")
                        .font(ForkType.rowMeta)
                }
                Text("Saving pauses the routine until you rehearse it again.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            .padding()
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") { save() }
                        .disabled(!canSave)
                }
            }
        }
        // A swipe must not throw away an edit. "Cancel" still closes the sheet.
        .interactiveDismissDisabled(draft != initialText)
    }

    private func save() {
        guard canSave else { return }
        isSaving = true
        failure = nil
        let text = draft
        Task {
            let saved = await onSave(text)
            isSaving = false
            if saved {
                dismiss()
            } else {
                failure = failureText() ?? "The file wasn't saved."
            }
        }
    }
}
