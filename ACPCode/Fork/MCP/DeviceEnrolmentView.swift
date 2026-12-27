import SwiftUI
import UIKit
import ACPClient

// "Approve with this iPhone" (D-163). The person makes a key on this iPhone, copies its public key to the Mac,
// and enrols it there with the gateway's own command. The Mac is the only place enrolment can happen.

@MainActor
final class DeviceEnrolmentModel: ObservableObject {
    @Published var gatewayID: String
    /// The device id typed by the person. Used only when the gateway does not report one.
    @Published var typedDeviceID: String
    /// The device id the gateway reported for this device (`_acpcode/device/key`).
    @Published private(set) var reportedDevice: String?
    @Published private(set) var publicPEM: String?
    @Published private(set) var approval: DeviceApprovalState = .unknown
    /// Shown with the key's buttons.
    @Published var message: String?
    /// Why a paste or a save did nothing, shown with the ids.
    @Published private(set) var idsMessage: String?
    /// The ids kept on this device, or nil.
    @Published private(set) var savedPins: DeviceApprovalPins?

    let serverId: UUID
    private let keys: DeviceKeyStore
    private let defaults: UserDefaults

    init(serverId: UUID, keys: DeviceKeyStore = KeychainDeviceKeyStore(), defaults: UserDefaults = .standard) {
        self.serverId = serverId
        self.keys = keys
        self.defaults = defaults
        gatewayID = ""
        typedDeviceID = ""
        reload()
    }

    /// The device id that is used: the reported one, else the typed one.
    var deviceID: String {
        reportedDevice ?? typedDeviceID.trimmingCharacters(in: .whitespaces)
    }

    /// The gateway id as it will be saved: spaces removed and lower case.
    var normalizedGatewayID: String { DeviceApprovalPins.normalizedGatewayID(gatewayID) }

    /// The command the person runs on the Mac.
    var enrolCommand: String {
        "acpcode-gateway --config CONFIG_FILE enrol-device \(deviceID.isEmpty ? "DEVICE_ID" : deviceID)"
    }

    /// A plain sentence for the first id that is wrong, or nil.
    var idsProblem: String? {
        if !normalizedGatewayID.isEmpty, !GatewayDeviceSignature.isGatewayID(normalizedGatewayID) {
            if normalizedGatewayID.count == 64, normalizedGatewayID.allSatisfy(\.isHexDigit) {
                return "That is the key's fingerprint. Copy the gateway id, the shorter one on the last line."
            }
            return "The gateway id is 32 letters and digits, from the enrol-device output."
        }
        if reportedDevice == nil, !typedDeviceID.isEmpty, !GatewayDeviceSignature.isDeviceID(deviceID) {
            return "The device id uses letters, digits, dots, dashes and underscores, up to 64 characters."
        }
        return nil
    }

    var canSaveIDs: Bool {
        GatewayDeviceSignature.isGatewayID(normalizedGatewayID) && GatewayDeviceSignature.isDeviceID(deviceID)
    }

    /// True once the gateway id is saved on this iPhone. A change cannot be signed before that.
    var hasSavedIDs: Bool { savedPins != nil }

    /// True when the ids on screen are the saved ones, so there is nothing left to save.
    var idsAreSaved: Bool {
        canSaveIDs && savedPins == DeviceApprovalPins(gatewayID: normalizedGatewayID, deviceID: deviceID)
    }

    /// True when setup is finished: the gateway has this key and the ids are saved.
    var isDone: Bool {
        if case .enrolled = approval { return idsAreSaved }
        return false
    }

    /// What the ids on screen lead to, in one sentence. nil while the gateway id is empty or wrong.
    var idsResult: String? {
        guard GatewayDeviceSignature.isGatewayID(normalizedGatewayID) else { return nil }
        guard idsAreSaved else {
            return deviceID.isEmpty ? "The gateway has not sent this device's id. Type it above, then save." : nil
        }
        switch approval {
        case .enrolled: return "Done. \(DeviceWords.Here) can approve changes."
        case .noKey: return "Gateway id saved. Make a key next (step 1)."
        case .notEnrolled: return "Gateway id saved. The gateway does not have this key yet: run the command in step 2."
        case .keyMismatch: return "Gateway id saved, but the gateway has a different key. See Status above."
        case .unknown: return "Gateway id saved."
        case .unreachable: return "Gateway id saved. The gateway could not be asked about the key."
        }
    }

