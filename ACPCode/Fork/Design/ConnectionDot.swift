import SwiftUI

// A dot means connection status and nothing else (plan 27.2, FR-105). A server's own colour is drawn on its
// icon tile (`ServerIconTile`), never as a dot, so an offline server no longer looks like a state.

enum ConnectionDotState: Equatable {
    case connected
    case connecting
    case offline
    case needsAttention

    /// The state of one connection. A failed connection needs attention; an offline one that has not failed
    /// is only offline.
    static func make(isConnected: Bool, isConnecting: Bool, failed: Bool = false) -> ConnectionDotState {
        if isConnected { return .connected }
        if isConnecting { return .connecting }
        if failed { return .needsAttention }
        return .offline
    }

    /// The word for VoiceOver and for text next to the dot.
    var word: String {
        switch self {
        case .connected: return "Connected"
        case .connecting: return "Connecting"
        case .offline: return "Offline"
        case .needsAttention: return "Needs attention"
        }
    }

    /// The colour tone of the dot, from the status tokens.
    var tone: ForkTone {
        switch self {
        case .connected: return .ok
        case .connecting: return .running
        case .offline: return .neutral
        case .needsAttention: return .error
        }
    }
}

/// The connection status dot. It carries its word for VoiceOver.
struct ConnectionDot: View {
    let state: ConnectionDotState
    var size: CGFloat = 9

    var body: some View {
        Circle()
            .fill(ForkColor.tone(state.tone))
            .frame(width: size, height: size)
            .accessibilityLabel(state.word)
    }
}

/// A server's own colour, drawn as a tile with the server icon. It is identity, not status.
struct ServerIconTile: View {
    let colour: Color
    var size: CGFloat = 24

    var body: some View {
        RoundedRectangle(cornerRadius: size * 0.25, style: .continuous)
            .fill(colour)
            .frame(width: size, height: size)
            .overlay {
                Image(systemName: "server.rack")
                    .font(.system(size: size * 0.55, weight: .semibold))
                    .foregroundStyle(.white)
            }
            .accessibilityHidden(true)
    }
}
