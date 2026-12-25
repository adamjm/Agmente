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
    @Published var message: String?

    let serverId: UUID
    private let keys: DeviceKeyStore
    private let defaults: UserDefaults

    init(serverId: UUID, keys: DeviceKeyStore = KeychainDeviceKeyStore(), defaults: UserDefaults = .standard) {
        self.serverId = serverId
        self.keys = keys
        self.defaults = defaults
        let pins = DeviceApprovalPins.load(serverId: serverId, defaults: defaults)
        gatewayID = pins?.gatewayID ?? ""
        typedDeviceID = pins?.deviceID ?? ""
        reportedDevice = DeviceApprovalPins.reportedDevice(serverId: serverId, defaults: defaults)
        publicPEM = Self.readPEM(keys: keys, serverId: serverId)
    }

    /// The device id that is used: the reported one, else the typed one.
    var deviceID: String {
        reportedDevice ?? typedDeviceID.trimmingCharacters(in: .whitespaces)
    }

    /// The gateway id as it will be saved: spaces removed and lower case.
    var normalizedGatewayID: String { DeviceApprovalPins.normalizedGatewayID(gatewayID) }

    /// The command the person runs on the Mac.
    var enrolCommand: String {
        "acpcode-gateway --config <file> enrol-device \(deviceID.isEmpty ? "<device-id>" : deviceID)"
    }

    /// A plain sentence for the first id that is wrong, or nil.
    var idsProblem: String? {
        if !normalizedGatewayID.isEmpty, !GatewayDeviceSignature.isGatewayID(normalizedGatewayID) {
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
    var hasSavedIDs: Bool { DeviceApprovalPins.load(serverId: serverId, defaults: defaults) != nil }

    /// Fills the gateway id from the clipboard, cleaned the same way as a typed one.
    func pasteGatewayID() {
        guard let text = UIPasteboard.general.string else {
            message = "Nothing to paste. Copy the gateway id from the Mac first."
            return
        }
        gatewayID = DeviceApprovalPins.normalizedGatewayID(text)
        message = nil
    }

    /// Saves the two ids, which are not secret, for this server.
    func saveIDs() {
        guard canSaveIDs else {
            message = idsProblem ?? "Type the gateway id from the enrol-device output."
            return
        }
        DeviceApprovalPins(gatewayID: normalizedGatewayID, deviceID: deviceID).save(serverId: serverId, defaults: defaults)
        gatewayID = normalizedGatewayID
        message = "Saved these ids on \(DeviceWords.here)."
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
    @State private var confirmNewKey = false
    @Environment(\.scenePhase) private var scenePhase

    init(serverId: UUID, clientProvider: @escaping () -> GatewayClient?) {
        _model = StateObject(wrappedValue: DeviceEnrolmentModel(serverId: serverId))
        self.clientProvider = clientProvider
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                statusCard
                stepsCard
                idsCard
                if let message = model.message {
                    Text(message)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("deviceEnrolmentMessage")
                }
            }
            .padding(ForkSpacing.s16)
        }
        .navigationTitle("Approve with \(DeviceWords.here)")
        .navigationBarTitleDisplayMode(.inline)
        .task { await model.refresh(client: clientProvider()) }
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
            Text("3. Paste the gateway id the command prints, below.")
            Text("4. Come back here. The status changes to Set up.")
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
            if let problem = model.idsProblem {
                Text(problem).font(.caption).foregroundStyle(ForkColor.tone(.error))
            }
            Button("Save ids") { model.saveIDs() }
                .buttonStyle(.forkPrimary)
                .disabled(!model.canSaveIDs)
                .accessibilityIdentifier("deviceSaveIDs")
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
                : "The gateway has this key. Paste the gateway id below and save it."
        case .keyMismatch: return "The gateway has a different key for \(DeviceWords.here). Make a new key and enrol it."
        case .unreachable(let text): return text
        }
    }
}