    /// Fills the gateway id from the clipboard and saves it.
    func pasteGatewayID(_ text: String? = UIPasteboard.general.string) {
        guard let text, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            idsMessage = "Nothing to paste. Copy the gateway id from the Mac first."
            return
        }
        gatewayID = DeviceApprovalPins.normalizedGatewayID(text)
        gatewayIDChanged()
    }

    /// Saves a complete gateway id at once, however it was entered, so pasting it is enough. A device id that
    /// the person has to type is saved with the button, because a half-typed one looks complete.
    func gatewayIDChanged() {
        idsMessage = nil
        if reportedDevice != nil, canSaveIDs, !idsAreSaved { saveIDs() }
    }

    /// Saves the two ids, which are not secret, for this server.
    func saveIDs() {
        guard canSaveIDs else {
            idsMessage = idsProblem ?? "Type the gateway id from the enrol-device output."
            return
        }
        let pins = DeviceApprovalPins(gatewayID: normalizedGatewayID, deviceID: deviceID)
        pins.save(serverId: serverId, defaults: defaults)
        savedPins = pins
        if gatewayID != pins.gatewayID { gatewayID = pins.gatewayID }
        idsMessage = nil
    }

    /// Reads the key and ids from the device again. Pairing writes them while this screen is open.
    func reload() {
        let pins = DeviceApprovalPins.load(serverId: serverId, defaults: defaults)
        savedPins = pins
        gatewayID = pins?.gatewayID ?? ""
        typedDeviceID = pins?.deviceID ?? ""
        reportedDevice = DeviceApprovalPins.reportedDevice(serverId: serverId, defaults: defaults)
        publicPEM = Self.readPEM(keys: keys, serverId: serverId)
        approval = .unknown
        message = nil
        idsMessage = nil
    }

    /// Makes a new key. An earlier key stops being able to approve anything.
    func makeKey() {
        do {
            let key = try keys.makeKey(serverId: serverId)
            publicPEM = DeviceKeyFormat.pem(spki: key.publicKeyDER)
            approval = .notEnrolled
            message = "Made a key on \(DeviceWords.here). Copy it to the Mac next."
        } catch {
            message = "\(DeviceWords.Here) cannot make an approval key. Check that a passcode is set."
        }
    }

    /// Reads whether the gateway has this key, and keeps the device id it reports.
    func refresh(client: GatewayClient?) async {
        let local = try? keys.key(serverId: serverId)
        guard let client else {
            approval = .unreachable("Not connected to the gateway.")
            return
        }
        do {
            let status = try await client.deviceKeyStatus()
            DeviceApprovalPins.adoptReportedDevice(status.device, serverId: serverId, defaults: defaults)
            reportedDevice = DeviceApprovalPins.reportedDevice(serverId: serverId, defaults: defaults)
            savedPins = DeviceApprovalPins.load(serverId: serverId, defaults: defaults)
            // An id pasted before the gateway answered is saved now.
            if reportedDevice != nil, canSaveIDs, !idsAreSaved { saveIDs() }
            approval = GatewayMCPAdminModel.approvalState(local: local.map { DeviceKeyFormat.fingerprint(spki: $0.publicKeyDER) },
                                                          gateway: status)
        } catch {
            approval = .unreachable(GatewayMCPAdminError.sentence(for: error))
        }
    }

    func copyPublicKey() {
        guard let publicPEM else { return }
        UIPasteboard.general.string = publicPEM
        message = "Copied the public key. It is not secret."
    }

    private static func readPEM(keys: DeviceKeyStore, serverId: UUID) -> String? {
        guard let key = try? keys.key(serverId: serverId) else { return nil }
        return DeviceKeyFormat.pem(spki: key.publicKeyDER)
    }
}

struct DeviceEnrolmentView: View {
    @StateObject private var model: DeviceEnrolmentModel
    let clientProvider: () -> GatewayClient?
    private let serverId: UUID
    @State private var confirmNewKey = false
    @State private var showPairing = false
    @State private var pairings = 0
    @Environment(\.scenePhase) private var scenePhase

