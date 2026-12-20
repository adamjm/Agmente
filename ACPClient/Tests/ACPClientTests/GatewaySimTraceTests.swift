import XCTest
import Foundation
import ACP
@testable import ACPClient
import ACPClientMocks

final class GatewaySimTraceTests: XCTestCase {
    private struct SimTraceStep: Decodable {
        let step: Int
        let action: Int
        let phoneId: Int
        let head: Int
        let lastSeen: Int
        let afterSeq: Int
        let frames: [String]
        let agentWritten: Int
        let agentEmitted: Int
    }

    private struct SimFinalEvent: Decodable {
        let seq: Int
        let kind: String
        let message: String
    }

    private func updateText(_ params: ACP.Value?) -> String? {
        params?.objectValue?["update"]?.objectValue?["content"]?.objectValue?["text"]?.stringValue
    }

    private func expectedTranscript(_ events: [SimFinalEvent]) throws -> [String] {
        var transcript: [String] = []
        for event in events.sorted(by: { $0.seq < $1.seq }) {
            let message = try JSONDecoder().decode(ACPWireMessage.self, from: Data(event.message.utf8))
            guard case .notification(let note) = message,
                  note.method == "session/update",
                  let text = updateText(note.params) else { continue }
            transcript.append(text)
        }
        return transcript
    }

    func testReplaysSimulatorTraces() async throws {
        let testDir = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        let fixturesDir = testDir.deletingLastPathComponent().appendingPathComponent("Fixtures/sim-traces")
        let files = try FileManager.default.contentsOfDirectory(at: fixturesDir, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "jsonl" }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }

        for file in files {
            let text = String(decoding: try Data(contentsOf: file), as: UTF8.self)
            let steps = try text.split(separator: "\n").map {
                try JSONDecoder().decode(SimTraceStep.self, from: Data($0.utf8))
            }
            let finalName = file.lastPathComponent.replacingOccurrences(of: ".jsonl", with: "-final.json")
            let finalURL = fixturesDir.appendingPathComponent(finalName)
            let finalEvents = try JSONDecoder().decode([SimFinalEvent].self, from: Data(contentsOf: finalURL))

            var latest: [Int: SimTraceStep] = [:]
            for step in steps {
                if let old = latest[step.phoneId], old.step >= step.step { continue }
                latest[step.phoneId] = step
            }
            let phones = latest.values.sorted { $0.phoneId < $1.phoneId }

            var applied: [Int: String] = [:]
            for step in phones {
                let provider = MockWebSocketProvider()
                let delegate = CapturingDelegate()
                let configuration = ACPClientConfiguration(endpoint: URL(string: "wss://example.com/socket")!)
                let client = ACPClient(configuration: configuration, socketProvider: provider)
                client.delegate = delegate
                try await client.connect()
                for frame in step.frames {
                    provider.connection.enqueue(.text(frame))
                }
                provider.connection.enqueue(.closed(.init(code: 1000)))

                var waited = 0
                while delegate.messages.count < step.frames.count && waited < 1_000_000_000 {
                    try await Task.sleep(nanoseconds: 10_000_000)
                    waited += 10_000_000
                }
                XCTAssertEqual(delegate.messages.count, step.frames.count, "phone \(step.phoneId) in \(file.lastPathComponent)")

                var sequence = GatewaySequence(lastSeq: step.afterSeq)
                for message in delegate.messages {
                    guard case .notification(let note) = message,
                          note.method == "_acpcode/event",
                          let event = GatewayEvent.parse(note.params) else { continue }
                    switch sequence.accept(event.seq) {
                    case .apply, .duplicate:
                        if case .sessionUpdate(let params) = event.action {
                            applied[event.seq] = updateText(params) ?? ""
                        }
                    case .gap(let expected):
                        XCTFail("phone \(step.phoneId) in \(file.lastPathComponent) has a gap; expected \(expected)")
                    }
                }
            }
            let keys = applied.keys.sorted()
            let transcript = keys.map { applied[$0]! }
            XCTAssertEqual(transcript, try expectedTranscript(finalEvents), "final transcript for \(file.lastPathComponent)")
            XCTAssertEqual(applied.count, finalEvents.count)
            for (index, key) in keys.enumerated() {
                XCTAssertEqual(key, index + 1)
            }
        }
    }
}
