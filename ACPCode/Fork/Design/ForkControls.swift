import SwiftUI

// Buttons and the footer bar from the wireframes (D-152).

struct ForkButtonStyle: ButtonStyle {
    enum Kind {
        /// Filled plum: the main action of a screen.
        case primary
        /// Outlined: any other action.
        case secondary
        /// Outlined with red text.
        case destructive
    }

    let kind: Kind
    var fillsWidth = true
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.verticalSizeClass) private var verticalSizeClass

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: ForkLayout.buttonRadius)
        configuration.label
            .font(.body.weight(.semibold))
            .multilineTextAlignment(.center)
            .padding(.horizontal, ForkSpacing.s16)
            .padding(.vertical, ForkSpacing.s8)
            .frame(maxWidth: fillsWidth ? .infinity : nil, minHeight: ForkBar.buttonMinHeight(verticalSizeClass))
            .foregroundStyle(foreground)
            .background(shape.fill(background))
            .overlay(shape.strokeBorder(kind == .primary && isEnabled ? .clear : ForkColor.controlBorder, lineWidth: 1))
            .contentShape(shape)
            .opacity(configuration.isPressed ? 0.75 : 1)
    }

    private var foreground: Color {
        guard isEnabled else { return ForkColor.textSecondary }
        switch kind {
        case .primary: return .white
        case .secondary: return ForkColor.textPrimary
        case .destructive: return ForkColor.tone(.error)
        }
    }

    private var background: Color {
        kind == .primary && isEnabled ? ForkColor.buttonPrimary : ForkColor.card
    }
}

extension ButtonStyle where Self == ForkButtonStyle {
    static var forkPrimary: ForkButtonStyle { ForkButtonStyle(kind: .primary) }
    static var forkSecondary: ForkButtonStyle { ForkButtonStyle(kind: .secondary) }
    static var forkDestructive: ForkButtonStyle { ForkButtonStyle(kind: .destructive) }
}

/// Sizes of a fixed bottom bar. At compact height (landscape, small phones) a bar is one row of at most about
/// 56 pt: 44 pt buttons and 4 pt padding (plan 27.2, item 9).
enum ForkBar {
    static func buttonMinHeight(_ size: UserInterfaceSizeClass?) -> CGFloat {
        size == .compact ? 44 : 48
    }

    static func verticalPadding(_ size: UserInterfaceSizeClass?) -> CGFloat {
        size == .compact ? ForkSpacing.s4 : ForkSpacing.s12
    }
}

/// The card-filled bar behind `forkFooter`. Its padding follows the vertical size class.
private struct ForkFooterBar<Footer: View>: View {
    @Environment(\.verticalSizeClass) private var verticalSizeClass
    @ViewBuilder let footer: () -> Footer

    var body: some View {
        VStack(spacing: ForkSpacing.s8) { footer() }
            .padding(.horizontal, ForkSpacing.s16)
            .padding(.vertical, ForkBar.verticalPadding(verticalSizeClass))
            .frame(maxWidth: .infinity)
            .background(alignment: .top) {
                ForkColor.card.ignoresSafeArea(edges: .bottom)
            }
            .overlay(alignment: .top) {
                Rectangle().fill(ForkColor.border).frame(height: 1)
            }
    }
}

extension View {
    /// Pins a bar with the screen's actions to the bottom: card fill and a line above. Pass `shown: false` for
    /// no bar at all (for example on wide layouts that show the actions elsewhere).
    func forkFooter<Footer: View>(shown: Bool = true, @ViewBuilder _ footer: @escaping () -> Footer) -> some View {
        safeAreaInset(edge: .bottom, spacing: 0) {
            if shown {
                ForkFooterBar(footer: footer)
            }
        }
    }
}