    init(serverId: UUID, clientProvider: @escaping () -> GatewayClient?) {
        _model = StateObject(wrappedValue: DeviceEnrolmentModel(serverId: serverId))
        self.serverId = serverId
        self.clientProvider = clientProvider
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                statusCard
                pairAgainCard
                // Older gateways have no pairing. Their steps stay here, under a disclosure, for them.
                DisclosureGroup("Set up by hand (gateways without pairing)") {
                    VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                        stepsCard
                        idsCard
                    }
                    .padding(.top, ForkSpacing.s8)
                }
                .accessibilityIdentifier("deviceEnrolmentByHand")
            }
            .padding(ForkSpacing.s16)
        }
        .pairingEntry(isPresented: $showPairing, fixedServerId: serverId) { _ in
            // The pairing wrote a new key and new ids. Read them, and ask the gateway again.
            model.reload()
            pairings += 1
        }
        .navigationTitle("Approve with \(DeviceWords.here)")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: pairings) {
            // The key is enrolled on the Mac while this screen is open, so ask again until setup is done.
            while !Task.isCancelled {
                await model.refresh(client: clientProvider())
                if model.isDone { break }
                try? await Task.sleep(for: .seconds(5))
            }
        }
        .onChange(of: scenePhase) { _, phase in
            // Back from the Mac: the key may be enrolled by now.
            if phase == .active { Task { await model.refresh(client: clientProvider()) } }
        }
        .confirmationDialog("Make a new key?", isPresented: $confirmNewKey, titleVisibility: .visible) {
            Button("Make a new key", role: .destructive) { model.makeKey() }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("\(DeviceWords.Here) cannot approve anything until the new key is set up on the Mac.")
        }
    }

    private var statusCard: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Status").font(ForkType.sectionHeader)
            Text(statusText)
                .font(ForkType.rowMeta)
                .accessibilityIdentifier("deviceEnrolmentStatus")
            if model.publicPEM == nil {
                Button("Make key") { model.makeKey() }
                    .buttonStyle(.forkPrimary)
                    .accessibilityIdentifier("deviceMakeKey")
            } else {
                HStack {
                    Button("Copy public key") { model.copyPublicKey() }
                        .buttonStyle(.forkPrimary)
                        .accessibilityIdentifier("deviceCopyKey")
                    Button("Make a new key") { confirmNewKey = true }
                        .buttonStyle(.forkSecondary)
                        .accessibilityIdentifier("deviceMakeKey")
                }
                Text("Making a new key stops the old one from approving anything.")
                    .font(.caption)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            if let message = model.message {
                Text(message)
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("deviceEnrolmentMessage")
            }
        }
        .padding(ForkSpacing.s16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .forkCard()
    }

    /// The first offer: pairing does the whole setup, so the steps below are for older gateways only.
    private var pairAgainCard: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Pair with your Mac").font(ForkType.sectionHeader)
            Text("Pairing sets up this approval in one step: run pair on your Mac, then scan its code here. A gateway paired this way needs no steps by hand.")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            Button("Pair with your Mac") { showPairing = true }
                .buttonStyle(.forkPrimary)
                .accessibilityIdentifier("deviceEnrolmentPairAgain")
        }
        .padding(ForkSpacing.s16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .forkCard()
    }

    private var stepsCard: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Steps").font(ForkType.sectionHeader)
            Text("1. Make a key here, then copy the public key.")
            Text("2. On the Mac, run the command below. Paste the public key as its input.")
            Text("3. Copy the gateway id the command prints, and paste it below. It is saved at once.")
            Text("4. The line under the id says Done.")
            Text("The public key is not secret. The private key never leaves \(DeviceWords.here).")
                .font(.caption)
                .foregroundStyle(ForkColor.textSecondary)
            if model.publicPEM != nil {
                Text("Command on the Mac").font(ForkType.sectionHeader).padding(.top, ForkSpacing.s8)
                Text(model.enrolCommand)
                    .font(.system(.footnote, design: .monospaced))
                    .textSelection(.enabled)
                    .padding(ForkSpacing.s12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(ForkColor.card, in: RoundedRectangle(cornerRadius: ForkLayout.buttonRadius))
                    .accessibilityIdentifier("deviceEnrolCommand")
            }
        }
        .padding(ForkSpacing.s16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .forkCard()
    }

    private var idsCard: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Ids").font(ForkType.sectionHeader)
            Text("The gateway id is printed by the enrol-device command. Copy it from the Mac, then paste it here. Neither id is secret.")
                .font(.caption)
                .foregroundStyle(ForkColor.textSecondary)
            HStack {
                TextField("Gateway id (32 characters)", text: $model.gatewayID)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .font(.system(.body, design: .monospaced))
                    .frame(minHeight: 44)
                    .onChange(of: model.gatewayID) { model.gatewayIDChanged() }
                    .accessibilityIdentifier("deviceGatewayID")
                Button("Paste") { model.pasteGatewayID() }
                    .buttonStyle(.forkSecondary)
                    .accessibilityIdentifier("deviceGatewayIDPaste")
            }
            if model.reportedDevice != nil {
                Text("Device id: \(model.deviceID). The gateway reported it.")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("deviceReportedID")
            } else {
                TextField("Device id (only if the gateway does not send it)", text: $model.typedDeviceID)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .frame(minHeight: 44)
                    .accessibilityIdentifier("deviceDeviceID")
            }
            if let problem = model.idsMessage ?? model.idsProblem {
                Text(problem)
                    .font(.footnote)
                    .foregroundStyle(ForkColor.tone(.error))
                    .accessibilityIdentifier("deviceIDsProblem")
            } else if let result = model.idsResult {
                Label(result, systemImage: model.isDone ? "checkmark.circle.fill" : "info.circle")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(model.isDone ? ForkColor.tone(.ok) : ForkColor.textPrimary)
                    .accessibilityIdentifier("deviceIDsResult")
            }
            if model.reportedDevice == nil, !model.idsAreSaved {
                Button("Save ids") { model.saveIDs() }
                    .buttonStyle(.forkPrimary)
                    .disabled(!model.canSaveIDs)
                    .accessibilityIdentifier("deviceSaveIDs")
            }
        }
        .padding(ForkSpacing.s16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .forkCard()
    }

    private var statusText: String {
        switch model.approval {
        case .unknown: return "Checking..."
        case .noKey: return "No key yet. Make one to start."
        case .notEnrolled: return "Key made. The gateway does not have it yet."
        case .enrolled:
            return model.hasSavedIDs
                ? "Set up. \(DeviceWords.Here) can approve changes."
                : "The gateway has this key. Paste the gateway id below."
        case .keyMismatch: return "The gateway has a different key for \(DeviceWords.here). Make a new key and enrol it."
        case .unreachable(let text): return text
        }
    }
}
