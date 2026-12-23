#if canImport(UIKit)
import UIKit
import ListViewKit

/// The "Show earlier (N hidden)" row at the top of the chat list (long-thread-performance-plan, section 3).
/// Tapping it adds one page of rows above the reader's place. It does not load on scroll.
final class ShowEarlierRowView: BaseRowView {
    static let height: CGFloat = 44

    private let button = UIButton(type: .system)
    private var onTap: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        button.accessibilityIdentifier = "chatShowEarlier"
        button.titleLabel?.font = .preferredFont(forTextStyle: .footnote)
        button.addTarget(self, action: #selector(handleTap), for: .touchUpInside)
        rowContainer.addSubview(button)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(title: String, onTap: @escaping () -> Void) {
        button.setTitle(title, for: .normal)
        self.onTap = onTap
    }

    override func prepareForReuse() {
        super.prepareForReuse()
        onTap = nil
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        button.frame = rowContainer.bounds
    }

    @objc private func handleTap() {
        onTap?()
    }
}
#endif
