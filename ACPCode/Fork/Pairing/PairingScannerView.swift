import SwiftUI
import AVFoundation

/// The sheet that reads a pairing code (FR-104, stage 3 of the simplification plan). Camera access is asked for
/// only after the person taps "Scan code". The clipboard is read only through the system paste button. A good
/// code shows the host and the name, and "Continue" hands the code to the pairing sheet, which does the rest.
struct PairingScanSheet: View {
    /// Called once with a code the person has confirmed. The pairing sheet then connects and saves.
    let onFinish: (PairingCode) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var phase: Phase = .ready
    @State private var problem: String?
    @State private var pasteText = ""
    @State private var confirmed: PairingCode?

    enum Phase: Equatable {
        case ready
        case scanning
        case denied
        case noCamera
        case confirm
    }

    var body: some View {
        NavigationStack {
            Form {
                switch phase {
                case .ready: readySection
                case .scanning: scanningSection
                case .denied: deniedSection
                case .noCamera: noCameraSection
                case .confirm: confirmSection
                }
                if phase != .confirm {
                    pasteSection
                }
            }
            .navigationTitle("Pair with your computer")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                        .accessibilityIdentifier("PairingCancelButton")
                }
            }
        }
    }

    // MARK: Sections

    private var readySection: some View {
        Section {
            ForEach(PairingHelp.steps, id: \.self) { step in
                Text(step)
                    .font(.body)
            }
            Text(PairingHelp.command)
                .font(.footnote.monospaced())
                .textSelection(.enabled)
                .accessibilityIdentifier("PairingCommandText")
            Button {
                startScanning()
            } label: {
                Label("Scan code", systemImage: "qrcode.viewfinder")
            }
            .frame(minHeight: 44)
            .accessibilityIdentifier("ScanCodeButton")
        }
    }

    private var scanningSection: some View {
        Section {
            #if os(iOS)
            PairingCameraView { value in
                readCode(value)
            }
            .frame(height: 320)
            .accessibilityLabel("Camera. Point it at the pairing code.")
            #else
            Text("Scanning is not available on this device.")
            #endif
            if let problem {
                Text(problem)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("PairingProblemText")
            }
        }
    }

    private var deniedSection: some View {
        Section {
            Text("ACP Code cannot use the camera. Allow it in Settings, or paste the code below.")
            #if os(iOS)
            Button("Open Settings") {
                if let url = URL(string: UIApplication.openSettingsURLString) {
                    UIApplication.shared.open(url)
                }
            }
            .frame(minHeight: 44)
            #endif
        }
    }

    private var noCameraSection: some View {
        Section {
            Text("This device has no camera. Paste the code below.")
        }
    }

    private var confirmSection: some View {
        Section {
            if let confirmed {
                LabeledContent("Host") {
                    Text(confirmed.host)
                        .textSelection(.enabled)
                        .accessibilityIdentifier("PairingHostText")
                }
                LabeledContent("Name") {
                    Text(confirmed.name ?? confirmed.host)
                }
                Text("\(DeviceWords.Here) will be able to run agents on your computer and approve what they do.")
                    .font(.body)
                    .accessibilityIdentifier("PairingWarningText")
            }
            Button {
                if let confirmed {
                    onFinish(confirmed)
                    dismiss()
                }
            } label: {
                Text("Continue")
                    .frame(maxWidth: .infinity, minHeight: 44)
            }
            .accessibilityIdentifier("PairingContinueButton")
            Button("Scan or paste again") {
                confirmed = nil
                problem = nil
                phase = .ready
            }
            .frame(minHeight: 44)
        }
    }

    private var pasteSection: some View {
        Section {
            TextField("Paste code", text: $pasteText, axis: .vertical)
                .font(.footnote.monospaced())
                .textInputAutocapitalization(.never)
                .disableAutocorrection(true)
                .lineLimit(1...4)
                .accessibilityLabel("Paste code")
                .accessibilityIdentifier("PairingPasteField")
            #if os(iOS)
            PasteButton(payloadType: String.self) { strings in
                guard let text = strings.first else { return }
                Task { @MainActor in
                    pasteText = text
                    readCode(text)
                }
            }
            .accessibilityIdentifier("PairingPasteButton")
            #endif
            Button("Check code") {
                readCode(pasteText)
            }
            .disabled(pasteText.isEmpty)
            .frame(minHeight: 44)
            .accessibilityIdentifier("PairingCheckButton")
        } footer: {
            if let problem, phase != .scanning {
                Text(problem)
                    .foregroundStyle(.orange)
            }
        }
    }

    // MARK: Actions

    private func startScanning() {
        problem = nil
        #if os(iOS)
        guard AVCaptureDevice.default(for: .video) != nil else {
            phase = .noCamera
            return
        }
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized:
            phase = .scanning
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { granted in
                Task { @MainActor in
                    phase = granted ? .scanning : .denied
                }
            }
        case .denied, .restricted:
            phase = .denied
        @unknown default:
            phase = .denied
        }
        #else
        phase = .noCamera
        #endif
    }

    /// Reads one value from the camera or the paste field. A good code moves to the confirmation page;
    /// a bad one keeps the current view and says why, with the code itself never shown.
    private func readCode(_ value: String) {
        switch PairingCode.parse(value) {
        case .success(let code):
            confirmed = code
            problem = nil
            phase = .confirm
        case .failure(let error):
            problem = error.message
        }
    }
}

