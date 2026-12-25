import Foundation
import ACPClient
@testable import ACPClient
@testable import ACPCode

/// A builder service that answers from fields the test sets. It records each import it was asked for.
final class FakeBuilderService: BuilderService, @unchecked Sendable {
    var folders: [GatewayAgentFolder] = []
    var check: GatewayAgentCheck?
    var prepared: GatewayAgentPrepared?
    var checkError: Error?
    var importError: Error?
    var importResult = GatewayAgentImported(slug: "mail", routineId: "r1", version: 1, hash: "h")
    private(set) var imports: [(slug: String, hash: String, signed: Bool)] = []
    private(set) var prepares: [(goal: String, name: String?, routineId: String?)] = []

    func list() async throws -> [GatewayAgentFolder] { folders }

    /// When not empty, the n-th check answers with the n-th entry after its delay (the last entry repeats).
    var checkSequence: [(check: GatewayAgentCheck, delay: UInt64)] = []
    private(set) var checkCalls = 0

    func check(slug: String) async throws -> GatewayAgentCheck {
        if !checkSequence.isEmpty {
            let entry = checkSequence[min(checkCalls, checkSequence.count - 1)]
            checkCalls += 1
            if entry.delay > 0 { try await Task.sleep(nanoseconds: entry.delay) }
            return entry.check
        }
        if let checkError { throw checkError }
        guard let check else { throw GatewayBuilderError.invalidResponse("check") }
        return check
    }

    func prepare(goal: String, name: String?, routineId: String?) async throws -> GatewayAgentPrepared {
        prepares.append((goal, name, routineId))
        guard let prepared else { throw GatewayBuilderError.invalidResponse("prepare") }
        return prepared
    }

    func importAgent(slug: String, hash: String, signature: GatewayDeviceApproval?) async throws -> GatewayAgentImported {
        imports.append((slug, hash, signature != nil))
        if let importError { throw importError }
        return importResult
    }
}

/// A gate that answers as the test says and counts its questions.
final class FakeGate: ProductivityGate, @unchecked Sendable {
    var answer: Bool
    private(set) var asked = 0
    init(answer: Bool = true) { self.answer = answer }
    func confirm(reason: String) async -> Bool {
        asked += 1
        return answer
    }
}

/// A device signer that returns a fixed signature, or throws.
final class FakeSigner: DeviceSigning, @unchecked Sendable {
    var fail = false
    var delay: UInt64 = 0
    private(set) var signed: [(action: String, hash: String)] = []
    func sign(action: String, contentSHA256: String) async throws -> GatewayDeviceApproval {
        if delay > 0 { try await Task.sleep(nanoseconds: delay) }
        if fail { throw DeviceSigningError.notSetUp }
        signed.append((action, contentSHA256))
        return GatewayDeviceApproval(nonce: "n-\(action)", expires: 1_000, sig: "AAAA-\(contentSHA256.prefix(4))")
    }
}

func makeCheck(
    hash: String = String(repeating: "b", count: 64),
    problems: [String] = [],
    files: [GatewayAgentFile]? = nil,
    tools: [GatewayAgentTool] = []
) -> GatewayAgentCheck {
    let defaultFiles = [
        GatewayAgentFile(path: "agent.json", bytes: 2, content: "{}", binary: false, sha256: nil),
        GatewayAgentFile(path: "agent.md", bytes: 5, content: "Hello", binary: false, sha256: nil),
    ]
    return GatewayAgentCheck(
        slug: "mail", hash: hash, name: "Mail helper", description: "Reads mail",
        schedule: nil, servers: [GatewayAgentServer(name: "mail", id: "0123", found: true, isTool: false)],
        files: files ?? defaultFiles, tools: tools, problems: problems, changes: nil
    )
}

let sampleTool = GatewayAgentTool(name: "digest", command: "node", entry: "server.mjs", allowedDomains: ["api.example.com"])
