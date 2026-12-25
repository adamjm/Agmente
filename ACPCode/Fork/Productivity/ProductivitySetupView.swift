import SwiftUI
#if os(macOS)
import AppKit
#else
import UIKit
#endif
import ACPClient

/// What "Check again" found.
enum ProductivityCheckResult: Equatable {
    /// The gateway answered, with this state.
    case answered(GatewayProductivityState)
    /// No answer: not the same as off.
    case unreachable
    /// The person moved to another server meanwhile: nothing to say about this one.
    case serverChanged
}

/// What to show for each Productivity state, and the words of the setup screen (28.3). Pure, so the tests check
/// the rules and the copy without a view.
enum ProductivitySetupModel {
    enum Screen: Equatable {
        /// Productivity is off: the setup screen.
        case setup
        /// Productivity is on: Today, with no tap.
        case today
        /// Unknown: no workspace screen at all (an older gateway).
        case none
    }

    enum TabAction: Equatable {
        case hide
        case show
    }

    static let title = "Productivity is off"
    static let purpose = "Productivity brings today's calendar, tasks and mail into one place, and runs routines on a schedule."
    static let reason = "You turn it on from the gateway machine, because the setup decides which programs can run there."
    static let commandLabel = "Run this on the gateway machine:"
    /// Capitals mark what to replace. Angle brackets would be redirections if the line is pasted as it is.
    static let command = "acpcode-gateway --config CONFIG_FILE productivity setup --model-url MODEL_SERVER_ADDRESS"
    static let commandNote = "Replace the words in capitals. A model server address looks like http://localhost:8000/v1. If the command is not found, use the full path of the gateway program."
    static let afterCommand = "When it finishes, restart the gateway and come back here."
    static let copyTitle = "Copy command"
    static let copiedTitle = "Copied"
    static let checkTitle = "Check again"
    static let checkingTitle = "Checking"
    static let stillOff = "Still off. Restart the gateway if you have run the command."
    static let unreachable = "Can't reach the gateway. Check that it is running, then try again."
    static let hideTitle = "Hide this tab"
    static let showTitle = "Show the tab"
    static let hideNote = "Settings brings it back. It also comes back by itself when Productivity is turned on."
    static let settingsTitle = "Productivity"
    static let settingsOn = "On"
    static let settingsOff = "Off"
    static let settingsUpdate = "Update the gateway"

    /// The screen for a state. Off is the setup screen; On is Today; Unknown has none.
    static func screen(for state: GatewayProductivityState) -> Screen {
        switch state {
        case .off: return .setup
        case .on: return .today
        case .unknown: return .none
        }
    }

    /// Hide when the tab is shown, show when the device hid it.
    static func tabAction(hidden: Bool) -> TabAction {
        hidden ? .show : .hide
    }

    /// The Settings row's detail. Off opens the setup screen; On and "Update the gateway" are plain rows.
    static func settingsDetail(for state: GatewayProductivityState) -> String {
        switch state {
        case .on: return settingsOn
        case .off: return settingsOff
        case .unknown: return settingsUpdate
        }
    }

    /// Only an off gateway has a screen to open from Settings.
    static func settingsOpensScreen(for state: GatewayProductivityState) -> Bool {
        state == .off
    }

    /// The line under the button after a check: still off, or no answer.
    static func message(after result: ProductivityCheckResult) -> String? {
        switch result {
        case .answered(.off): return stillOff
        case .unreachable: return unreachable
        case .answered, .serverChanged: return nil
        }
    }
}

/// The "Productivity is off" screen (28.3). It sends nothing to the gateway except the reconnect of "Check again".
struct ProductivitySetupView: View {
    /// The current state of the selected gateway.
    let state: GatewayProductivityState
    /// Whether this device hid the tab for the gateway.
    let hidden: Bool
    /// Reconnects to the selected gateway and says what it answered.
    let checkAgain: () async -> ProductivityCheckResult
    /// Hides (false to show) the tab for the gateway on this device.
    let setHidden: (Bool) -> Void

