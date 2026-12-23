import Combine
import Foundation

/// The prompt text being typed. It is its own observable object, so a keystroke redraws only the composer
/// views that observe it, not the session view model, the server, or the app shell.
@MainActor
final class ComposerDraft: ObservableObject {
    @Published var text = ""
}
