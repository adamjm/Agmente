import Foundation
import ACPClient

/// Why a download stopped without a file.
enum FileDownloadError: Error, Equatable {
    /// The file is larger than the 100 MiB the app downloads.
    case tooLarge
    /// The file changed twice while it was read, so it could not be read as one version.
    case changedTwice
}

/// A downloaded file in the protected staging folder.
struct FileDownloadResult: Equatable {
    let url: URL
    let size: Int
}

/// Copies a project file to the phone in chunks (FR-86, D-166). Each chunk asks for the etag of the first one.
/// If the file changes midway the download starts again once; a second change is reported. The bytes go to a
/// protected folder that is excluded from backup. It is emptied at launch, and a file goes when its preview closes.
final class FileDownloader: Sendable {
    let stagingRoot: URL

    init(stagingRoot: URL = FileDownloader.defaultStagingRoot) {
        self.stagingRoot = stagingRoot
    }

    static var defaultStagingRoot: URL {
        FileManager.default.temporaryDirectory.appendingPathComponent("acpcode-files", isDirectory: true)
    }

    /// Downloads `path` from `projectId`. `progress` gets the fraction read so far, from 0 to 1.
    func download(
        projectId: String,
        path: String,
        source: ProjectFileSource,
        progress: @escaping @Sendable (Double) -> Void = { _ in }
    ) async throws -> FileDownloadResult {
        let folder = stagingRoot.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try Self.makeProtectedFolder(folder)
        let fileURL = folder.appendingPathComponent(FileNaming.localName(for: path))
        do {
            var restarted = false
            while true {
                do {
                    let size = try await Self.attempt(
                        projectId: projectId, path: path, source: source, fileURL: fileURL, progress: progress
                    )
                    return FileDownloadResult(url: fileURL, size: size)
                } catch GatewayFileError.changed where !restarted {
                    restarted = true
                    try? FileManager.default.removeItem(at: fileURL)
                    progress(0)
                }
            }
        } catch GatewayFileError.changed {
            try? FileManager.default.removeItem(at: folder)
            throw FileDownloadError.changedTwice
        } catch {
            try? FileManager.default.removeItem(at: folder)
            throw error
        }
    }

    /// One pass over the file. Throws `GatewayFileError.changed` when the etag no longer matches.
    private static func attempt(
        projectId: String,
        path: String,
        source: ProjectFileSource,
        fileURL: URL,
        progress: @escaping @Sendable (Double) -> Void
    ) async throws -> Int {
        guard FileManager.default.createFile(atPath: fileURL.path, contents: nil, attributes: protectedAttributes) else {
            throw GatewayError.invalidResponse("download")
        }
        var local = fileURL
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try? local.setResourceValues(values)

        let handle = try FileHandle(forWritingTo: fileURL)
        defer { try? handle.close() }

        var offset = 0
        var etag: String?
        var total: Int?
        while true {
            try Task.checkCancellation()
            let chunk = try await source.readFile(
                projectId: projectId, path: path, offset: offset, length: GatewayFileRules.chunkBytes, etag: etag
            )
            if let total {
                guard chunk.size == total else { throw GatewayFileError.changed }
            } else {
                guard chunk.size <= GatewayFileRules.maxDownloadBytes else { throw FileDownloadError.tooLarge }
                total = chunk.size
                etag = chunk.etag
            }
            guard chunk.offset == offset else { throw GatewayError.invalidResponse("download") }
            try handle.write(contentsOf: chunk.data)
            offset += chunk.data.count
            if let total {
                progress(total == 0 ? 1 : min(1, Double(offset) / Double(total)))
            }
            if chunk.eof || chunk.data.isEmpty || offset >= chunk.size { break }
        }
        // An early end is not the file: a cut document must not be shown or shared as the whole one.
        guard offset == total else { throw GatewayError.invalidResponse("download") }
        return offset
    }

    /// Removes everything in the staging folder. Called at launch.
    static func emptyStaging(at root: URL = defaultStagingRoot) {
        let items = (try? FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)) ?? []
        for item in items {
            try? FileManager.default.removeItem(at: item)
        }
    }

    /// Removes one download with its own folder. Another preview may still show its own file.
    static func discard(_ file: URL) {
        try? FileManager.default.removeItem(at: file.deletingLastPathComponent())
    }

    private static let launchLock = NSLock()
    nonisolated(unsafe) private static var didClearAtLaunch = false

    /// Empties the staging folder once per process, so a file from an earlier run never stays on the phone.
    static func clearAtLaunchOnce(root: URL = defaultStagingRoot) {
        launchLock.lock()
        let first = !didClearAtLaunch
        didClearAtLaunch = true
        launchLock.unlock()
        if first { emptyStaging(at: root) }
    }

    private static var protectedAttributes: [FileAttributeKey: Any] {
        [.protectionKey: FileProtectionType.complete]
    }

    private static func makeProtectedFolder(_ folder: URL) throws {
        try FileManager.default.createDirectory(
            at: folder, withIntermediateDirectories: true, attributes: protectedAttributes
        )
        var local = folder
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try? local.setResourceValues(values)
    }
}
