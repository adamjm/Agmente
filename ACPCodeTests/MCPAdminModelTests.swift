import XCTest
import CryptoKit
import ACP
import ACPClient
@testable import ACPCode

// The phone's MCP admin screens (D-163, FR-94 to FR-96): the form rules, the summary before Face ID, the signed
// save, the secrets cleared after a save, and the log rule that keeps entry text out of the Server Logs.

private final class AdminGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private final class MemoryKeys: DeviceKeyStore {
    var keys: [UUID: SoftwareDeviceKey] = [:]
    func key(serverId: UUID) throws -> DeviceSigningKey? { keys[serverId] }
    func makeKey(serverId: UUID) throws -> DeviceSigningKey {
        let key = SoftwareDeviceKey()
        keys[serverId] = key
        return key
    }
    func deleteKey(serverId: UUID) throws { keys[serverId] = nil }
    func moveKey(from source: UUID, to target: UUID) throws {
        guard let key = keys[source] else { throw DeviceKeyError.corrupt }
        keys[target] = key
        keys[source] = nil
    }
}

@MainActor
final class MCPAdminModelTests: XCTestCase {
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private let serverUUID = UUID()
    private let storedID = "aa11bb22cc33dd44ee55ff6677889900"
    private let secretValue = "made-up-secret-value-42"

    private func suite(_ name: String) -> UserDefaults {
        let defaults = UserDefaults(suiteName: "MCPAdminModelTests.\(name)")!
        defaults.removePersistentDomain(forName: "MCPAdminModelTests.\(name)")
        return defaults
    }

    private func existingHTTP() -> GatewayMCPServer {
        GatewayMCPServer(id: storedID, name: "Docs", transport: "http", url: "https://mcp.example.com/v1",
                         defaultEnabled: true, sandbox: "srt", headerNames: ["Authorization"], source: "owner")
    }

    private func model(gateway: AdminGateway = AdminGateway(), keys: MemoryKeys = MemoryKeys(),
                       defaults: UserDefaults? = nil) -> GatewayMCPAdminModel {
        GatewayMCPAdminModel(serverId: serverUUID, clientProvider: { GatewayClient(gateway) }, keys: keys,
                             defaults: defaults ?? suite(UUID().uuidString), now: { Date(timeIntervalSince1970: 1_800_000_000) },
                             randomBytes: { Array(0..<16).map { UInt8($0) } })
    }

    // MARK: agent tools

    private func agentProgram() -> GatewayMCPServer {
        GatewayMCPServer(id: storedID, name: "Mail reader", transport: "stdio", url: nil, defaultEnabled: true,
                         sandbox: "srt", headerNames: [], envNames: ["MAIL_USER"], source: "agent:morning-mail")
    }

    func testAnAgentToolRefusalNamesTheProjectToChangeItIn() {
        let error = GatewayMCPAdminError.refused(code: -32001, message: "", reason: "agent_tool")
        XCTAssertEqual(error.sentence,
                       "This tool came with an agent. Change it in the Agents project and import it again.")
    }

    func testAnAgentProgramIsNotEditedOnThePhone() {
        XCTAssertTrue(MCPAdminRules.keepsStoredProgram(agentProgram()))
        XCTAssertFalse(MCPAdminRules.keepsStoredProgram(existingHTTP()))
        var owned = agentProgram()
        owned = GatewayMCPServer(id: owned.id, name: owned.name, transport: "stdio", url: nil, defaultEnabled: true,
                                 sandbox: "srt", headerNames: [], envNames: [], source: "owner")
        XCTAssertFalse(MCPAdminRules.keepsStoredProgram(owned))
    }

