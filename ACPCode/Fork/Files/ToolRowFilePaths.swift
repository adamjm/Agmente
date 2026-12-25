import Foundation

/// File names in a tool row's title that open a file in the project (FR-86, D-166). Pure: no view, no gateway.
/// Only a path inside the project folder counts. A URL, a `..` part, a `~` path, a control character or a name
/// with no extension is never a file link. The gateway still decides whether the file may be read.
enum ToolRowFilePaths {
    /// Most file links one row shows.
    static let maxLinks = 3

    private static let separators = CharacterSet.whitespacesAndNewlines
        .union(CharacterSet(charactersIn: "\"'`()[]{}<>,;|"))

    /// Project-relative paths named in `text` that lie inside `projectPath`, in the order they appear, without repeats.
    static func projectPaths(in text: String, projectPath: String) -> [String] {
        let root = normalizedRoot(projectPath)
        var result: [String] = []
        for token in text.components(separatedBy: separators) where !token.isEmpty {
            guard let path = relativePath(from: token, root: root), !result.contains(path) else { continue }
            result.append(path)
            if result.count == maxLinks { break }
        }
        return result
    }

    /// The project folder without a trailing slash. Nil when it is not an absolute path, so absolute names never match.
    static func normalizedRoot(_ projectPath: String) -> String? {
        var root = projectPath
        while root.count > 1, root.hasSuffix("/") { root.removeLast() }
        guard root.hasPrefix("/"), root != "/" else { return nil }
        return root
    }

    /// The project-relative form of one token, or nil when it is not a file inside the project.
    static func relativePath(from token: String, root: String?) -> String? {
        var text = token
        if let range = text.range(of: #":\d+(:\d+)?$"#, options: .regularExpression) {
            text.removeSubrange(range)
        }
        while text.hasSuffix(".") || text.hasSuffix(":") { text.removeLast() }
        guard !text.isEmpty, !text.contains("://") else { return nil }

        if text.hasPrefix("/") {
            guard let root, text.hasPrefix(root + "/") else { return nil }
            text = String(text.dropFirst(root.count + 1))
        }
        if text.hasPrefix("./") { text = String(text.dropFirst(2)) }
        return isSafeRelative(text) ? text : nil
    }

    static func isSafeRelative(_ path: String) -> Bool {
        guard !path.isEmpty, path.utf8.count <= 1024, !path.hasPrefix("/"), !path.hasPrefix("~") else { return false }
        guard !path.contains("\\") else { return false }
        guard !path.unicodeScalars.contains(where: { $0.value < 0x20 || $0.value == 0x7F }) else { return false }
        let parts = path.split(separator: "/", omittingEmptySubsequences: false)
        guard parts.allSatisfy({ !$0.isEmpty && $0 != "." && $0 != ".." }) else { return false }
        guard let last = parts.last, let dot = last.lastIndex(of: "."), dot != last.startIndex else { return false }
        let ext = last[last.index(after: dot)...]
        return (1...8).contains(ext.count) && ext.allSatisfy { $0.isLetter || $0.isNumber }
    }
}

/// One file name a tool row offers to open: its last name part, and its path inside the project.
struct ToolRowFileLink: Equatable {
    let name: String
    let path: String
}

/// The project a session's tool rows belong to: its id, and its folder as the gateway knows it.
struct ToolRowFileContext: Equatable {
    let projectId: String
    let projectPath: String
}
