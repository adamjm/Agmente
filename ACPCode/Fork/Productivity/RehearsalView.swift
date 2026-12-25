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
    /// The one-line explanation of a rehearsal shows on the first visit only (plan 27.2, item 11).
    static let introKey = "acpcode.rehearsal.introSeen"
    /// State, so a redraw after the flag is set does not take the line away while it is being read.
    @State private var showsIntro = !UserDefaults.standard.bool(forKey: RehearsalView.introKey)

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
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            case .failed(let message):
                VStack(spacing: ForkSpacing.s16) {
                    Label(message, systemImage: "exclamationmark.triangle")
                    Button("Try again") { Task { await model.run() } }
                        .forkHitTarget()
                }
                .padding()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            case .done:
                if let result = model.result {
                    results(result)
                }
            }
        }
        .background(ForkColor.page)
        .safeAreaInset(edge: .top) {
            if showsIntro {
                Text("A practice run. Nothing is sent or changed.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 10)
                    .background(ForkColor.card)
                    .accessibilityIdentifier("rehearsalIntro")
            }
        }
        .onAppear { UserDefaults.standard.set(true, forKey: RehearsalView.introKey) }
        .navigationTitle("Rehearsal")
        .navigationBarTitleDisplayMode(.inline)
        .forkFooter {
            HStack(spacing: ForkSpacing.s12) {
                Button { dismiss() } label: { Text("Change it") }
                    .buttonStyle(ForkButtonStyle(kind: .secondary, fillsWidth: false))
                Button {
                    Task { await model.turnOn(gate: gate) }
                } label: {
                    Text(model.isOn ? "On" : "Turn on")
                        .frame(maxWidth: .infinity)
                }
                .prodPrimaryButton()
                .disabled(model.result == nil || model.isTurningOn || model.isOn)
            }
        }
        .task { await model.run() }
    }

    /// A proposal's summary is the assistant's text, so it is never shown without saying so.
    static func noteDetail(_ summary: String) -> String {
        summary.isEmpty ? "" : "\(TodayRows.assistantNoteHeading): \(TodayRows.oneLine(summary))"
    }

    private func results(_ result: ProdRehearsal) -> some View {
        List {
            Section {
                HStack(alignment: .top, spacing: ForkSpacing.s12) {
                    Image(systemName: "checkmark")
                        .font(.body.weight(.semibold))
                        .foregroundStyle(ForkColor.tone(.ok))
                        .frame(width: 22)
                        .accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text("Nothing was changed")
                            .font(ForkType.rowTitle)
                            .foregroundStyle(ForkColor.tone(.ok))
                        Text(verbatim: RehearsalModel.detail(result.summary))
                            .font(ForkType.rowMeta)
                    }
                    Spacer(minLength: 0)
                }
                .padding(ForkSpacing.s16)
                .background(RoundedRectangle(cornerRadius: ForkLayout.cardRadius).fill(ForkColor.toneFill(.ok)))
                .accessibilityElement(children: .combine)
                .forkPageRow()
            }

            Section {
                if model.wouldAskNothing {
                    Text("It would not have asked for anything.")
                        .font(ForkType.rowMeta)
                        .forkCardRow()
                } else {
                    ForEach(Array(result.wouldAsk.enumerated()), id: \.element.id) { index, proposal in
                        ProdIconRow(glyph: glyph(for: proposal.kind), tone: .approval,
                                    title: proposal.title, detail: RehearsalView.noteDetail(proposal.summary)) {
                            codeLine(RehearsalModel.keyArgument(proposal))
                        }
                        .forkCardRow(ForkCardPosition(index: index, count: result.wouldAsk.count))
                    }
                }
            } header: {
                ForkSectionHeader(title: "It would have asked you to")
            }

            if !model.stopped.isEmpty {
                Section {
                    ForEach(Array(model.stopped.enumerated()), id: \.offset) { index, line in
                        ProdIconRow(glyph: "nosign", tone: .error, title: line)
                            .forkCardRow(ForkCardPosition(index: index, count: model.stopped.count))
                    }
                } header: {
                    ForkSectionHeader(title: "Stopped")
                }
            }

            if let message = model.turnOnMessage {
                Section {
                    ProdIconRow(glyph: "exclamationmark.triangle", tone: .error, title: message)
                        .forkCardRow()
                }
            }
        }
        .forkCardList()
        .listSectionSpacing(.compact)
    }

    private func codeLine(_ text: String) -> some View {
        Text(verbatim: text)
            .font(.footnote.monospaced())
            .textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, ForkSpacing.s8)
            .padding(.vertical, ForkSpacing.s4)
            .background(RoundedRectangle(cornerRadius: 6).fill(ForkColor.divider))
    }


    private func glyph(for kind: String) -> String {
        switch kind {
        case "email": return "envelope"
        case "calendar": return "calendar"
        default: return "checkmark.circle"
        }
    }
}
