import Foundation
import ACP

public enum ACPConnectedProtocol: String, Equatable, Sendable {
    case acp
    case codexAppServer
}

public struct ACPAuthMethod: Equatable, Sendable {
    public let id: String
    public let name: String
    public let description: String?

    public init(id: String, name: String, description: String?) {
        self.id = id
        self.name = name
        self.description = description
    }
}

/// What the ACP Code gateway says about itself in `initialize` (`_meta["acpcode/gateway"]`, D-026).
/// A server that is not the gateway has none.
public struct GatewayInfo: Equatable, Sendable {
    public let version: String
    public let extensions: [String]
    /// The agents the gateway can run. Empty when the gateway does not list any (an older gateway).
    public let runners: [GatewayRunner]
    /// The runner a new project gets when none is chosen. Nil when the gateway does not say.
    public let defaultRunner: String?
    /// Whether Productivity is turned on at the gateway (`_meta["acpcode/gateway"].productivity`, D-138).
    public let productivityState: GatewayProductivityState

    /// `productivityState` is the field's value (`"on"` or `"off"`, else nil). The `productivity` extension
    /// alone means on, and it wins over a field that says off.
    public init(
        version: String,
        extensions: [String],
        runners: [GatewayRunner] = [],
        defaultRunner: String? = nil,
        productivityState: GatewayProductivityState? = nil
    ) {
        self.version = version
        self.extensions = extensions
        self.runners = runners
        self.defaultRunner = defaultRunner
        self.productivityState = GatewayProductivityState.resolve(field: productivityState, extensions: extensions)
    }

    public func supports(_ name: String) -> Bool { extensions.contains(name) }
}

/// Whether the gateway's Productivity is on, off, or not known because the gateway is older (28.3).
public enum GatewayProductivityState: String, Equatable, Sendable {
    case on
    case off
    case unknown

    /// The value of the `productivity` field: only `"on"` and `"off"` count; anything else is nil.
    public static func field(_ raw: String?) -> GatewayProductivityState? {
        guard let raw, raw == "on" || raw == "off" else { return nil }
        return GatewayProductivityState(rawValue: raw)
    }

    /// The extension wins: a gateway that lists `productivity` is on, whatever its field says. Without it, the
    /// field decides; with neither, the state is unknown.
    public static func resolve(field: GatewayProductivityState?, extensions: [String]) -> GatewayProductivityState {
        if extensions.contains("productivity") { return .on }
        return field ?? .unknown
    }
}

public struct ACPInitializeResult: Equatable, Sendable {
    public let connectedProtocol: ACPConnectedProtocol?
    public let agentInfo: AgentProfile?
    public let authMethods: [ACPAuthMethod]
    public let currentModeId: String?
    public let userAgent: String?
    public let promptCapabilitiesDeclared: Bool
    public let gateway: GatewayInfo?
}

public enum ACPInitializeParser {
    public static func parse(result: ACP.Value?) -> ACPInitializeResult? {
        guard let resultObject = result?.objectValue else { return nil }
        return parse(result: resultObject)
    }

    public static func parse(result: [String: ACP.Value]) -> ACPInitializeResult {
        let hasAcpMarkers = result["protocolVersion"] != nil
            || result["agentCapabilities"] != nil
            || result["agentInfo"] != nil
            || result["agent"] != nil

        let userAgent = result["userAgent"]?.stringValue
        let connectedProtocol: ACPConnectedProtocol? = hasAcpMarkers ? .acp : (userAgent != nil ? .codexAppServer : nil)

        let authMethods: [ACPAuthMethod]
        if case let .array(items)? = result["authMethods"] {
            authMethods = items.compactMap { item in
                guard let obj = item.objectValue,
                      let id = obj["id"]?.stringValue,
                      let name = obj["name"]?.stringValue else {
                    return nil
                }
                let description = obj["description"]?.stringValue
                return ACPAuthMethod(id: id, name: name, description: description)
            }
        } else {
            authMethods = []
        }

        let currentModeId = result["modes"]?.objectValue?["currentModeId"]?.stringValue

        let capabilitiesObj = result["agentCapabilities"]?.objectValue
            ?? result["capabilities"]?.objectValue
        let promptCapabilitiesDeclared = capabilitiesObj?["promptCapabilities"]?.objectValue != nil

        let agentInfo: AgentProfile?
        switch connectedProtocol {
        case .codexAppServer:
            if let userAgent {
                agentInfo = makeCodexAgentInfo(userAgent: userAgent)
            } else {
                agentInfo = nil
            }
        case .acp:
            agentInfo = AgentProfile.parse(from: result)
        case .none:
            agentInfo = nil
        }

        var gateway: GatewayInfo?
        if let meta = result["_meta"]?.objectValue?["acpcode/gateway"]?.objectValue,
           let version = meta["version"]?.stringValue {
            let names = meta["extensions"]?.arrayValue?.compactMap { $0.stringValue } ?? []
            // An item without an id or a name is skipped, as the auth methods are.
            let runners: [GatewayRunner] = meta["runners"]?.arrayValue?.compactMap { item in
                guard let runner = try? item.decoded(as: GatewayRunner.self), !runner.id.isEmpty else { return nil }
                return runner
            } ?? []
            let defaultRunner = meta["defaultRunner"]?.stringValue.flatMap { $0.isEmpty ? nil : $0 }
            let productivity = GatewayProductivityState.field(meta["productivity"]?.stringValue)
            gateway = GatewayInfo(version: version, extensions: names, runners: runners, defaultRunner: defaultRunner,
                                  productivityState: productivity)
        }

        return ACPInitializeResult(
            connectedProtocol: connectedProtocol,
            agentInfo: agentInfo,
            authMethods: authMethods,
            currentModeId: currentModeId,
            userAgent: userAgent,
            promptCapabilitiesDeclared: promptCapabilitiesDeclared,
            gateway: gateway
        )
    }

    private static func makeCodexAgentInfo(userAgent: String) -> AgentProfile {
        var capabilities = AgentCapabilityState()
        capabilities.loadSession = false
        capabilities.resumeSession = false
        capabilities.listSessions = true
        capabilities.sessionListRequiresCwd = false
        capabilities.promptCapabilities = PromptCapabilityState()

        // Extract version from userAgent string (e.g., "codex/1.0.0" -> "1.0.0")
        let version = parseCodexVersion(from: userAgent)

        return AgentProfile(
            id: nil,
            name: "codex-app-server",
            title: "Codex app-server",
            version: version,
            description: userAgent,
            modes: [],
            capabilities: capabilities,
            verifications: []
        )
    }
    
    private static func parseCodexVersion(from userAgent: String) -> String? {
        // Expected format: "codex/1.0.0" or similar
        let components = userAgent.split(separator: "/")
        guard components.count == 2 else { return nil }
        let versionString = String(components[1])
        return versionString.isEmpty ? nil : versionString
    }
}