    func testANameOnlyEditOfAnAgentToolNeedsNoProgramAndSendsNone() {
        let draft = GatewayMCPEntryDraft(id: storedID, name: "Mail reader (new name)", transport: "stdio", url: nil,
                                         command: nil, args: nil, headers: [], env: [], defaultEnabled: false,
                                         allowedDomains: ["mail.example.com"], signInHelp: nil)
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: agentProgram()), [])
        let bad = GatewayMCPEntryDraft(id: storedID, name: "Mail reader", transport: "stdio", url: nil,
                                       command: nil, args: nil, headers: [], env: [], defaultEnabled: true,
                                       allowedDomains: ["Not A Host"], signInHelp: nil)
        XCTAssertFalse(MCPAdminRules.problems(for: bad, original: agentProgram()).isEmpty)
    }

    func testTheEditorDraftOfAnAgentToolCarriesNoProgram() {
        let editor = MCPServerEditorModel(original: agentProgram(), admin: model(), prefill: nil)
        XCTAssertTrue(editor.keepsProgram)
        editor.name = "Renamed"
        editor.hostsText = "mail.example.com"
        let draft = editor.draft()
        XCTAssertNil(draft.command)
        XCTAssertNil(draft.args)
        XCTAssertEqual(draft.env, [])
        XCTAssertEqual(draft.name, "Renamed")
        XCTAssertEqual(draft.allowedDomains, ["mail.example.com"])
    }

    // MARK: rules

    func testNewWebServerNeedsItsHeaderValues() {
        var draft = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/v1",
                                         headers: [GatewayMCPPair(name: "Authorization", value: nil)])
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: nil), ["Add a value for Authorization."])
        draft.headers = [GatewayMCPPair(name: "Authorization", value: "made-up")]
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: nil), [])
    }

    func testChangedAddressMakesEveryHeaderValueAgain() {
        var draft = GatewayMCPEntryDraft(id: storedID, name: "Docs", transport: "http", url: "https://other.example.com/v1",
                                         headers: [GatewayMCPPair(name: "Authorization", value: nil)])
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: existingHTTP()),
                       ["Type the value of Authorization again. The address changed."])
        draft.url = "https://mcp.example.com/v1"
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: existingHTTP()), [], "an unchanged address keeps the stored value")
    }

    func testAddressRules() {
        XCTAssertFalse(MCPAdminRules.urlProblems("http://mcp.example.com").isEmpty, "plain http to a remote host")
        XCTAssertEqual(MCPAdminRules.urlProblems("http://localhost:8080/x"), [], "loopback http is allowed (D-019)")
        XCTAssertFalse(MCPAdminRules.urlProblems("https://u:p@mcp.example.com").isEmpty, "a password is refused")
        XCTAssertFalse(MCPAdminRules.urlProblems("https://mcp.example.com/x?token=1").isEmpty, "a query is refused")
        XCTAssertFalse(MCPAdminRules.urlProblems("not a url").isEmpty)
    }

    func testProgramNeedsItsCommandAndValidHosts() {
        let program = GatewayMCPEntryDraft(name: "Mail", transport: "stdio", command: "/usr/bin/mailtool", args: [],
                                           env: [], allowedDomains: ["mail.example.com", "Bad Host"])
        let problems = MCPAdminRules.problems(for: program, original: nil)
        XCTAssertEqual(problems.count, 1)
        XCTAssertTrue(problems[0].contains("Bad Host"))
        XCTAssertEqual(MCPAdminRules.problems(for: GatewayMCPEntryDraft(name: "Mail", transport: "stdio", command: "", args: []), original: nil),
                       ["Type the program's path or command."])
    }

    func testUntouchedVariablesOfAProgramAreKeptAsStored() {
        let original = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt", envNames: ["TOKEN"])
        let draft = GatewayMCPEntryDraft(id: storedID, name: "Mail", transport: "stdio", command: "/usr/bin/mailtool", args: nil,
                                         env: [GatewayMCPPair(name: "TOKEN", value: nil)])
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: original), [], "the gateway keeps an unchanged program's variables")
    }

    func testChangedHostsAskForEverySecretAgain() {
        let original = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt",
                                        envNames: ["TOKEN"], argCount: 1, allowedDomains: ["mail.example.com"])
        let draft = GatewayMCPEntryDraft(id: storedID, name: "Mail", transport: "stdio", command: "/usr/bin/mailtool", args: nil,
                                         env: [GatewayMCPPair(name: "TOKEN", value: nil)], allowedDomains: ["other.example.com"])
        XCTAssertEqual(MCPAdminRules.problems(for: draft, original: original), [
            "Type the arguments again. The allowed hosts changed.",
            "Type the value of TOKEN again. The allowed hosts changed.",
        ])
    }

    func testOnlyTheNameChangedSendsNoSecrets() throws {
        let stored = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt",
                                      envNames: ["TOKEN"], argCount: 2, allowedDomains: ["mail.example.com"])
        let editor = MCPServerEditorModel(original: stored, admin: model())
        editor.name = "Mail (work)"
        editor.command = "/usr/bin/mailtool"
        editor.hostsText = "mail.example.com"
        editor.defaultEnabled = false
        XCTAssertTrue(editor.check(), "a name and an on-by-default change need no secrets")
        let text = editor.draft().entryText()
        XCTAssertFalse(text.contains("\"args\""), "untouched arguments are left out")
        XCTAssertFalse(text.contains("\"env\""), "untouched variables are left out")
        XCTAssertTrue(text.contains("\"name\":\"Mail (work)\""))
        XCTAssertTrue(editor.summary().contains("Arguments: kept as stored"))
        XCTAssertTrue(editor.summary().contains("Variables: kept as stored"))
    }

    func testAChangedVariableSendsTheListWithTheNewValue() throws {
        let stored = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt", envNames: ["TOKEN"],
                                      allowedDomains: [])
        let editor = MCPServerEditorModel(original: stored, admin: model())
        editor.command = "/usr/bin/mailtool"
        editor.env[0].value = secretValue
        let text = editor.draft().entryText()
        XCTAssertTrue(text.contains("\"env\":[{\"name\":\"TOKEN\",\"value\":\"\(secretValue)\"}]"))
    }

    func testACancelledFaceIDKeepsWhatWasTyped() async {
        let stored = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt", envNames: ["TOKEN"])
        let editor = MCPServerEditorModel(original: stored, admin: model())
        editor.command = "/usr/bin/mailtool"
        editor.env[0].value = secretValue
        do {
            _ = try await editor.confirmSave()
            XCTFail("the save should be refused without a device key")
        } catch {
            XCTAssertEqual(editor.env[0].value, secretValue, "a refused save keeps the typed value")
        }
    }

    // MARK: summary

    func testSummaryNamesSecretsButNeverShowsThem() {
        let draft = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/v1",
                                         headers: [GatewayMCPPair(name: "Authorization", value: secretValue)])
        let text = MCPAdminRules.summary(for: draft, original: nil).joined(separator: "\n")
        XCTAssertTrue(text.contains("Address: https://mcp.example.com/v1"))
        XCTAssertTrue(text.contains("Authorization (new value)"))
        XCTAssertFalse(text.contains(secretValue), "a value is never shown")
    }

    // MARK: editor

    func testEditorKeepsStoredValuesUnlessTyped() {
        let admin = model()
        let editor = MCPServerEditorModel(original: existingHTTP(), admin: admin)
        XCTAssertEqual(editor.draft().headers, [GatewayMCPPair(name: "Authorization", value: nil)])
        editor.headers[0].value = secretValue
        XCTAssertEqual(editor.draft().headers, [GatewayMCPPair(name: "Authorization", value: secretValue)])
    }

    func testEditingKeepsTheSignInHelpAndNeverDropsArguments() {
        let stored = GatewayMCPServer(id: storedID, name: "Mail", transport: "stdio", sandbox: "srt", argCount: 2, signInHelp: "Open Mail once.")
        let editor = MCPServerEditorModel(original: stored, admin: model())
        editor.command = "/usr/bin/mailtool"
        XCTAssertEqual(editor.draft().signInHelp, "Open Mail once.")
        XCTAssertNil(editor.draft().args)
        XCTAssertTrue(editor.check(), "untouched arguments are kept as stored")
        XCTAssertTrue(editor.summary().contains("Arguments: kept as stored"))
        editor.argumentsText = "--box\nmy mail"
        XCTAssertTrue(editor.check())
        XCTAssertTrue(editor.summary().contains("Argument 2: my mail"), "each argument is its own line")
    }

    func testAWebServerSendsAndShowsNoHosts() {
        let editor = MCPServerEditorModel(original: existingHTTP(), admin: model())
        editor.hostsText = "other.example.com"
        XCTAssertEqual(editor.draft().allowedDomains, [])
        XCTAssertFalse(editor.summary().joined().contains("hosts"), "the gateway keeps no hosts for a web address")
    }

    func testACancelledFaceIDSaysNothingWasChanged() {
        XCTAssertEqual(GatewayMCPAdminError.sentence(for: DeviceKeyError.signFailed), "Not approved. Nothing was changed.")
    }

    func testAnEnrolledKeyWithoutTheGatewayIdCannotSign() async throws {
        let gateway = AdminGateway()
        let keys = MemoryKeys()
        let defaults = suite("nopins")
        let key = try keys.makeKey(serverId: serverUUID)
        gateway.results["_acpcode/device/key"] = .object([
            "enrolled": .bool(true), "device": .string("phone"),
            "fingerprint": .string(DeviceKeyFormat.fingerprint(spki: key.publicKeyDER)),
        ])
        let admin = model(gateway: gateway, keys: keys, defaults: defaults)
        await admin.refreshApproval()
        guard case .enrolled = admin.approval else { return XCTFail("\(admin.approval)") }
        XCTAssertFalse(admin.canSign)
        DeviceApprovalPins(gatewayID: gatewayID, deviceID: "phone").save(serverId: serverUUID, defaults: defaults)
        XCTAssertTrue(admin.canSign)
    }

    func testEditorClearsEveryValueAfterClear() {
        let editor = MCPServerEditorModel(original: nil, admin: model())
        editor.name = "Docs"
        editor.url = "https://mcp.example.com/v1"
        editor.headers = [MCPEditablePair(name: "Authorization", value: secretValue, stored: false)]
        editor.clearSecrets()
        XCTAssertEqual(editor.headers.map(\.value), [""])
        XCTAssertEqual(editor.headers.map(\.name), ["Authorization"], "names stay")
    }

    func testMovedPhoneEntryCarriesNamesOnly() {
        let entry = MCPServerEntry(id: UUID(), name: "Docs", transport: .http, isEnabled: true, url: "https://mcp.example.com/v1",
                                   headerNames: ["Authorization"], command: nil, args: [], envNames: [], alwaysAllow: [], stdioAcknowledged: false)
        let draft = GatewayMCPPhoneMove.draft(from: entry)
        XCTAssertEqual(draft.headers, [GatewayMCPPair(name: "Authorization", value: nil)])
        XCTAssertEqual(draft.url, "https://mcp.example.com/v1")
    }

    func testAPhoneEntryTheGatewayAlreadyHasIsACopy() {
        func entry(_ url: String?, _ transport: MCPServerEntry.Transport = .http) -> MCPServerEntry {
            MCPServerEntry(id: UUID(), name: "wxo docs", transport: transport, isEnabled: true, url: url, headerNames: [],
                           command: transport == .stdio ? "docs" : nil, args: [], envNames: [], alwaysAllow: [], stdioAcknowledged: true)
        }
        let servers = [
            GatewayMCPServer(id: "a", name: "Docs", transport: "http", url: "https://docs.example.com/mcp"),
            GatewayMCPServer(id: "b", name: "wxo docs", transport: "stdio"),
        ]
        // The address decides, not the name.
        XCTAssertTrue(GatewayMCPPhoneMove.isOnGateway(entry("https://Docs.Example.com/mcp/"), servers: servers))
        XCTAssertFalse(GatewayMCPPhoneMove.isOnGateway(entry("https://docs.example.com/other"), servers: servers))
        XCTAssertFalse(GatewayMCPPhoneMove.isOnGateway(entry("https://docs.example.com/MCP"), servers: servers), "a path keeps its case")
        XCTAssertFalse(GatewayMCPPhoneMove.isOnGateway(entry(nil), servers: servers))
        // The gateway does not show a program's command, so a program is never called a copy.
        XCTAssertFalse(GatewayMCPPhoneMove.isOnGateway(entry(nil, .stdio), servers: servers))
        XCTAssertFalse(GatewayMCPPhoneMove.isOnGateway(entry("https://docs.example.com/mcp"), servers: []))
    }

    // MARK: saving

    func testSaveWithoutAnEnrolledKeyTellsThePersonWhy() async {
        let gateway = AdminGateway()
        let admin = model(gateway: gateway)
        let draft = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/v1",
                                         headers: [GatewayMCPPair(name: "Authorization", value: secretValue)])
        do {
            _ = try await admin.save(draft)
            XCTFail("a change with no device key must not be sent")
        } catch {
            XCTAssertEqual(GatewayMCPAdminError.sentence(for: error), GatewayMCPAdminCopy.notEnrolled)
        }
        XCTAssertTrue(gateway.calls.isEmpty, "nothing is sent")
    }

    func testSaveSignsTheExactEntryAndClearsNothingItDoesNotOwn() async throws {
        let gateway = AdminGateway()
        gateway.results["_acpcode/mcp/servers/put"] = .object(["id": .string(storedID)])
        gateway.results["_acpcode/mcp/servers/list"] = .object(["servers": .array([])])
        let keys = MemoryKeys()
        let defaults = suite("save")
        let admin = model(gateway: gateway, keys: keys, defaults: defaults)
        DeviceApprovalPins(gatewayID: gatewayID, deviceID: "phone").save(serverId: serverUUID, defaults: defaults)
        let key = try keys.makeKey(serverId: serverUUID)

        let draft = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/v1",
                                         headers: [GatewayMCPPair(name: "Authorization", value: secretValue)])
        let id = try await admin.save(draft)

        XCTAssertEqual(id, storedID)
        let put = try XCTUnwrap(gateway.calls.first { $0.method == "_acpcode/mcp/servers/put" })
        let entry = try XCTUnwrap(put.params?["entry"]?.stringValue)
        XCTAssertEqual(entry, draft.entryText(), "the signed and sent text is the draft's text")
        let signature = try XCTUnwrap(put.params?["signature"])
        let sig = try XCTUnwrap(Data(base64Encoded: try XCTUnwrap(signature["sig"]?.stringValue)))
        let expires = try XCTUnwrap(signature["expires"]?.intValue)
        let nonce = try XCTUnwrap(signature["nonce"]?.stringValue)
        let message = try XCTUnwrap(GatewayDeviceSignature.message(
            gatewayID: gatewayID, action: "mcp_server_put", contentSHA256: GatewayDeviceSignature.contentHash(entry),
            device: "phone", nonce: nonce, expires: expires))
        let publicKey = try P256.Signing.PublicKey(derRepresentation: key.publicKeyDER)
        XCTAssertTrue(publicKey.isValidSignature(try P256.Signing.ECDSASignature(derRepresentation: sig), for: message))
    }

    // MARK: logs

    func testEntryTextIsNotPrintedInEitherLog() {
        let secret = "made-up-header-value-99"
        let json = #"{"id":2,"method":"_acpcode/mcp/servers/put","params":{"entry":"{\"headers\":[{\"name\":\"X\",\"value\":\"\#(secret)\"}]}"}}"#
        let jsonRPC = JSONRPCFormatter.compact(data: Data(json.utf8))
        let acp = ACPMessageFormatter.compact(data: Data(json.utf8))
        XCTAssertFalse(jsonRPC.contains(secret))
        XCTAssertFalse(acp.contains(secret))
        XCTAssertTrue(jsonRPC.contains("MCP entry not logged"))
        XCTAssertFalse(ACPLogRedaction.redactedForLog(json).contains(secret), "the console log")
    }

    /// The phone's own MCP servers go with session/new, with their header values.
    func testSessionServersAreNotPrintedInEitherLog() {
        let secret = "made-up-header-value-77"
        let json = #"{"id":3,"method":"session/new","params":{"cwd":"/w","mcpServers":[{"type":"http","name":"d","headers":[{"name":"X","value":"\#(secret)"}]},{"name":"s","command":"c","env":[{"name":"K","value":"\#(secret)"}]}]}}"#
        XCTAssertFalse(JSONRPCFormatter.compact(data: Data(json.utf8)).contains(secret))
        XCTAssertFalse(ACPLogRedaction.redactedForLog(json).contains(secret))
        let plain = #"{"id":3,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}"#
        XCTAssertEqual(ACPLogRedaction.redactedForLog(plain), plain)
    }

    func testAGitTokenIsNotInTheServerLogs() {
        let secret = "made-up-token-55"
        let model = AppViewModel(storage: .inMemory(), defaults: suite("log"), shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(name: "Mac", scheme: "ws", host: "localhost:9", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp")
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:9")!, pingInterval: nil))
        model.acpService(ACPService(client: client), willSend: ACP.AnyRequest(
            id: .int(4), method: "_acpcode/git/credentials/set", params: .object(["token": .string(secret)])))
        let log = model.serverLog.lines.map { String(describing: $0) }.joined()
        XCTAssertTrue(log.contains("credentials/set"))
        XCTAssertFalse(log.contains(secret))
    }
}
