import Foundation
import ACPClient

/// The gateway calls the file screens make (FR-86, FR-87). `GatewayClient` conforms; tests pass a fake.
protocol ProjectFileSource: Sendable {
    func listFiles(projectId: String, path: String, cursor: String?) async throws -> GatewayFileListPage
    func readFile(projectId: String, path: String, offset: Int, length: Int, etag: String?) async throws -> GatewayFileChunk
    func listArtifacts(sessionId: String?, runId: String?) async throws -> GatewayArtifactList
}

extension GatewayClient: ProjectFileSource {}

/// Gives the current gateway's file source, or nil when none is connected.
typealias ProjectFileSourceProvider = @MainActor () -> ProjectFileSource?

/// A file the person asked to open: the project it is in and its path inside the project.
struct FileOpenTarget: Identifiable, Equatable {
    let projectId: String
    let path: String

    var id: String { projectId + "/" + path }
    var name: String { (path as NSString).lastPathComponent }
}

/// Words for a refusal of a file call. The gateway's own text is shown when it gave one.
enum FileRefusalText {
    static func text(for error: Error) -> String {
        if let file = error as? GatewayFileError, file == .changed {
            return "This file changed while it was opened. Try again."
        }
        if let gateway = error as? GatewayError {
            switch gateway {
            case .rpc(_, let message) where !message.isEmpty: return message
            case .disconnected: return "Not connected to the gateway."
            default: break
            }
        }
        return "The gateway could not read this. Try again."
    }
}
