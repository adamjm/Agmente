import Foundation

/// What a file is for the preview, decided by its name only (FR-86, D-166).
enum FilePreviewKind: Equatable {
    /// Shown in the sandboxed HTML preview, never in QuickLook.
    case html
    /// Plain text and code, shown as text up to `FilePreviewKind.maxTextBytes`.
    case text
    /// A saved web page. QuickLook would open it as a page, and the sandboxed preview cannot read it: share only.
    case webArchive
    /// A type QuickLook shows (images, PDFs, office files): QuickLook.
    case other
    /// No known type and not text: no preview. Share still works (plan 27.2, fix 4).
    case unsupported

    /// Text shown inline is at most 1 MiB, the same cap as the HTML preview (D-074).
    static let maxTextBytes = 1024 * 1024

    /// The kind of a downloaded file. QuickLook goes by the local name, which can end differently from the name in
    /// the project ("page.html " loses its space), so a page under either name never reaches it.
    static func kind(projectName: String, localName: String) -> FilePreviewKind {
        let named = kind(forName: projectName)
        return named == .other ? kind(forName: localName) : named
    }

    static func kind(forName name: String) -> FilePreviewKind {
        let ext = (name as NSString).pathExtension.lowercased()
        if htmlExtensions.contains(ext) { return .html }
        if textExtensions.contains(ext) { return .text }
        if archiveExtensions.contains(ext) { return .webArchive }
        return .other
    }

    /// True for a file QuickLook is meant to show, by its name (projectName first, as `kind` does).
    static func isQuickLookType(projectName: String, localName: String) -> Bool {
        quickLookExtensions.contains((projectName as NSString).pathExtension.lowercased())
            || quickLookExtensions.contains((localName as NSString).pathExtension.lowercased())
    }

    /// The preview of a file with no known type: text when its bytes are valid UTF-8 with no NUL byte (a Makefile,
    /// a LICENSE, a .gitignore), else no preview.
    static func fallback(for data: Data) -> (kind: FilePreviewKind, text: String?) {
        guard !data.contains(0), let text = String(data: data, encoding: .utf8) else { return (.unsupported, nil) }
        return (.text, text)
    }

    private static let quickLookExtensions: Set<String> = [
        "png", "jpg", "jpeg", "gif", "webp", "heic", "heif", "bmp", "tif", "tiff", "pdf", "usdz",
        "doc", "docx", "xls", "xlsx", "ppt", "pptx", "numbers", "pages", "key",
    ]
    private static let htmlExtensions: Set<String> = ["html", "htm", "xhtml", "xht", "shtml", "svg"]
    private static let archiveExtensions: Set<String> = ["webarchive", "mht", "mhtml"]
    private static let textExtensions: Set<String> = [
        "txt", "md", "markdown", "csv", "tsv", "json", "yaml", "yml", "toml", "xml", "log", "rtf",
        "swift", "go", "js", "mjs", "ts", "tsx", "jsx", "py", "rb", "rs", "java", "kt", "c", "h", "cc",
        "cpp", "hpp", "m", "mm", "sh", "zsh", "css", "scss", "sql", "ini", "conf", "cfg", "gradle",
    ]
}

/// The local name a download is saved under: the last part of the project path, made safe for a file system.
enum FileNaming {
    static let maxBytes = 120

    static func localName(for path: String) -> String {
        let last = path.split(separator: "/", omittingEmptySubsequences: true).last.map(String.init) ?? ""
        var safe = ""
        for scalar in last.unicodeScalars {
            let v = scalar.value
            let isLetterOrDigit = (v >= 0x30 && v <= 0x39) || (v >= 0x41 && v <= 0x5A) || (v >= 0x61 && v <= 0x7A)
            let allowed = isLetterOrDigit || scalar == "-" || scalar == "_" || scalar == "." || scalar == " "
            safe.unicodeScalars.append(allowed ? scalar : "_")
        }
        while safe.hasPrefix(".") || safe.hasPrefix(" ") { safe.removeFirst() }
        while safe.hasSuffix(" ") { safe.removeLast() }
        guard !safe.isEmpty else { return "file" }
        var capped = ""
        for character in safe {
            if capped.utf8.count + String(character).utf8.count > maxBytes { break }
            capped.append(character)
        }
        return capped.isEmpty ? "file" : capped
    }
}
