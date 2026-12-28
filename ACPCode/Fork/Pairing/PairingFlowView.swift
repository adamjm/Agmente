import SwiftUI
import ACPClient

/// The pairing sheet: the question for an existing address, the six digits, success, or one sentence for a failure
/// (stage 3 of the simplification plan, D-177). The digits are large and scale with Dynamic Type, and VoiceOver reads
/// them one digit at a time.
struct PairingFlowView: View {
    @ObservedObject var model: PairingFlowModel
    /// Called once the pairing is saved, with the server it saved.
    let onDone: (UUID) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var showCertificateImporter = false
    @State private var certificateProblem: String?

    var body: some View {
        NavigationStack {
            Form {
                switch model.phase {
                case .askReplace(let name): askSection(name: name)
                case .connecting: connectingSection
                case .confirm(let digits): confirmSection(digits: digits)
                case .paired(let name): pairedSection(name: name)
                case .failed(let text): failedSection(text: text)
                }
            }
            .navigationTitle("Pair with your computer")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(isFinished ? "Close" : "Cancel") {
                        model.cancel()
                        dismiss()
                    }
                    .accessibilityIdentifier("PairingCancelButton")
                }
            }
            .task { model.start() }
            .clientCertificateImporter(isPresented: $showCertificateImporter) { identity in
                certificateProblem = nil
                model.retry(clientIdentity: identity)
            } onError: { message in
                certificateProblem = message
            }
            // Also when the person swipes the sheet away after it was saved.
            .onDisappear {
                model.cancel()
                if let id = model.savedServerId { onDone(id) }
            }
        }
    }

    private var isFinished: Bool {
        switch model.phase {
        case .paired, .failed: return true
        case .askReplace, .connecting, .confirm: return false
        }
    }

    private func askSection(name: String) -> some View {
        Section {
            Text("You already have a server at \(model.code.host), called \(name).")
            Text("Pairing replaces that server's approval key and its token. Its other settings stay.")
                .foregroundStyle(ForkColor.textSecondary)
            Button("Replace \(name)") { model.confirmReplace() }
                .frame(minHeight: 44)
                .accessibilityIdentifier("PairingReplaceButton")
        }
    }

    private var connectingSection: some View {
        Section {
            HStack(spacing: 12) {
                ProgressView()
                Text("Connecting to \(model.code.host)")
            }
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("PairingConnectingText")
        }
    }

    private func confirmSection(digits: String) -> some View {
        let grouped = digits.count == 6 ? "\(digits.prefix(3)) \(digits.suffix(3))" : digits
        return Section {
            Text("Check that your Mac shows the same number, then type yes there.")
            Text(grouped)
                .font(.system(.largeTitle, design: .monospaced).weight(.semibold))
                .lineLimit(1)
                .minimumScaleFactor(0.5)
                .frame(maxWidth: .infinity, alignment: .center)
                .multilineTextAlignment(.center)
                .accessibilityLabel(digits.map { String($0) }.joined(separator: " "))
                .accessibilityIdentifier("PairingDigitsText")
        }
    }

    private func pairedSection(name: String) -> some View {
        Section {
            Label("Paired. \(DeviceWords.Here) can now approve changes on \(name).", systemImage: "checkmark.circle.fill")
                .foregroundStyle(ForkColor.tone(.ok))
                .accessibilityIdentifier("PairingDoneText")
            Button("Done") { dismiss() }
                .frame(minHeight: 44)
                .accessibilityIdentifier("PairingDoneButton")
        }
    }

    @ViewBuilder
    private func failedSection(text: String) -> some View {
        Section {
            Text(text)
                .accessibilityIdentifier("PairingFailureText")
        }
        if model.canAddCertificate {
            Section {
                Text("If your gateway asks for a client certificate, add it and try again.")
                Button("Add certificate (.p12)") { showCertificateImporter = true }
                    .frame(minHeight: 44)
                    .accessibilityIdentifier("PairingCertificateButton")
                if let certificateProblem {
                    Text(certificateProblem)
                        .foregroundStyle(ForkColor.tone(.error))
                }
            }
        }
    }
}

/// Presents the scanner, then the pairing sheet for the code it read. `fixedServerId` names the server the pairing is
/// for, when it is started from that server's screen. `onPaired` runs once a pairing is saved.
struct PairingEntryModifier: ViewModifier {
    @Binding var isPresented: Bool
    let fixedServerId: UUID?
    let onPaired: (UUID) -> Void

    @State private var scanned: PairingCode?
    @State private var flow: PairingFlowModel?

    func body(content: Content) -> some View {
        content
            .sheet(isPresented: $isPresented, onDismiss: presentFlow) {
                PairingScanSheet { code in scanned = code }
            }
            .sheet(item: $flow) { model in
                PairingFlowView(model: model) { id in
                    flow = nil
                    onPaired(id)
                }
            }
    }

    /// The scanner closes before the pairing sheet opens, because one sheet cannot open over another.
    private func presentFlow() {
        guard let code = scanned else { return }
        scanned = nil
        flow = PairingFlowModel(code: code, writer: ForkProcessModel.shared, fixedServerId: fixedServerId)
    }
}

extension View {
    /// See `PairingEntryModifier`.
    func pairingEntry(isPresented: Binding<Bool>, fixedServerId: UUID? = nil, onPaired: @escaping (UUID) -> Void) -> some View {
        modifier(PairingEntryModifier(isPresented: isPresented, fixedServerId: fixedServerId, onPaired: onPaired))
    }
}
