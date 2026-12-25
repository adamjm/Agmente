import Foundation

// Pure token values for status colours. No UIKit here, so the contrast
// harness (scratchpad) and the unit tests read the same table.
// Plan: design-ipad-ux-plan.md section 4.1 (Phase 7.1). Values were chosen
// so every tone passes 4.5:1 on both surface.row and surface.grouped, with the
// status fill composited on top (see DesignTokensTests).

enum ForkTone: String, CaseIterable {
    case running
    case approval
    case error
    case ok
    case neutral
    /// The app's plum (D-152). Not a status.
    case accent
}

enum ForkAppearance: CaseIterable {
    case light
    case dark
    case lightHighContrast
    case darkHighContrast
}

enum ForkTokenTable {
    /// Text and glyph colour for a status tone, as 0xRRGGBB.
    /// `onMac` is true for the iPad app running on a Mac (Designed for iPad). There the system dark surfaces are
    /// lighter (row 323232, grouped 1E1E1E) than on iOS (1C1C1E, 000000), so four dark tones are lifted to keep 4.5:1.
    static func hex(_ tone: ForkTone, _ appearance: ForkAppearance, onMac: Bool = false) -> UInt32 {
        if onMac, appearance == .dark {
            switch tone {
            case .running: return 0x88BBFF
            case .error: return 0xFF9C94
            case .neutral: return 0xB9B9BC
            case .accent: return 0xC9B3E0
            case .approval, .ok: break
            }
        }
        switch (tone, appearance) {
        case (.running, .light): return 0x0057B8
        case (.approval, .light): return 0x7A4300
        case (.error, .light): return 0xA31A12
        case (.ok, .light): return 0x176433
        case (.neutral, .light): return 0x5C5C62
        case (.accent, .light): return 0x692C70

        case (.running, .dark): return 0x6EACFF
        case (.approval, .dark): return 0xFFBD46
        case (.error, .dark): return 0xFF7D73
        case (.ok, .dark): return 0x5AD67D
        case (.neutral, .dark): return 0xAEAEB2
        case (.accent, .dark): return 0xB39DDB

        case (.running, .lightHighContrast): return 0x003F8A
        case (.approval, .lightHighContrast): return 0x5E3900
        case (.error, .lightHighContrast): return 0x8A1208
        case (.ok, .lightHighContrast): return 0x0C4D22
        case (.neutral, .lightHighContrast): return 0x3A3A3C
        case (.accent, .lightHighContrast): return 0x4E1D5C

        case (.running, .darkHighContrast): return 0xA6CCFF
        case (.approval, .darkHighContrast): return 0xFFD98A
        case (.error, .darkHighContrast): return 0xFFB3AC
        case (.ok, .darkHighContrast): return 0x9DF0B5
        case (.neutral, .darkHighContrast): return 0xC7C7CC
        case (.accent, .darkHighContrast): return 0xD2BFEB
        }
    }

    /// Opacity of the status fill (tint behind the pill). 12% light, 16% dark, per the plan.
    static func fillAlpha(_ appearance: ForkAppearance) -> Double {
        switch appearance {
        case .light, .lightHighContrast: return 0.12
        case .dark, .darkHighContrast: return 0.16
        }
    }
}

/// Colours that are not a status: tool kinds, modes, and the tool-card palette of the chat (D-152, section 8).
/// Each has the same four appearances as a tone and is checked for contrast in `ForkNamedColourTests`.
enum ForkNamedColour: String, CaseIterable {
    /// Execute tool calls, plan mode, the "Thinking" label. Was system purple.
    case violet
    /// Think tool calls. Was system indigo.
    case indigo
    /// Fetch tool calls. Was system cyan.
    case cyan
    /// Background of a tool card in the chat. Was a warm brown pair.
    case toolCardBackground
    /// The hammer glyph and the warning text on a tool card.
    case toolCardHammer
    /// Detail text on a tool card.
    case toolCardDetail

    /// Text, glyph or surface colour as 0xRRGGBB. Dark-mode values are lighter so they read on dark surfaces.
    static func hex(_ colour: ForkNamedColour, _ appearance: ForkAppearance) -> UInt32 {
        switch (colour, appearance) {
        case (.violet, .light): return 0x6A2C9A
        case (.violet, .dark): return 0xC39BFF
        case (.violet, .lightHighContrast): return 0x4E1F76
        case (.violet, .darkHighContrast): return 0xDCC4FF

        case (.indigo, .light): return 0x3B3BA6
        case (.indigo, .dark): return 0xA7A7FF
        case (.indigo, .lightHighContrast): return 0x2C2C7E
        case (.indigo, .darkHighContrast): return 0xC9C9FF

        case (.cyan, .light): return 0x006C80
        case (.cyan, .dark): return 0x5CD0EC
        case (.cyan, .lightHighContrast): return 0x00505E
        case (.cyan, .darkHighContrast): return 0xA6E8F8

        case (.toolCardBackground, .light), (.toolCardBackground, .lightHighContrast): return 0xF7EBE4
        case (.toolCardBackground, .dark), (.toolCardBackground, .darkHighContrast): return 0x42302A

        case (.toolCardHammer, .light): return 0x9A4A1A
        case (.toolCardHammer, .dark): return 0xF7A36D
        case (.toolCardHammer, .lightHighContrast): return 0x7A3A12
        case (.toolCardHammer, .darkHighContrast): return 0xFFB27A

        case (.toolCardDetail, .light): return 0x6B5A50
        case (.toolCardDetail, .dark): return 0xCDBEB7
        case (.toolCardDetail, .lightHighContrast): return 0x4F4038
        case (.toolCardDetail, .darkHighContrast): return 0xE3D6D0
        }
    }
}
