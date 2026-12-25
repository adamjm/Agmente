import Foundation
import ACPClient

/// One folder of a project, one level at a time (FR-86). Folders come first, then names, both sorted.
@MainActor
final class FileBrowserModel: ObservableObject {
    let projectId: String
    let source: ProjectFileSource
    let path: String

    @Published private(set) var entries: [GatewayFileEntry] = []
    @Published private(set) var isLoading = false
    @Published private(set) var isLoadingMore = false
    @Published private(set) var errorText: String?
    /// The gateway read only part of a very large folder.
    @Published private(set) var truncated = false

    private var nextCursor: String?
    private var generation = 0

    init(projectId: String, path: String = "", source: ProjectFileSource) {
        self.projectId = projectId
        self.path = path
        self.source = source
    }

    var hasMore: Bool { nextCursor != nil }

    /// The name of this folder, or "" for the project root.
    var folderName: String { (path as NSString).lastPathComponent }

    /// The folder's parts from the root, for the breadcrumb.
    var breadcrumb: [String] { path.split(separator: "/").map(String.init) }

    /// Loads the first page, dropping what was shown before.
    func load() async {
        generation += 1
        let current = generation
        isLoading = true
        errorText = nil
        defer { if current == generation { isLoading = false } }
        do {
            let page = try await source.listFiles(projectId: projectId, path: path, cursor: nil)
            guard current == generation else { return }
            entries = Self.sorted(page.entries)
            nextCursor = page.nextCursor
            truncated = page.truncated ?? false
        } catch {
            guard current == generation else { return }
            entries = []
            nextCursor = nil
            errorText = FileRefusalText.text(for: error)
        }
    }

    /// Loads the next page of the same folder, if the gateway has one.
    func loadMore() async {
        guard let cursor = nextCursor, !isLoadingMore else { return }
        let current = generation
        isLoadingMore = true
        defer { isLoadingMore = false }
        do {
            let page = try await source.listFiles(projectId: projectId, path: path, cursor: cursor)
            guard current == generation else { return }
            entries = Self.sorted(entries + page.entries)
            nextCursor = page.nextCursor
            truncated = truncated || (page.truncated ?? false)
        } catch {
            guard current == generation else { return }
            errorText = FileRefusalText.text(for: error)
        }
    }

    /// The path of a folder inside this one.
    func childPath(for entry: GatewayFileEntry) -> String {
        Self.childPath(parent: path, name: entry.name)
    }

    static func childPath(parent: String, name: String) -> String {
        parent.isEmpty ? name : parent + "/" + name
    }

    /// A file the phone can open. A secret entry is listed but never opened.
    static func canOpen(_ entry: GatewayFileEntry) -> Bool {
        entry.kind == .file && !entry.isHidden
    }

    /// Folders first, then names, each sorted in the order people read them.
    static func sorted(_ entries: [GatewayFileEntry]) -> [GatewayFileEntry] {
        entries.sorted { a, b in
            if (a.kind == .dir) != (b.kind == .dir) { return a.kind == .dir }
            return a.name.localizedStandardCompare(b.name) == .orderedAscending
        }
    }
}
