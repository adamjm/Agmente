import Foundation
import ACPClient

/// The builder's gateway calls, as the models need them. `GatewayBuilderService` is the real one; tests pass a fake.
protocol BuilderService: Sendable {
    func list() async throws -> [GatewayAgentFolder]
    func check(slug: String) async throws -> GatewayAgentCheck
    func prepare(goal: String, name: String?, routineId: String?) async throws -> GatewayAgentPrepared
    func importAgent(slug: String, hash: String, signature: GatewayDeviceApproval?) async throws -> GatewayAgentImported
}

struct GatewayBuilderService: BuilderService {
    let client: GatewayClient

    func list() async throws -> [GatewayAgentFolder] { try await client.builderList() }
    func check(slug: String) async throws -> GatewayAgentCheck { try await client.builderCheck(slug: slug) }
    func prepare(goal: String, name: String?, routineId: String?) async throws -> GatewayAgentPrepared {
        try await client.builderPrepare(goal: goal, name: name, routineId: routineId)
    }
    func importAgent(slug: String, hash: String, signature: GatewayDeviceApproval?) async throws -> GatewayAgentImported {
        try await client.builderImport(slug: slug, hash: hash, signature: signature)
    }
}

/// The text shown for a builder failure. A refusal names its reason in plain words where the app knows it.
enum BuilderErrorText {
    static func message(for error: Error) -> String {
        if let error = error as? GatewayBuilderError {
            switch error.reason {
            case "signature_required", "signature_invalid", "signature_expired", "nonce_reused", "not_enrolled":
                return "This change was not approved on \(DeviceWords.here). Try again."
            case "invalid": return "The agent does not pass its check yet. Fix the problems first."
            case "changed": return "The folder changed since you read it."
            default: break
            }
            return error.message
        }
        if let signing = error as? DeviceSigningError, signing == .notSetUp {
            return BuilderSigningText.notSetUp
        }
        if let key = error as? DeviceKeyError, key == .signFailed {
            return "Not approved. Nothing was changed."
        }
        return "Something went wrong. Try again."
    }
}
