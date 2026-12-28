import SwiftUI

// Builder: review, "All tools" (docs/design/productivity-area-plan.md, 6.10). A routine narrows a
// tool's global rule: Runs to Asks or Off, Asks to Off. It can never make a rule looser.

struct RoutineToolsNarrowingView: View {
    @ObservedObject var model: RoutineReviewModel

    var body: some View {
        List {
            Section {
                Text("A routine can only make a tool stricter. Saving needs Face ID and pauses the routine until you rehearse it again.")
                    .font(ForkType.rowMeta)
            }
            ForEach(model.routineServers) { server in
                Section {
                    ForEach(model.toolRows.filter { $0.serverId == server.id }) { row in
                        toolRow(row)
                    }
                } header: {
                    Text(verbatim: server.name)
                }
            }
            if let message = model.saveMessage {
                Section {
                    Label(message, systemImage: "exclamationmark.triangle")
                }
            }
        }
        .forkPage()
        .navigationTitle("Tools")
        .navigationBarTitleDisplayMode(.inline)
    }

    private func toolRow(_ row: RoutineReviewModel.ToolRow) -> some View {
        HStack(spacing: ForkSpacing.s8) {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: row.tool.title).font(ForkType.rowTitle)
                Text(verbatim: row.tool.name)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                if row.effective != row.tool.rule {
                    Text("Stricter in this routine")
                        .font(ForkType.rowMeta)
                }
            }
            Spacer(minLength: ForkSpacing.s8)
            Menu {
                ForEach(RoutineToolRules.stricterChoices(global: row.effective), id: \.self) { rule in
                    Button { Task { await model.narrow(row, to: rule) } } label: {
                        Label(ProdToolCopy.word(rule), systemImage: rule.routineGlyph)
                    }
                }
            } label: {
                Label(ProdToolCopy.word(row.effective), systemImage: row.effective.routineGlyph)
                    .font(ForkType.rowTitle)
                    .forkHitTarget()
            }
            .disabled(model.isSaving || RoutineToolRules.stricterChoices(global: row.effective).isEmpty)
            .accessibilityLabel("\(row.tool.title), \(ProdToolCopy.word(row.effective))")
        }
    }
}
