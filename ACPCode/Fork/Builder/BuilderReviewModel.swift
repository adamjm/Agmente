import Foundation
import ACPClient

/// Review and import of one agent folder (plan 25.2, D-165). Import is enabled only when the gateway answered
/// the check, there are no problems, and every tool file has been shown. The hash the person reviewed is the one
/// sent; a changed folder reloads the review and says so.
@MainActor
final class BuilderReviewModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        case loaded
        case importing
        case imported(version: Int, routineId: String)
        case failed(String)
    }

    @Published private(set) var phase: Phase = .loading
    @Published private(set) var check: GatewayAgentCheck?
    /// A line for the person after an action that did not import (for example "The folder changed").
    @Published private(set) var notice: String?
    /// Paths of files the person has been shown in full (tool files must all be shown before import).
    @Published private(set) var shown: Set<String> = []
    /// The tools the last import brought in. Their rules are set on the rules screen (Off until then).
    @Published private(set) var importedTools: [GatewayImportedTool] = []
    /// True while the person approves an import. A second tap must not start a second one.
    @Published private(set) var isApproving = false

    let slug: String
    private let service: BuilderService
    private let gate: ProductivityGate
    private let signer: DeviceSigning?
    /// Whether this iPhone has a key for the server. Without one, a tool import links to the approval screen.
    /// Read each time, so the link goes away after the person sets the key up.
    private let deviceReady: () -> Bool
    /// Counts the loads started. Only the newest load may set the check, so a late answer never replaces a newer one.
    private var loadGeneration = 0

    init(slug: String, service: BuilderService, gate: ProductivityGate, signer: DeviceSigning?, deviceReady: @escaping () -> Bool = { true }) {
        self.slug = slug
        self.service = service
        self.gate = gate
        self.signer = signer
        self.deviceReady = deviceReady
    }

    /// True when a tool import is blocked until this iPhone has a key.
    var needsDeviceKey: Bool { check?.needsSignature == true && !deviceReady() }

    /// Files that belong to a tool. They are under `tools/` in the agent folder.
    static func isToolFile(_ path: String) -> Bool {
        path.hasPrefix("tools/")
    }

    var toolFilePaths: [String] {
        (check?.files ?? []).map(\.path).filter(Self.isToolFile)
    }

    var allToolFilesShown: Bool {
        toolFilePaths.allSatisfy { shown.contains($0) }
    }

    /// True when Import may be pressed. The gateway must have answered (`check` is set).
    var canImport: Bool {
        guard !isApproving, let check, check.problems.isEmpty, allToolFilesShown else { return false }
        return phase == .loaded
    }

    /// Names the first tool file not yet shown, for the hint under the button. Nil when all are shown.
    var pendingToolFileHint: String? {
        guard let next = toolFilePaths.first(where: { !shown.contains($0) }) else { return nil }
        return "Show \(next) before you import"
    }

    /// The review screen came on screen, also when the person comes back from another one. An imported agent stays
    /// as it is: the rules of its tools are still to be set.
    func appear() async {
        if case .imported = phase { return }
        await load()
    }

    func load() async {
        loadGeneration += 1
        let generation = loadGeneration
        phase = .loading
        do {
            let fresh = try await service.check(slug: slug)
            guard generation == loadGeneration else { return }
            if fresh.hash != check?.hash { shown = [] }
            check = fresh
            phase = .loaded
        } catch {
            guard generation == loadGeneration else { return }
            check = nil
            phase = .failed(BuilderErrorText.message(for: error))
        }
    }

    /// Called when a file is on screen. Tool files must all be recorded before import.
    func markShown(_ path: String) {
        shown.insert(path)
    }

    func importAgent() async {
        guard canImport, let reviewed = check else { return }
        isApproving = true
        defer { isApproving = false }
        notice = nil
        // Everything sent below is the reviewed folder. A load that finishes later cannot change `reviewed`.
        var signature: GatewayDeviceApproval?
        if reviewed.needsSignature {
            guard let signer else {
                notice = BuilderSigningText.notSetUp
                return
            }
            do {
                signature = try await signer.sign(action: BuilderSignedAction.agentImport, contentSHA256: reviewed.hash)
            } catch {
                notice = BuilderErrorText.message(for: error)
                return
            }
            // The folder may have been reloaded while the device signed. Then the reviewed hash is no longer the shown one.
            guard check?.hash == reviewed.hash else {
                notice = "The folder changed since you read it. Review the new version before you import."
                return
            }
        } else {
            guard await gate.confirm(reason: "Import the agent \"\(reviewed.name)\" as a new version") else {
                notice = "Face ID didn't confirm. Nothing was imported."
                return
            }
        }
        phase = .importing
        do {
            let done = try await service.importAgent(slug: slug, hash: reviewed.hash, signature: signature)
            importedTools = done.tools
            phase = .imported(version: done.version, routineId: done.routineId)
        } catch let error as GatewayBuilderError where error.reason == "changed" {
            shown = []
            await load()
            if case .loaded = phase {
                notice = "The folder changed since you read it. Review the new version before you import."
            }
        } catch {
            notice = BuilderErrorText.message(for: error)
            phase = .loaded
        }
    }
}
