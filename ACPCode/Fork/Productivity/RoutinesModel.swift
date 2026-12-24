import Foundation
import ACPClient

/// Logic for the Routines screen (plan 6.13). The view only renders this.
@MainActor
final class RoutinesModel: ObservableObject {
    enum LoadState: Equatable {
        case loading
        case loaded
        case empty
        case failed(String)
    }

    @Published private(set) var routines: [ProdRoutine] = []
    @Published private(set) var state: LoadState = .loading
    /// True when the last read could not reach the Mac. The list then shows the saved copy, and switches are off.
    @Published private(set) var isOffline = false
    /// The text of the last failed action, shown once until the next action or read.
    @Published private(set) var notice: String?
    @Published private(set) var busyIds: Set<String> = []
    @Published private(set) var helpShownIds: Set<String> = []
    /// The routine waiting for the person's confirmation before it is deleted.
    @Published private(set) var deleteCandidate: ProdRoutine?

    private let service: any ProductivityService
    private let gate: any ProductivityGate
    /// Bumped by every read and every successful change, so that an older read cannot overwrite newer rows.
    private var generation = 0

    static let genericFailure = "Something went wrong. Try again."

    init(service: any ProductivityService, gate: any ProductivityGate = BiometricProductivityGate()) {
        self.service = service
        self.gate = gate
        ProductivityChangeHub.shared.register(self)
    }

    /// Switches are usable only with a connection and while that routine has no change in flight.
    func canToggle(_ routine: ProdRoutine) -> Bool {
        !isOffline && !busyIds.contains(routine.id)
    }

    /// "Next: Follow-up chaser at 12:00": the earliest next run of a switched-on routine.
    var nextRunText: String? {
        let upcoming = routines.compactMap { routine -> (ProdRoutine, Date)? in
            guard routine.isEnabled, let next = routine.nextRun else { return nil }
            return (routine, next)
        }
        guard let first = upcoming.min(by: { $0.1 < $1.1 }) else { return nil }
        let zone = first.0.timeZone
        let zoneNote = ProdFormat.isPhoneZone(zone) ? "" : ", \(ProdFormat.zoneName(zone)) time"
        return "Next: \(first.0.name) at \(ProdFormat.time(first.1, in: zone))\(zoneNote)"
    }

    /// A routine with an open run shows the word "Running". The run is the newest mark.
    static func isRunning(_ routine: ProdRoutine) -> Bool {
        routine.lastRuns.contains(.running)
    }

    func isHelpShown(_ routine: ProdRoutine) -> Bool {
        helpShownIds.contains(routine.id)
    }

    func toggleHelp(_ routine: ProdRoutine) {
        if helpShownIds.contains(routine.id) {
            helpShownIds.remove(routine.id)
        } else {
            helpShownIds.insert(routine.id)
        }
    }

    /// `keepingNotice` leaves the text of the last failed action on screen: a change notice is not a new action.
    func load(keepingNotice: Bool = false) async {
        generation += 1
        let mine = generation
        do {
            let list = try await service.routines()
            guard mine == generation else { return }
            routines = list
            isOffline = false
            if !keepingNotice { notice = nil }
            state = list.isEmpty ? .empty : .loaded
        } catch {
            guard mine == generation, !(error is CancellationError) else { return }
            fail(with: error, whileReading: true)
        }
    }

    /// Turning a routine on needs the person's presence (Face ID, through the gate). Turning it off does not.
    func setEnabled(id: String, enabled: Bool) async {
        guard let current = routines.first(where: { $0.id == id }), canToggle(current) else { return }
        busyIds.insert(id)
        defer { busyIds.remove(id) }
        if enabled {
            guard await gate.confirm(reason: "Turn on \(current.name)") else { return }
        }
        do {
            let updated = try await service.setRoutineEnabled(id: id, enabled: enabled)
            generation += 1
            replace(updated)
            notice = nil
        } catch {
            fail(with: error, whileReading: false)
        }
    }

    /// A new run of the saved version, under the same rule as the review screen: only a rehearsed version.
    func canRunNow(_ routine: ProdRoutine) -> Bool {
        canToggle(routine) && routine.rehearsedVersion == routine.version
    }

    /// Nothing from an earlier run is replayed. A run approves nothing.
    func runNow(id: String) async {
        guard let current = routines.first(where: { $0.id == id }), canRunNow(current) else { return }
        busyIds.insert(id)
        defer { busyIds.remove(id) }
        do {
            let outcome = try await service.runNow(routineId: id)
            await load()
            if !outcome.succeeded { notice = outcome.message }
        } catch {
            fail(with: error, whileReading: false)
        }
    }

    /// Deleting changes the Mac, so it follows the same rule as the switch.
    func requestDelete(_ routine: ProdRoutine) {
        guard canToggle(routine) else { return }
        deleteCandidate = routine
    }

    func cancelDelete() {
        deleteCandidate = nil
    }

    /// Called only after the person confirms. The dialog passes the routine it showed: SwiftUI clears
    /// `deleteCandidate` when the dialog closes, which happens before the button's task runs.
    func confirmDelete(_ confirmed: ProdRoutine? = nil) async {
        guard let routine = confirmed ?? deleteCandidate else { return }
        deleteCandidate = nil
        guard canToggle(routine) else { return }
        busyIds.insert(routine.id)
        defer { busyIds.remove(routine.id) }
        guard await gate.confirm(reason: "Delete \(routine.name)") else { return }
        do {
            try await service.deleteRoutine(id: routine.id)
            generation += 1
            routines.removeAll { $0.id == routine.id }
            notice = nil
            state = routines.isEmpty ? .empty : .loaded
        } catch {
            fail(with: error, whileReading: false)
        }
    }

    private func replace(_ updated: ProdRoutine) {
        guard let index = routines.firstIndex(where: { $0.id == updated.id }) else { return }
        routines[index] = updated
    }

    private func fail(with error: Error, whileReading: Bool) {
        let productivityError = error as? ProductivityError
        let text = productivityError?.message ?? Self.genericFailure
        if whileReading {
            // A read that fails with a saved copy keeps the copy on screen.
            isOffline = productivityError == .offline
            if routines.isEmpty {
                state = .failed(text)
            } else {
                notice = productivityError == .offline ? nil : text
                state = .loaded
            }
            return
        }
        notice = text
    }
}


// MARK: - Gateway change notices (`_acpcode/productivity/changed`)

extension RoutinesModel: ProductivityChangeListener {
    var changeServerId: String? { nil }
    var watchedChanges: Set<GatewayProductivityChange> { [.routines] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await load(keepingNotice: true)
    }
}
