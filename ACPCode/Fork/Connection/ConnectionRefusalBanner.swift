import SwiftUI
import ACPClient

// The line shown when the gateway refused the token (HTTP 401 or 403 at the handshake). Automatic reconnection
// stops for these (ReconnectPolicy), so the person must act: fix the token, then connect again. Other failures
// keep their existing "Offline" and "Connecting" labels.

enum ConnectionRefusalCopy {
    static let sentence = "The gateway refused this token. Check it in the server settings, then connect again."

    /// True when the connection state is a refused token, which is the only case the banner shows.
    static func shows(_ state: ACPConnectionState) -> Bool {
        if case .failed(let error) = state {
            return ReconnectPolicy.stopsRetrying(error)
        }
        return false
    }
}

/// The banner itself: the sentence, Retry (connect again with the saved token) and Edit server (opens Settings).
struct ConnectionRefusalBanner: View {
    let onRetry: () -> Void
    let onEdit: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Label(ConnectionRefusalCopy.sentence, systemImage: "lock.trianglebadge.exclamationmark")
                .font(.subheadline)
                .foregroundStyle(ForkColor.tone(.error))
                .accessibilityIdentifier("connectionRefusalText")
            HStack(spacing: 12) {
                Button("Retry", action: onRetry)
                    .buttonStyle(.borderedProminent)
                    .accessibilityIdentifier("connectionRefusalRetry")
                Button("Edit server", action: onEdit)
                    .buttonStyle(.bordered)
                    .accessibilityIdentifier("connectionRefusalEdit")
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
        .padding(.horizontal, 12)
        .padding(.top, 6)
    }
}
