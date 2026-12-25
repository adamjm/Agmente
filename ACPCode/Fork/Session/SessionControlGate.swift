import Foundation

/// Holds the first prompt of a new session until the model and mode picked in the sheet have been set, or until a
/// deadline passes (goals plan 23.3, FR-89). Whichever comes first opens the gate once; later calls return at once.
@MainActor
final class SessionControlGate {
    private var isOpen = false
    private var waiters: [CheckedContinuation<Void, Never>] = []

    /// Opens the gate and lets every waiting prompt go on. A second call does nothing.
    func open() {
        guard !isOpen else { return }
        isOpen = true
        let pending = waiters
        waiters = []
        pending.forEach { $0.resume() }
    }

    /// Waits until the gate opens, or until `seconds` have passed. The deadline opens the gate too, so a set call that
    /// never answers cannot hold the prompt for longer than that.
    func wait(seconds: TimeInterval) async {
        if isOpen { return }
        Task { @MainActor [weak self] in
            try? await Task.sleep(nanoseconds: UInt64(max(seconds, 0) * 1_000_000_000))
            self?.open()
        }
        await withCheckedContinuation { continuation in
            if isOpen {
                continuation.resume()
            } else {
                waiters.append(continuation)
            }
        }
    }
}
