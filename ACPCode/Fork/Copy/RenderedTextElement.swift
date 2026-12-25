#if canImport(UIKit)
import UIKit

/// The words of a markdown view, for VoiceOver. The markdown library draws its text without telling
/// accessibility about it, so without this a reply could not be read aloud.
final class RenderedTextElement: UIAccessibilityElement {
    private weak var textView: UIView?
    private let text: () -> String?

    /// `container` holds `textView`. The element's frame follows `textView`; `text` is read when asked.
    init(container: UIView, textView: UIView, text: @escaping () -> String?) {
        self.textView = textView
        self.text = text
        super.init(accessibilityContainer: container)
        accessibilityTraits = .staticText
    }

    override var accessibilityLabel: String? {
        get { Self.spoken(text()) }
        set {}
    }

    override var accessibilityFrame: CGRect {
        get { textView.map { UIAccessibility.convertToScreenCoordinates($0.bounds, in: $0) } ?? .zero }
        set {}
    }

    /// The text without the marks that stand for bullets, code blocks and tables.
    static func spoken(_ text: String?) -> String? {
        guard let text else { return nil }
        let words = text.replacingOccurrences(of: "\u{FFFC}", with: "").trimmingCharacters(in: .whitespacesAndNewlines)
        return words.isEmpty ? nil : words
    }
}
#endif
