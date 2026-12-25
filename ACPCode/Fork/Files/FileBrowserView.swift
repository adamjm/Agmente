import SwiftUI
import ACPClient

/// Browses one folder of a project (FR-86). A folder opens the next level; a file opens the preview.
struct FileBrowserView: View {
    @StateObject private var model: FileBrowserModel
    let source: ProjectFileSource
    let rootTitle: String?
    @State private var previewTarget: FileOpenTarget?

    init(projectId: String, path: String = "", source: ProjectFileSource, rootTitle: String? = nil) {
        self.source = source
        self.rootTitle = rootTitle
        _model = StateObject(wrappedValue: FileBrowserModel(projectId: projectId, path: path, source: source))
    }

    var body: some View {
        List {
            if let errorText = model.errorText {
                Section {
                    Text(errorText)
                        .font(.body)
                        .accessibilityIdentifier("fileBrowserError")
                    Button("Try again") { Task { await model.load() } }
                        .accessibilityIdentifier("fileBrowserRetry")
                }
            }
            Section {
                ForEach(model.entries) { entry in
                    row(for: entry)
                }
                if model.hasMore {
                    Button("Load more") { Task { await model.loadMore() } }
                        .disabled(model.isLoadingMore)
                        .accessibilityIdentifier("fileBrowserLoadMore")
                }
            } footer: {
                if model.truncated {
                    Text("Only the first 20,000 items in this folder are shown.")
                } else if model.entries.isEmpty, !model.isLoading, model.errorText == nil {
                    Text("This folder is empty.")
                }
            }
        }
        .overlay {
            if model.isLoading && model.entries.isEmpty {
                ProgressView()
            }
        }
        .navigationTitle(rootTitle ?? model.folderName)
        .navigationBarTitleDisplayMode(.inline)
        .task { await model.load() }
        .refreshable { await model.load() }
        .filePreviewSheet($previewTarget, source: source)
    }

    @ViewBuilder
    private func row(for entry: GatewayFileEntry) -> some View {
        if entry.kind == .dir {
            NavigationLink {
                FileBrowserView(projectId: model.projectId, path: model.childPath(for: entry), source: source)
            } label: {
                FileRowLabel(entry: entry)
            }
            .accessibilityIdentifier("fileRow.\(entry.name)")
        } else if FileBrowserModel.canOpen(entry) {
            Button {
                previewTarget = FileOpenTarget(projectId: model.projectId, path: model.childPath(for: entry))
            } label: {
                FileRowLabel(entry: entry)
            }
            .accessibilityIdentifier("fileRow.\(entry.name)")
        } else {
            FileRowLabel(entry: entry)
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(entry.name), hidden: may hold secrets")
        }
    }
}

/// One entry's line: name, then size and date, or a lock for a hidden entry.
struct FileRowLabel: View {
    let entry: GatewayFileEntry

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: icon)
                .foregroundStyle(entry.isHidden ? ForkColor.textSecondary : Color.accentColor)
                .frame(width: 24)
            VStack(alignment: .leading, spacing: 2) {
                Text(entry.name)
                    .font(.body)
                    .foregroundStyle(ForkColor.textPrimary)
                    .lineLimit(2)
                if entry.isHidden {
                    Text("Hidden: may hold secrets")
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                } else {
                    Text(detail)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
            Spacer(minLength: 0)
        }
        .frame(minHeight: 44)
        .contentShape(Rectangle())
    }

    private var icon: String {
        if entry.isHidden { return "lock" }
        return entry.kind == .dir ? "folder" : "doc"
    }

    private var detail: String {
        var parts: [String] = []
        if entry.kind == .file, let size = entry.size {
            parts.append(ByteCountFormatter.string(fromByteCount: Int64(size), countStyle: .file))
        }
        if let date = entry.modifiedDate {
            parts.append(date.formatted(date: .abbreviated, time: .shortened))
        }
        return parts.joined(separator: ", ")
    }
}

/// The project's Files screen, shown as a sheet from the project screen and the session menu.
struct FileBrowserSheet: View {
    let projectId: String
    let title: String
    let source: ProjectFileSource

    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            FileBrowserView(projectId: projectId, source: source, rootTitle: title)
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { dismiss() }
                            .accessibilityIdentifier("fileBrowserDone")
                    }
                }
        }
    }
}
