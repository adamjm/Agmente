import Foundation

// Surfaces, lines and fills from the productivity wireframes (D-152,
// docs/design/design-alignment-plan.md). Light values are sampled from the images; dark and high
// contrast values are derived. Pure table, so the contrast tests can read it.
enum ForkSurface: CaseIterable {
    case page
    case card
    /// Outline of a card. Decorative: controls are told apart by their text.
    case border
    /// Outline of a button or field.
    case controlBorder
    case divider
    case sidebar
    case sidebarSelected
    case accentTint
    /// Fill behind white text. In dark mode this is deeper than the accent used for text.
    case buttonPrimary
    case textSecondary
}

enum ForkSurfaceTable {
    static func hex(_ surface: ForkSurface, _ appearance: ForkAppearance) -> UInt32 {
        let values: (light: UInt32, dark: UInt32, lightHigh: UInt32, darkHigh: UInt32)
        switch surface {
        case .page: values = (0xF9F9F8, 0x000000, 0xF9F9F8, 0x000000)
        case .card: values = (0xFFFFFF, 0x1C1C1E, 0xFFFFFF, 0x1C1C1E)
        case .border: values = (0xE4E3E0, 0x38383A, 0x8E8E93, 0x8E8E93)
        case .controlBorder: values = (0xD4D3CF, 0x48484A, 0x636366, 0x98989D)
        case .divider: values = (0xEFEEEC, 0x38383A, 0xC7C7CC, 0x636366)
        case .sidebar: values = (0xF3F1EF, 0x1C1C1E, 0xF3F1EF, 0x1C1C1E)
        case .sidebarSelected: values = (0xE5E5E9, 0x3A3A3C, 0xD1D1D6, 0x48484A)
        case .accentTint: values = (0xF2EAF4, 0x2E2133, 0xF2EAF4, 0x2E2133)
        case .buttonPrimary: values = (0x692C70, 0x7B4A9A, 0x4E1D5C, 0x6B3A8A)
        case .textSecondary: values = (0x5C5C62, 0xAEAEB2, 0x3A3A3C, 0xC7C7CC)
        }
        switch appearance {
        case .light: return values.light
        case .dark: return values.dark
        case .lightHighContrast: return values.lightHigh
        case .darkHighContrast: return values.darkHigh
        }
    }
}
