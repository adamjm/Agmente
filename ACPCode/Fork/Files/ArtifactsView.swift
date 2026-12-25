import SwiftUI
import ACPClient

/// The files a session created or changed, grouped by turn (FR-87). Shown from the session menu.
struct ArtifactsSheet: View {
    let scope: ArtifactsModel.Scope
    let title: String
    let source: ProjectFileSource

    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            ArtifactsListView(scope: scope, source: source, emptyText: "No files were created or changed here.")
                .navigationTitle(title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { dismiss() }
                            .accessibilityIdentifier("artifactsDone")
                    }
                }
        }
    }
}

/// "Files from this run" (FR-87): a row that opens the list in a sheet. The list scrolls by itself, so it is
/// never put inside another scrolling panel. The iPhone's recent runs and the iPad's run panel both use it.
struct RunFilesButton: View {
    let runId: String
    let source: ProjectFileSource
    @State private var isOpen = false

    var body: some View {
        Button {
            isOpen = true
        } label: {
            Label("Files from this run", systemImage: "doc.on.doc")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.buttonPrimary)
                .frame(maxWidth: .infinity, alignment: .leading)
                .forkHitTarget()
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("runFiles")
        .sheet(isPresented: $isOpen) {
            NavigationStack {
                ArtifactsListView(scope: .run(runId), source: source, emptyText: "This run created no files.")
                    .navigationTitle("Files from this run")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .confirmationAction) {
                            Button("Done") { isOpen = false }
                        }
                    }
            }
        }
    }
}

/// The artifacts list, grouped by turn, with a preview for each file.
struct ArtifactsListView: View {
    @StateObject private var model: ArtifactsModel
    let source: ProjectFileSource
    let emptyText: String
    @State private var previewTarget: FileOpenTarget?

    init(scope: ArtifactsModel.Scope, source: ProjectFileSource, emptyText: String) {
        self.source = source
        self.emptyText = emptyText
        _model = StateObject(wrappedValue: ArtifactsModel(scope: scope, source: source))
    }

    var body: some View {
        List {
            if let errorText = model.errorText {
                Section {
                    Text(errorText)
                        .accessibilityIdentifier("artifactsError")
                    Button("Try again") { Task { await model.load() } }
                }
            }
            ForEach(model.groups) { group in
                Section(group.turn.map { "Turn \($0)" } ?? "Other files") {
                    ForEach(group.artifacts) { artifact in
                        Button {
                            if let projectId = model.projectId {
                                previewTarget = FileOpenTarget(projectId: projectId, path: artifact.path)
                            }
                        } label: {
                            artifactLabel(artifact)
                        }
                        .disabled(model.projectId == nil)
                        .accessibilityIdentifier("artifactRow.\(artifact.path)")
                    }
                }
            }
            if model.truncated {
                Section {
                    Text("Only the first 500 files are shown.")
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
            if model.groups.isEmpty, !model.isLoading, model.errorText == nil {
                Section {
                    Text(emptyText)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
        }
        .overlay {
            if model.isLoading && model.groups.isEmpty {
                ProgressView()
            }
        }
        .task { await model.load() }
        .refreshable { await model.load() }
        .filePreviewSheet($previewTarget, source: source)
    }

    private func artifactLabel(_ artifact: GatewayArtifact) -> some View {
        HStack(spacing: 12) {
            Image(systemName: "doc")
                .foregroundStyle(Color.accentColor)
                .frame(width: 24)
            VStack(alignment: .leading, spacing: 2) {
                Text(artifact.path)
                    .font(.body)
                    .lineLimit(2)
                Text(ByteCountFormatter.string(fromByteCount: Int64(artifact.size), countStyle: .file))
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            Spacer(minLength: 0)
        }
        .frame(minHeight: 44)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
    }
}
