import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// The pure rules and copy of the "Productivity is off" screen (28.3).
final class ProductivitySetupTests: XCTestCase {
    func testOffShowsTheSetupScreenOnShowsTodayAndUnknownShowsNothing() {
        XCTAssertEqual(ProductivitySetupModel.screen(for: .off), .setup)
        XCTAssertEqual(ProductivitySetupModel.screen(for: .on), .today)
        XCTAssertEqual(ProductivitySetupModel.screen(for: .unknown), .none)
    }

    func testTheTabActionIsHideWhenShownAndShowWhenHidden() {
        XCTAssertEqual(ProductivitySetupModel.tabAction(hidden: false), .hide)
        XCTAssertEqual(ProductivitySetupModel.tabAction(hidden: true), .show)
    }

    func testTheSettingsDetailNamesEachState() {
        XCTAssertEqual(ProductivitySetupModel.settingsDetail(for: .on), "On")
        XCTAssertEqual(ProductivitySetupModel.settingsDetail(for: .off), "Off")
        XCTAssertEqual(ProductivitySetupModel.settingsDetail(for: .unknown), "Update the gateway")
    }

    func testOnlyAnOffGatewayOpensTheSetupScreenFromSettings() {
        XCTAssertTrue(ProductivitySetupModel.settingsOpensScreen(for: .off))
        XCTAssertFalse(ProductivitySetupModel.settingsOpensScreen(for: .on))
        XCTAssertFalse(ProductivitySetupModel.settingsOpensScreen(for: .unknown))
    }

    func testACheckSaysStillOffOnlyWhenTheGatewayAnsweredOff() {
        XCTAssertEqual(ProductivitySetupModel.message(after: .answered(.off)),
                       "Still off. Restart the gateway if you have run the command.")
        XCTAssertNil(ProductivitySetupModel.message(after: .answered(.on)))
        XCTAssertNil(ProductivitySetupModel.message(after: .answered(.unknown)))
        XCTAssertNil(ProductivitySetupModel.message(after: .serverChanged))
        XCTAssertEqual(ProductivitySetupModel.message(after: .unreachable),
                       "Can't reach the gateway. Check that it is running, then try again.")
    }

    /// The saved copy says off, and nothing listens at the address: that is "can't reach", never "still off".
    @MainActor
    func testACheckWithNoGatewayThereIsUnreachableNotStillOff() async throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("setup-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: folder) }
        let model = AppViewModel(
            storage: .inMemory(), defaults: UserDefaults(suiteName: "ProductivitySetupTests.\(UUID().uuidString)")!,
            shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false,
            gatewayInfoCache: GatewayInfoCache(directory: folder)
        )
        model.addServer(name: "Gateway", scheme: "ws", host: "localhost:9", token: "", cfAccessClientId: "",
                        cfAccessClientSecret: "", workingDirectory: "/tmp")
        let parsed = try XCTUnwrap(ACPInitializeParser.parse(result: .object([
            "protocolVersion": .int(1),
            "_meta": .object(["acpcode/gateway": .object([
                "version": .string("1"), "extensions": .array([.string("projects"), .string("sessions")]),
                "productivity": .string("off"),
            ])]),
        ])))
        model.applyInitializeResult(parsed, serverId: try XCTUnwrap(model.selectedServerId))
        XCTAssertEqual(model.selectedGatewayProductivityState, .off)
        let result = await model.checkProductivityAgain()
        XCTAssertEqual(result, .unreachable)
        model.disconnect()
    }

    func testTheCommandIsTheContractText() {
        XCTAssertEqual(ProductivitySetupModel.command, "acpcode-gateway setup")
        // Pasted as it is, the line must not redirect, chain or expand anything.
        XCTAssertNil(ProductivitySetupModel.command.rangeOfCharacter(from: CharacterSet(charactersIn: "<>|&;$`*?()\"'\\")))
    }

    func testTheCopyHasNoEmDashAndNoBlankLines() {
        let lines = [
            ProductivitySetupModel.title, ProductivitySetupModel.purpose, ProductivitySetupModel.reason,
            ProductivitySetupModel.commandLabel, ProductivitySetupModel.afterCommand, ProductivitySetupModel.copyTitle,
            ProductivitySetupModel.copiedTitle, ProductivitySetupModel.checkTitle, ProductivitySetupModel.stillOff, ProductivitySetupModel.unreachable,
            ProductivitySetupModel.hideTitle, ProductivitySetupModel.showTitle, ProductivitySetupModel.hideNote,
            ProductivitySetupModel.settingsUpdate,
        ]
        for line in lines {
            XCTAssertFalse(line.contains("\u{2014}"), "no em dash in: \(line)")
            XCTAssertFalse(line.isEmpty)
        }
    }

    func testTheSetupCopyNamesWhatItGivesAndWhyTheGatewayMachine() {
        XCTAssertEqual(ProductivitySetupModel.title, "Productivity is off")
        XCTAssertTrue(ProductivitySetupModel.purpose.contains("calendar"))
        XCTAssertTrue(ProductivitySetupModel.purpose.contains("routines"))
        XCTAssertTrue(ProductivitySetupModel.reason.hasPrefix("You turn it on from the gateway machine"))
        XCTAssertEqual(ProductivitySetupModel.afterCommand, "Then restart the gateway, and come back here.")
        XCTAssertFalse(ProductivitySetupModel.command.contains("CONFIG_FILE"), "no placeholder is left to fill in")
    }
}