    @State private var checking = false
    @State private var checkMessage: String?
    @State private var copied = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                if ProductivitySetupModel.screen(for: state) == .today {
                    Text("Productivity is on.")
                        .font(ForkType.screenTitle)
                        .accessibilityAddTraits(.isHeader)
                    Text("Open the Productivity tab to see today.")
                        .font(.body)
                        .foregroundStyle(ForkColor.textSecondary)
                } else {
                    setupContent
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(ForkSpacing.s16)
            .readableColumn()
        }
        .background(ForkColor.page.ignoresSafeArea())
        .accessibilityIdentifier("productivitySetupScreen")
        .onChange(of: state) { _, newValue in
            // The gateway turned on while the screen is open: the message from an earlier check no longer applies.
            if newValue != .off { checkMessage = nil }
        }
    }

    @ViewBuilder
    private var setupContent: some View {
        Text(ProductivitySetupModel.title)
            .font(ForkType.screenTitle)
            .accessibilityAddTraits(.isHeader)
            .accessibilityIdentifier("productivitySetupTitle")
        Text(ProductivitySetupModel.purpose)
            .font(.body)
        Text(ProductivitySetupModel.reason)
            .font(.body)
            .foregroundStyle(ForkColor.textSecondary)

        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text(ProductivitySetupModel.commandLabel)
                .font(ForkType.rowTitle)
            Text(ProductivitySetupModel.command)
                .font(.system(.callout, design: .monospaced))
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(ForkSpacing.s12)
                .background(ForkColor.card, in: RoundedRectangle(cornerRadius: ForkLayout.buttonRadius, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: ForkLayout.buttonRadius, style: .continuous).strokeBorder(ForkColor.border, lineWidth: 1))
                .accessibilityLabel("Command")
                .accessibilityValue(ProductivitySetupModel.command)
                .accessibilityIdentifier("productivitySetupCommand")
            Text(ProductivitySetupModel.commandNote)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
            Button {
                copyCommand()
            } label: {
                Label(copied ? ProductivitySetupModel.copiedTitle : ProductivitySetupModel.copyTitle,
                      systemImage: copied ? "checkmark" : "doc.on.doc")
            }
            .buttonStyle(.forkSecondary)
            .accessibilityHint("Copies the command to the clipboard")
            .accessibilityIdentifier("productivitySetupCopy")
        }

        Text(ProductivitySetupModel.afterCommand)
            .font(.body)

        Button {
            Task { await check() }
        } label: {
            HStack(spacing: ForkSpacing.s8) {
                if checking {
                    ProgressView()
                        .accessibilityHidden(true)
                }
                Text(checking ? ProductivitySetupModel.checkingTitle : ProductivitySetupModel.checkTitle)
            }
        }
        .buttonStyle(.forkPrimary)
        .disabled(checking)
        .accessibilityIdentifier("productivitySetupCheck")

        if let checkMessage {
            Text(checkMessage)
                .font(.body)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityIdentifier("productivitySetupStillOff")
        }

        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Button {
                setHidden(ProductivitySetupModel.tabAction(hidden: hidden) == .hide)
            } label: {
                Text(hidden ? ProductivitySetupModel.showTitle : ProductivitySetupModel.hideTitle)
            }
            .buttonStyle(.forkSecondary)
            .accessibilityIdentifier(hidden ? "productivitySetupShow" : "productivitySetupHide")
            Text(ProductivitySetupModel.hideNote)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
    }

    private func check() async {
        checking = true
        checkMessage = nil
        let result = await checkAgain()
        checking = false
        checkMessage = ProductivitySetupModel.message(after: result)
    }

    private func copyCommand() {
#if os(macOS)
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(ProductivitySetupModel.command, forType: .string)
#else
        UIPasteboard.general.string = ProductivitySetupModel.command
#endif
        copied = true
        Task {
            try? await Task.sleep(nanoseconds: 2_000_000_000)
            copied = false
        }
    }
}

/// The setup screen as a Settings destination. It reads the model on each change, so "Show the tab" and a turned-on
/// gateway update the screen it was pushed from.
struct ProductivitySetupScreen: View {
    @ObservedObject var model: AppViewModel

    var body: some View {
        ProductivitySetupView(
            state: model.selectedGatewayProductivityState,
            hidden: model.selectedProductivityTabHidden,
            checkAgain: { await model.checkProductivityAgain() },
            setHidden: { model.setSelectedProductivityTabHidden($0) }
        )
        .navigationTitle(ProductivitySetupModel.settingsTitle)
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
    }
}
