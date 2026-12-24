import SwiftUI

// Builder: rehearsal (docs/design/productivity-area-plan.md, 6.11). A rehearsal changes nothing.
// The model is in this file because no other file of this screen set uses it.

@MainActor
final class RehearsalModel: ObservableObject {
    enum Phase: Equatable {
        case running
        case done
        case failed(String)
    }

    @Published private(set) var phase: Phase = .running
    @Published private(set) var result: ProdRehearsal?
    @Published private(set) var isTurningOn = false
    @Published private(set) var turnOnMessage: String?
    @Published private(set) var isOn = false

    let routineId: String
    private let service: any ProductivityService
    /// The routine version the held result was made from.
    private var resultVersion: Int?
    private var inFlight: Task<Void, Never>?

    init(service: any ProductivityService, routineId: String) {
        self.service = service
        self.routineId = routineId
    }

    /// A result for the current version is kept, so coming back to the screen does not rehearse again.
    /// The work is not tied to the caller: leaving the screen does not cancel it, and a second call
    /// waits for the same one.
    func run() async {
        if let inFlight {
            await inFlight.value
            return
        }
        let task = Task { await perform() }
        inFlight = task
        await task.value
        inFlight = nil
    }

    private func perform() async {
        do {
            let routine = try await service.routine(id: routineId)
            if result != nil, resultVersion == routine.version {
                isOn = routine.isEnabled
                return
            }
            result = nil
            isOn = false
            turnOnMessage = nil
            phase = .running
            result = try await service.rehearse(routineId: routineId)
            resultVersion = routine.version
            isOn = routine.isEnabled
            phase = .done
        } catch {
            result = nil
            phase = .failed(RoutineErrorText.text(error))
        }
    }

    var wouldAskNothing: Bool {
        result?.wouldAsk.isEmpty ?? false
    }

    /// The "Stopped" list. It is usually empty, and the view hides it then (plan section 12).
    var stopped: [String] {
        result?.stopped ?? []
    }

    /// The first argument as `key=value` on one line, for the code line under each proposal.
    static func keyArgument(_ proposal: ProdProposal) -> String {
        guard let first = proposal.arguments.first else { return proposal.toolName }
        let value = first.value.split(whereSeparator: \.isNewline).joined(separator: " ")
        let shown = value.count > 60 ? String(value.prefix(60)) + "…" : value
        return "\(proposal.toolName) \(first.key)=\(shown)"
    }

    /// The summary without the sentence the green box already shows as its title.
    static func detail(_ summary: String) -> String {
        let title = "Nothing was changed. "
        return summary.hasPrefix(title) ? String(summary.dropFirst(title.count)) : summary
    }

    /// Turn on needs the gate and a rehearsal of this version. The service refuses an unrehearsed one.
    func turnOn(gate: any ProductivityGate) async {
        guard result != nil, !isTurningOn, !isOn else { return }
        isTurningOn = true
        turnOnMessage = nil
        defer { isTurningOn = false }
        guard await gate.confirm(reason: "Turn on this routine") else {
            turnOnMessage = "Not confirmed. The routine was not turned on."
            return
        }
        do {
            // Turn on only the version whose rehearsal is on screen.
            guard try await service.routine(id: routineId).version == resultVersion else {
                result = nil
                phase = .failed("The routine changed since this rehearsal. Rehearse it again.")
                return
            }
            _ = try await service.setRoutineEnabled(id: routineId, enabled: true)
            isOn = true
        } catch {
            turnOnMessage = RoutineErrorText.text(error)
        }
    }
}

struct RehearsalView: View {
    @StateObject private var model: RehearsalModel
    private let gate: any ProductivityGate
    @Environment(\.dismiss) private var dismiss

    init(service: any ProductivityService, routineId: String, gate: any ProductivityGate = BiometricProductivityGate(),
         model: RehearsalModel? = nil) {
        self.gate = gate
        _model = StateObject(wrappedValue: model ?? RehearsalModel(service: service, routineId: routineId))
    }

    var body: some View {
        Group {
            switch model.phase {
            case .running:
                VStack(spacing: ForkSpacing.s16) {
                    ProgressView()
                    Text("Rehearsing. Nothing is changed. You can leave and come back.")
                        .font(ForkType.rowMeta)
                        .multilineTextAlignment(.center)
                }
                .padding()
            case .failed(let message):
                VStack(spacing: ForkSpacing.s16) {
                    Label(message, systemImage: "exclamationmark.triangle")
                    Button("Try again") { Task { await model.run() } }
                        .forkHitTarget()
                }
                .padding()
            case .done:
                if let result = model.result {
                    results(result)
                }
            }
        }
        .navigationTitle("Rehearsal")
        .navigationBarTitleDisplayMode(.inline)
        .safeAreaInset(edge: .bottom) { footer }
        .task { await model.run() }
    }

    private func results(_ result: ProdRehearsal) -> some View {
        List {
            Section {
                VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                    Label("Nothing was changed", systemImage: "checkmark.circle.fill")
                        .font(ForkType.rowTitle)
                        .foregroundStyle(ForkColor.tone(.ok))
                    Text(verbatim: RehearsalModel.detail(result.summary))
                        .font(ForkType.rowMeta)
                }
                .accessibilityElement(children: .combine)
            }

            Section {
                if model.wouldAskNothing {
                    Text("It would not have asked for anything.")
                        .font(ForkType.rowMeta)
                } else {
                    ForEach(result.wouldAsk) { proposal in
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Label(proposal.title, systemImage: glyph(for: proposal.kind))
                                .font(ForkType.rowTitle)
                            Text(verbatim: proposal.summary)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                            Text(verbatim: RehearsalModel.keyArgument(proposal))
                                .font(.footnote.monospaced())
                                .textSelection(.enabled)
                        }
                    }
                }
            } header: {
                Text("It would have asked you to")
            }

            if !model.stopped.isEmpty {
                Section {
                    ForEach(Array(model.stopped.enumerated()), id: \.offset) { _, line in
                        Label {
                            Text(verbatim: line).font(.footnote.monospaced())
                        } icon: {
                            Image(systemName: "nosign")
                        }
                    }
                } header: {
                    Text("Stopped")
                }
            }

            if let message = model.turnOnMessage {
                Section {
                    Label(message, systemImage: "exclamationmark.triangle")
                }
            }
        }
        .forkPage()
    }

    private var footer: some View {
        HStack(spacing: ForkSpacing.s12) {
            Button { dismiss() } label: {
                Text("Change it")
                    .frame(maxWidth: .infinity, minHeight: 44)
            }
            .buttonStyle(.bordered)
            Button {
                Task { await model.turnOn(gate: gate) }
            } label: {
                Text(model.isOn ? "On" : "Turn on")
                    .frame(maxWidth: .infinity, minHeight: 44)
            }
            .prodPrimaryButton()
            .disabled(model.result == nil || model.isTurningOn || model.isOn)
        }
        .padding(ForkSpacing.s16)
        .frame(maxWidth: .infinity)
        .background(ForkColor.card)
        .overlay(alignment: .top) { Rectangle().fill(ForkColor.border).frame(height: 1) }
    }

    private func glyph(for kind: String) -> String {
        switch kind {
        case "email": return "envelope"
        case "calendar": return "calendar"
        default: return "checkmark.circle"
        }
    }
}