#if os(iOS)
/// The camera preview. It reads QR codes only.
struct PairingCameraView: UIViewControllerRepresentable {
    let onValue: (String) -> Void

    func makeUIViewController(context: Context) -> PairingCameraController {
        let controller = PairingCameraController()
        controller.onValue = onValue
        return controller
    }

    func updateUIViewController(_ controller: PairingCameraController, context: Context) {
        controller.onValue = onValue
    }

    static func dismantleUIViewController(_ controller: PairingCameraController, coordinator: ()) {
        controller.stop()
    }
}

final class PairingCameraController: UIViewController, AVCaptureMetadataOutputObjectsDelegate {
    var onValue: ((String) -> Void)?
    private let session = AVCaptureSession()
    private var lastValue: String?
    private var lastValueAt = Date.distantPast

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device),
              session.canAddInput(input)
        else { return }
        session.addInput(input)
        let output = AVCaptureMetadataOutput()
        guard session.canAddOutput(output) else { return }
        session.addOutput(output)
        output.setMetadataObjectsDelegate(self, queue: .main)
        if output.availableMetadataObjectTypes.contains(.qr) {
            output.metadataObjectTypes = [.qr]
        }
        let preview = AVCaptureVideoPreviewLayer(session: session)
        preview.videoGravity = .resizeAspectFill
        preview.frame = view.bounds
        view.layer.addSublayer(preview)
        previewLayer = preview
    }

    private var previewLayer: AVCaptureVideoPreviewLayer?

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        previewLayer?.frame = view.bounds
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        let session = self.session
        DispatchQueue.global(qos: .userInitiated).async {
            if !session.isRunning { session.startRunning() }
        }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        stop()
    }

    func stop() {
        let session = self.session
        DispatchQueue.global(qos: .userInitiated).async {
            if session.isRunning { session.stopRunning() }
        }
    }

    func metadataOutput(
        _ output: AVCaptureMetadataOutput,
        didOutput metadataObjects: [AVMetadataObject],
        from connection: AVCaptureConnection
    ) {
        guard let code = metadataObjects.first as? AVMetadataMachineReadableCodeObject,
              code.type == .qr,
              let value = code.stringValue
        else { return }
        // The camera reports the same code many times a second. Pass it on at most twice a second.
        let now = Date()
        if value == lastValue, now.timeIntervalSince(lastValueAt) < 0.5 { return }
        lastValue = value
        lastValueAt = now
        onValue?(value)
    }
}
#endif

/// The steps on the phone to pair it. Plain words.
enum PairingHelp {
    static let command = "acpcode-gateway pair"
    static let steps = [
        "On your Mac, open Terminal and run this command. It shows a QR code and a text code, which work once and expire after five minutes.",
        "Tap Scan code, then point the camera at the QR code. You can also paste the text of the code.",
        "Check that the six digits on your Mac and here are the same, then type yes on your Mac.",
    ]
}
