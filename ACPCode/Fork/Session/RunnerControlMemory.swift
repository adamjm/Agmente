import Foundation
import ACP
import ACPClient

/// The models and modes that a runner last offered on this device, per server and runner id (goals plan 23.3).
///
/// The new-session sheet shows its Model and Mode menus from this record, so the person can choose before the
/// session exists. The record is the raw `session/new` answer's model and mode parts, read by the same parser as a
/// live answer. It stays on the device and never reaches the gateway.
enum RunnerControlMemory {
    /// Shown in the sheet when this runner has never run on this device.
    static let noRecordText = "Models appear after the first session with this agent."

    /// The runner id a choice is kept under: the one the person named, or the project's own runner when none was
    /// named. Never "" for a project whose runner is known, so two projects never share a record by accident.
    static func key(namedRunner: String?, projectRunner: String?) -> String {
        if let namedRunner, !namedRunner.isEmpty { return namedRunner }
        return projectRunner ?? ""
    }

    /// One model a runner offers, as the sheet shows it.
    struct ModelChoice: Equatable {
        let id: String
        let name: String
    }

    /// What a runner offered: its models and modes, each with its current choice. A model config option (category
    /// or id `model`) wins over the `models` object, so the sheet never shows two model pickers (D-112).
    struct Offer: Equatable {
        var models: ACPSessionModelInfo?
        var modes: ACPModesInfo?
        var modelOption: ACPSessionConfigOption?

        /// The models the sheet lists: the config option's choices when there is one, else the `models` object.
        var modelChoices: [ModelChoice] {
            if let modelOption {
                guard case .select(let options) = modelOption.kind else { return [] }
                return options.map { ModelChoice(id: $0.id, name: $0.name) }
            }
            return (models?.availableModels ?? []).map { ModelChoice(id: $0.id, name: $0.name) }
        }

        var isEmpty: Bool {
            modelChoices.isEmpty && (modes?.availableModes.isEmpty ?? true)
        }
    }

    private static let keys = ["models", "modes", "configOptions"]

    private static func defaultsKey(_ serverId: UUID) -> String {
        "acpcode.runnerControls.v1.\(serverId.uuidString)"
    }

    /// Keeps the models and modes of a `session/new` answer for the runner. An answer with neither stores nothing,
    /// so an older record is not lost to an answer that says nothing.
    static func save(_ answer: ACP.Value?, serverId: UUID, runnerId: String) {
        guard let object = answer?.objectValue else { return }
        var part: [String: ACP.Value] = [:]
        for key in keys {
            if let value = object[key] { part[key] = value }
        }
        guard !part.isEmpty else { return }
        var records = read(serverId: serverId)
        records[runnerId] = .object(part)
        write(records, serverId: serverId)
    }

    /// The offer of a runner on this server, or nil when it has never run here.
    static func offer(serverId: UUID, runnerId: String) -> Offer? {
        guard let stored = read(serverId: serverId)[runnerId]?.objectValue else { return nil }
        let parsed = ACPSessionResponseParser.parseSessionNew(
            result: .object(stored),
            fallbackSessionId: "memory",
            fallbackCwd: nil
        )
        let modelOption = parsed?.configOptions.first { $0.isModelSelector }
        let offer = Offer(models: parsed?.models, modes: parsed?.modes, modelOption: modelOption)
        return offer.isEmpty ? nil : offer
    }

    /// Forgets a deleted server's records.
    static func remove(serverId: UUID) {
        UserDefaults.standard.removeObject(forKey: defaultsKey(serverId))
    }

    private static func read(serverId: UUID) -> [String: ACP.Value] {
        guard let data = UserDefaults.standard.data(forKey: defaultsKey(serverId)),
              let records = try? JSONDecoder().decode([String: ACP.Value].self, from: data) else { return [:] }
        return records
    }

    private static func write(_ records: [String: ACP.Value], serverId: UUID) {
        guard let data = try? JSONEncoder().encode(records) else { return }
        UserDefaults.standard.set(data, forKey: defaultsKey(serverId))
    }
}

/// The model and mode the person picked in the new-session sheet. Nil means "the runner's own choice".
/// `runnerId` is the runner the picks belong to, resolved to a real id, so the record and the menu share a key.
struct RunnerControlChoice: Equatable {
    var model: String?
    var mode: String?
    var runnerId: String?

    var isEmpty: Bool { model == nil && mode == nil }
}

/// What to send after `session/new` succeeds (goals plan 23.3). A choice the new session does not offer is not sent,
/// and a notice says so. Pure, so the rule is tested without a session.
enum RunnerControlPlan {
    struct Calls: Equatable {
        /// How the model is set: through the model config option when the runner has one, else `session/set_model`.
        enum ModelCall: Equatable {
            case model(String)
            case configOption(id: String, value: String)
        }

        var model: ModelCall?
        var mode: String?
        var notices: [String]
    }

    static func calls(_ choice: RunnerControlChoice, offered: RunnerControlMemory.Offer?) -> Calls {
        var calls = Calls(model: nil, mode: nil, notices: [])
        if let model = choice.model {
            let choices = offered?.modelChoices ?? []
            if choices.contains(where: { $0.id == model }) {
                if let option = offered?.modelOption {
                    calls.model = .configOption(id: option.id, value: model)
                } else {
                    calls.model = .model(model)
                }
            } else {
                calls.notices.append("The model \(model) isn't offered for this session, so the default is used.")
            }
        }
        if let mode = choice.mode {
            let modes = offered?.modes?.availableModes ?? []
            if modes.contains(where: { $0.id == mode }) {
                calls.mode = mode
            } else {
                calls.notices.append("The mode \(mode) isn't offered for this session, so the default is used.")
            }
        }
        return calls
    }
}
