import SwiftUI
#if canImport(UIKit)
import UIKit
#else
import AppKit
#endif

// Colour tokens. Status colours come from ForkTokenTable, surfaces from ForkSurfaceTable (D-152).
// Primary text stays the system label.
enum ForkColor {
    static var page: Color { surface(.page) }
    static var card: Color { surface(.card) }
    static var border: Color { surface(.border) }
    static var controlBorder: Color { surface(.controlBorder) }
    static var divider: Color { surface(.divider) }
    static var sidebar: Color { surface(.sidebar) }
    static var sidebarSelected: Color { surface(.sidebarSelected) }
    static var accentTint: Color { surface(.accentTint) }
    static var buttonPrimary: Color { surface(.buttonPrimary) }
    static var accent: Color { tone(.accent) }
    static var surfaceRow: Color { card }
    static var surfaceGrouped: Color { page }
    static let textPrimary = Color.primary
    static var textSecondary: Color { surface(.textSecondary) }

    static func surface(_ surface: ForkSurface) -> Color {
        #if canImport(UIKit)
        Color(uiColor: uiColor(surface))
        #else
        Color(nsColor: NSColor(name: nil) { appearance in
            let a: ForkAppearance = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? .dark : .light
            let value = ForkSurfaceTable.hex(surface, a)
            return NSColor(srgbRed: CGFloat((value >> 16) & 0xFF) / 255,
                           green: CGFloat((value >> 8) & 0xFF) / 255,
                           blue: CGFloat(value & 0xFF) / 255,
                           alpha: 1)
        })
        #endif
    }

    /// Status text and glyph colour for a tone.
    static func tone(_ tone: ForkTone) -> Color {
        Color(dynamic: uiColorOrNS(tone, fill: false))
    }

    /// Status fill (tint behind a pill): the tone at 12% light, 16% dark.
    static func toneFill(_ tone: ForkTone) -> Color {
        Color(dynamic: uiColorOrNS(tone, fill: true))
    }

    #if canImport(UIKit)
    /// UIKit colour for a tone, resolved per trait collection. Used by the tests.
    static func uiColor(_ tone: ForkTone, fill: Bool = false) -> UIColor {
        uiColorOrNS(tone, fill: fill)
    }

    static func uiColor(_ surface: ForkSurface) -> UIColor {
        UIColor { traits in
            rgbColor(ForkSurfaceTable.hex(surface, appearance(for: traits)), alpha: 1)
        }
    }

    static func named(_ colour: ForkNamedColour) -> Color {
        Color(uiColor: uiColor(named: colour))
    }

    /// UIKit colour for a named (non-status) token, resolved per trait collection.
    static func uiColor(named colour: ForkNamedColour) -> UIColor {
        UIColor { traits in
            rgbColor(ForkNamedColour.hex(colour, appearance(for: traits)), alpha: 1)
        }
    }

    static func appearance(for traits: UITraitCollection) -> ForkAppearance {
        let dark = traits.userInterfaceStyle == .dark
        let high = traits.accessibilityContrast == .high
        switch (dark, high) {
        case (false, false): return .light
        case (true, false): return .dark
        case (false, true): return .lightHighContrast
        case (true, true): return .darkHighContrast
        }
    }

    private static func uiColorOrNS(_ tone: ForkTone, fill: Bool) -> UIColor {
        UIColor { traits in
            let a = appearance(for: traits)
            return rgbColor(ForkTokenTable.hex(tone, a, onMac: ProcessInfo.processInfo.isiOSAppOnMac),
                            alpha: fill ? ForkTokenTable.fillAlpha(a) : 1)
        }
    }

    private static func rgbColor(_ value: UInt32, alpha: Double) -> UIColor {
        UIColor(red: CGFloat((value >> 16) & 0xFF) / 255,
                green: CGFloat((value >> 8) & 0xFF) / 255,
                blue: CGFloat(value & 0xFF) / 255,
                alpha: CGFloat(alpha))
    }

    #else
    private static func uiColorOrNS(_ tone: ForkTone, fill: Bool) -> NSColor {
        NSColor(name: nil) { appearance in
            let a: ForkAppearance = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? .dark : .light
            let value = ForkTokenTable.hex(tone, a)
            let alpha = fill ? ForkTokenTable.fillAlpha(a) : 1
            return NSColor(srgbRed: CGFloat((value >> 16) & 0xFF) / 255,
                           green: CGFloat((value >> 8) & 0xFF) / 255,
                           blue: CGFloat(value & 0xFF) / 255,
                           alpha: CGFloat(alpha))
        }
    }
    #endif
}

private extension Color {
    init(dynamic: ForkPlatformColor) {
        #if canImport(UIKit)
        self.init(uiColor: dynamic)
        #else
        self.init(nsColor: dynamic)
        #endif
    }
}

#if canImport(UIKit)
private typealias ForkPlatformColor = UIColor
#else
private typealias ForkPlatformColor = NSColor
#endif
