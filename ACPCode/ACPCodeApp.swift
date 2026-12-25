import SwiftUI


@main
struct ACPCodeApp: App {
#if os(iOS)
    @UIApplicationDelegateAdaptor(ACPCodeAppDelegate.self) private var appDelegate
#endif
    init() {
        // One process-wide AppViewModel, created at launch. The root view and the App Intents use this instance.
        _ = ForkProcessModel.shared
        // Files the person opened in an earlier run do not stay on the phone (FR-86, D-166).
        FileDownloader.clearAtLaunchOnce()
    }
    let persistenceController = PersistenceController.shared

    var body: some Scene {
        WindowGroup {
            rootView
        }
#if os(macOS) || targetEnvironment(macCatalyst)
        .commands {
            PromptComposerCommands()
        }
#endif
#if os(macOS)
        WindowGroup("Session", id: SessionWindowStore.windowId, for: String.self) { value in
            if let sessionKey = value.wrappedValue {
                SessionDetailWindowHost(sessionKey: sessionKey)
                    .environment(\.managedObjectContext, persistenceController.container.viewContext)
            } else {
                ContentUnavailableView("Session unavailable", systemImage: "exclamationmark.triangle")
            }
        }
#endif
    }

    @ViewBuilder
    private var rootView: some View {
#if DEBUG
        if ProductivityGalleryView.requested {
            ProductivityGalleryView()
        } else {
            contentView
        }
#else
        contentView
#endif
    }

    private var contentView: some View {
        ContentView()
            .environment(\.managedObjectContext, persistenceController.container.viewContext)
    }
}
