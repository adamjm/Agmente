#if canImport(UIKit)
import UIKit

/// The "Show more" control under a long markdown, thought or plan row (text-performance-plan P3.1).
enum ShowMoreControl {
    static let title = "Show more"
    static let accessibilityHint = "Shows the rest of this long message"

    /// The control's row height: the 44 pt touch target, or the footnote line plus padding when Dynamic Type makes
    /// that taller. Row layout and `heightFor` both read this, so they agree.
    static func height() -> CGFloat {
        let font = UIFont.preferredFont(forTextStyle: .footnote).withWeight(.medium)
        return max(44, ceil(font.lineHeight) + 16)
    }

    /// A text button that follows Dynamic Type: the footnote text style, updated when the size changes.
    static func makeButton() -> ActionButton {
        let button = ActionButton(frame: .zero)
        button.setTitle(title, for: .normal)
        button.setTitleColor(ForkColor.uiColor(.accent), for: .normal)
        button.titleLabel?.font = .preferredFont(forTextStyle: .footnote).withWeight(.medium)
        button.titleLabel?.adjustsFontForContentSizeCategory = true
        button.contentHorizontalAlignment = .leading
        button.accessibilityLabel = title
        button.accessibilityHint = accessibilityHint
        button.accessibilityTraits = .button
        button.isHidden = true
        return button
    }
}
#endif
