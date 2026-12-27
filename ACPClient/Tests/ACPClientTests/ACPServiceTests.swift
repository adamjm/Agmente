import ACP
import Testing
import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
@testable import ACPClient
import ACPClientMocks

final class CapturingServiceDelegate: ACPServiceDelegate {
    var notifications: [ACP.AnyMessage] = []
    var states: [ACPConnectionState] = []
    var errors: [Error] = []
    var messages: [ACPWireMessage] = []
    var sentRequests: [ACP.AnyRequest] = []

    func acpService(_ service: ACPService, didReceiveNotification notification: ACP.AnyMessage) {
        notifications.append(notification)
    }

    func acpService(_ service: ACPService, didReceiveMessage message: ACPWireMessage) {
        messages.append(message)
    }

    func acpService(_ service: ACPService, willSend request: ACP.AnyRequest) {
        sentRequests.append(request)
    }

    func acpService(_ service: ACPService, didChangeState state: ACPConnectionState) {
        states.append(state)
    }

    func acpService(_ service: ACPService, didEncounterError error: any Error) {
        errors.append(error)
    }
}

struct ACPServiceTests {
    // Unstable model API (verify: not in upstream ACP schema as of 2026-11-10).
    @Test func setSessionModelSendsSetModelRequestAndResolvesResponse() async throws {
        let provider = MockWebSocketProvider()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "wss://example.com/socket")!),
            socketProvider: provider
        )
        let delegate = CapturingServiceDelegate()
        let service = ACPService(client: client)
        service.delegate = delegate

        try await service.connect()

        Task {
            try await waitForRequest(on: provider)
            let response = ACPWireMessage.response(.init(id: .int(1), result: .object([:])))
            let encoded = try JSONEncoder().encode(response)
            let text = String(decoding: encoded, as: UTF8.self)
            provider.connection.enqueue(.text(text))
        }

        let payload = ACPSessionSetModelPayload(sessionId: "session-1", modelId: "deep-model")
        let response = try await service.setSessionModel(payload)

        #expect(response.resultValue == .object([:]))
        let requests = await MainActor.run { delegate.sentRequests }
        #expect(requests.last?.method == "session/set_model")
    }

    @Test func initializesAndResolvesResponse() async throws {
        let provider = MockWebSocketProvider()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "wss://example.com/socket")!),
            socketProvider: provider
        )
        let delegate = CapturingServiceDelegate()
        let service = ACPService(client: client)
        service.delegate = delegate

        try await service.connect()

        Task {
            try await waitForRequest(on: provider)
            let response = ACPWireMessage.response(.init(id: .int(1), result: .object(["status": .string("ok")]) ))
            let encoded = try JSONEncoder().encode(response)
            let text = String(decoding: encoded, as: UTF8.self)
            provider.connection.enqueue(.text(text))
        }

        let payload = ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        let response = try await service.initialize(payload)

        #expect(response.resultValue == .object(["status": .string("ok")]))
        let states = await MainActor.run { delegate.states }
        let notifications = await MainActor.run { delegate.notifications }
        #expect(states.contains(.connected))
        #expect(notifications.isEmpty)
    }

    @Test func surfacesRPCErrorForRequests() async throws {
        let provider = MockWebSocketProvider()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "wss://example.com/socket")!),
            socketProvider: provider
        )
        let delegate = CapturingServiceDelegate()
        let service = ACPService(client: client)
        service.delegate = delegate

        try await service.connect()

        Task {
            try await waitForRequest(on: provider)
            let error = ACPWireMessage.response(.init(id: .int(1), error: .serverError(code: -32001, message: "failed")))
            let encoded = try JSONEncoder().encode(error)
            let text = String(decoding: encoded, as: UTF8.self)
            provider.connection.enqueue(.text(text))
        }

        do {
            let payload = ACPSessionCreatePayload(workingDirectory: "/tmp", agent: "demo")
            _ = try await service.createSession(payload)
            Issue.record("Expected error to be thrown")
        } catch let error as ACPServiceError {
            #expect(error == .rpc(id: .int(1), error: .serverError(code: -32001, message: "failed")))
        } catch {
            Issue.record("Unexpected error type: \(error)")
        }

        let errors = await MainActor.run { delegate.errors }
        #expect(errors.isEmpty)
    }

    @Test func loadSessionSendsRequestAndResolvesResponse() async throws {
        let provider = MockWebSocketProvider()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "wss://example.com/socket")!),
            socketProvider: provider
        )
        let delegate = CapturingServiceDelegate()
        let service = ACPService(client: client)
        service.delegate = delegate

        try await service.connect()

        Task {
            try await waitForRequest(on: provider)
            let response = ACPWireMessage.response(.init(id: .int(1), result: .object(["status": .string("ok")]) ))
            let encoded = try JSONEncoder().encode(response)
            let text = String(decoding: encoded, as: UTF8.self)
            provider.connection.enqueue(.text(text))
        }

        let payload = ACPSessionLoadPayload(sessionId: "session-1", workingDirectory: "/tmp")
        let response = try await service.loadSession(payload)

        #expect(response.resultValue == .object(["status": .string("ok")]))
        let requests = await MainActor.run { delegate.sentRequests }
        #expect(requests.last?.method == "session/load")
    }

    @Test func setSessionConfigOptionSendsRequestAndResolvesResponse() async throws {
        let provider = MockWebSocketProvider()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "wss://example.com/socket")!),
            socketProvider: provider
        )
        let delegate = CapturingServiceDelegate()
        let service = ACPService(client: client)
        service.delegate = delegate

        try await service.connect()

        Task {
            try await waitForRequest(on: provider)
            let response = ACPWireMessage.response(.init(id: .int(1), result: .object(["status": .string("ok")])))
            let encoded = try JSONEncoder().encode(response)
            let text = String(decoding: encoded, as: UTF8.self)
            provider.connection.enqueue(.text(text))
        }

        let payload = ACPSessionSetConfigOptionPayload(
            sessionId: "session-1",
            configId: "mode",
            value: .string("code")
        )
        let response = try await service.setSessionConfigOption(payload)

        #expect(response.resultValue == .object(["status": .string("ok")]))
        let requests = await MainActor.run { delegate.sentRequests }
        #expect(requests.last?.method == "session/set_config_option")
    }
}

/// The fake server answers only after the request has gone out. An answer that arrives first matches no waiting
/// request and is dropped, and the test then waits for ever.
private func waitForRequest(on provider: MockWebSocketProvider) async throws {
    while provider.connection.sentTexts.isEmpty {
        try await Task.sleep(for: .milliseconds(1))
    }
}
