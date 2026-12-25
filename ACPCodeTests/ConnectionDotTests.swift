import Testing
@testable import ACPCode

// Plan 27.2, item 1: a dot means connection status only.

struct ConnectionDotTests {
    @Test func connectedWinsOverEverything() {
        #expect(ConnectionDotState.make(isConnected: true, isConnecting: true, failed: true) == .connected)
    }

    @Test func connectingBeforeFailed() {
        #expect(ConnectionDotState.make(isConnected: false, isConnecting: true, failed: true) == .connecting)
    }

    @Test func failedIsNeedsAttention() {
        #expect(ConnectionDotState.make(isConnected: false, isConnecting: false, failed: true) == .needsAttention)
    }

    @Test func plainDisconnectedIsOffline() {
        #expect(ConnectionDotState.make(isConnected: false, isConnecting: false) == .offline)
    }

    @Test func everyStateHasAWord() {
        #expect(ConnectionDotState.connected.word == "Connected")
        #expect(ConnectionDotState.connecting.word == "Connecting")
        #expect(ConnectionDotState.offline.word == "Offline")
        #expect(ConnectionDotState.needsAttention.word == "Needs attention")
    }

    @Test func tonesAreStatusTones() {
        #expect(ConnectionDotState.connected.tone == .ok)
        #expect(ConnectionDotState.connecting.tone == .running)
        #expect(ConnectionDotState.offline.tone == .neutral)
        #expect(ConnectionDotState.needsAttention.tone == .error)
    }
}

// Plan 27.2, item 3: a disabled "New session" says why.
struct NewSessionHintTests {
    @Test func offlineSaysToConnectFirst() {
        #expect(NewSessionHint.disabledReason(isConnected: false) == "Connect to a server first.")
    }

    @Test func connectedGivesNoReason() {
        #expect(NewSessionHint.disabledReason(isConnected: true) == nil)
    }
}
