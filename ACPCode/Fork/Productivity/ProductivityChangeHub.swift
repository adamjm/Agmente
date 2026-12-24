import SwiftUI
import ACPClient

// Routes `_acpcode/productivity/changed` (gateway productivity_changed.go) to the productivity screens that show
// what changed. A burst of notices is one delivery per server: the kinds are batched for `delay` after the first
// one, then each listener of the server that watches a kind reads again once. A listener decides for itself
// whether a reload is safe (it never discards an unsaved edit), and a delivery sends nothing but reads.

/// A screen model that reads again when the gateway says what changed.
@MainActor
protocol ProductivityChangeListener: AnyObject {
    /// The selected server's id, as the app names it, or nil for a listener that is not bound to one.
    var changeServerId: String? { get }
    /// The kinds this listener reloads on.
    var watchedChanges: Set<GatewayProductivityChange> { get }
    /// True when a reload is safe while a pushed screen holds the hub (`hold`): the listener guards its own edits
    /// and owns no row that the pushed screen was opened from.
    var reloadsWhileHeld: Bool { get }
    /// Reads again what the listener shows. Gets only the kinds it watches.
    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async
}

extension ProductivityChangeListener {
    var reloadsWhileHeld: Bool { false }
}

/// The kinds changed since the last delivery. Pure, so the batching is tested without timers.
struct ProductivityChangeBatch: Equatable {
    private(set) var kinds: Set<GatewayProductivityChange> = []

    mutating func add(_ changed: Set<GatewayProductivityChange>) {
        kinds.formUnion(changed)
    }

    /// Returns the kinds and empties the batch.
    mutating func take() -> Set<GatewayProductivityChange> {
        defer { kinds = [] }
        return kinds
    }
}

@MainActor
final class ProductivityChangeHub {
    /// The app's hub. Screen models register themselves in their initialiser; the app delivers to it.
    static let shared = ProductivityChangeHub()

    private struct WeakListener {
        weak var value: (any ProductivityChangeListener)?
    }

    private let delay: Duration
    private var listeners: [WeakListener] = []
    private var pending: [String: ProductivityChangeBatch] = [:]
    private var flushTask: Task<Void, Never>?
    /// Screens on display that were pushed from a list row. While there is one, lists are not read again: a row
    /// that moved or went away would close the screen, with its unsaved edit or half-done review.
    private var holds: Set<UUID> = []
    /// What changed while held, for the listeners that waited.
    private var deferred: [String: ProductivityChangeBatch] = [:]

    /// `delay` is how long a burst is collected. The app uses 400 ms, so a burst of notices is one reload.
    init(delay: Duration = .milliseconds(400)) {
        self.delay = delay
    }

    /// Listeners still alive. A released listener is removed the next time the list is read.
    var liveListenerCount: Int {
        prune()
        return listeners.count
    }

    func register(_ listener: any ProductivityChangeListener) {
        prune()
        listeners.append(WeakListener(value: listener))
    }

    func hold(_ id: UUID) {
        holds.insert(id)
    }

    /// Ends a hold. When it was the last one, what changed meanwhile is delivered.
    func release(_ id: UUID) {
        guard holds.remove(id) != nil, holds.isEmpty else { return }
        let waiting = deferred
        deferred = [:]
        for (serverId, var batch) in waiting {
            deliver(batch.take(), serverId: serverId)
        }
    }

    /// Records kinds that changed on `serverId` and schedules one delivery for the burst.
    func deliver(_ changed: Set<GatewayProductivityChange>, serverId: String) {
        guard !changed.isEmpty else { return }
        pending[serverId, default: ProductivityChangeBatch()].add(changed)
        guard flushTask == nil else { return }
        flushTask = Task { [delay] in
            try? await Task.sleep(for: delay)
            self.flush()
        }
    }

    private func flush() {
        flushTask = nil
        let batches = pending
        pending = [:]
        prune()
        for (serverId, batch) in batches.sorted(by: { $0.key < $1.key }) {
            var batch = batch
            let kinds = batch.take()
            if !holds.isEmpty { deferred[serverId, default: ProductivityChangeBatch()].add(kinds) }
            for listener in listeners.compactMap(\.value) {
                if let bound = listener.changeServerId, bound != serverId { continue }
                let mine = kinds.intersection(listener.watchedChanges)
                guard !mine.isEmpty, holds.isEmpty || listener.reloadsWhileHeld else { continue }
                Task { await listener.productivityChanged(mine) }
            }
        }
    }

    private func prune() {
        listeners.removeAll { $0.value == nil }
    }
}

/// Holds the hub's list reloads while this screen is shown (`ProductivityChangeHub.hold`).
private struct HoldsProductivityReloads: ViewModifier {
    @State private var id = UUID()

    func body(content: Content) -> some View {
        content
            .onAppear { ProductivityChangeHub.shared.hold(id) }
            .onDisappear { ProductivityChangeHub.shared.release(id) }
    }
}

extension View {
    func holdsProductivityReloads() -> some View {
        modifier(HoldsProductivityReloads())
    }
}
