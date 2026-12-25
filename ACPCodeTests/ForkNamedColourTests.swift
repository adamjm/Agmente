import Testing
import UIKit
@testable import ACPCode

// Contrast for the named (non-status) tokens, in the four appearances (D-152, section 8).
// Text needs 4.5:1 on the row and grouped surfaces; the tool card's own text needs 4.5:1 on its background.
struct ForkNamedColourTests {
    private func rgb(_ value: UInt32) -> ForkContrast.RGB { ForkContrast.RGB(hex: value) }

    @Test func textColoursMeetTextContrastOnRowAndGroupedSurfaces() {
        for colour in [ForkNamedColour.violet, .indigo, .cyan] {
            for appearance in ForkAppearance.allCases {
                let text = rgb(ForkNamedColour.hex(colour, appearance))
                let row = rgb(ForkSurfaceTable.hex(.card, appearance))
                let grouped = rgb(ForkSurfaceTable.hex(.page, appearance))
                #expect(ForkContrast.ratio(text, row) >= ForkContrast.textMinimum, "\(colour) \(appearance) on row")
                #expect(ForkContrast.ratio(text, grouped) >= ForkContrast.textMinimum, "\(colour) \(appearance) on grouped")
            }
        }
    }

    @Test func toolCardTextMeetsTextContrastOnItsBackground() {
        for colour in [ForkNamedColour.toolCardHammer, .toolCardDetail] {
            for appearance in ForkAppearance.allCases {
                let text = rgb(ForkNamedColour.hex(colour, appearance))
                let card = rgb(ForkNamedColour.hex(.toolCardBackground, appearance))
                #expect(ForkContrast.ratio(text, card) >= ForkContrast.textMinimum, "\(colour) \(appearance) on card")
            }
        }
    }

    @Test func toolCardHammerMeetsGlyphContrastWhenUsedAsAGlyph() {
        for appearance in ForkAppearance.allCases {
            let glyph = rgb(ForkNamedColour.hex(.toolCardHammer, appearance))
            let card = rgb(ForkNamedColour.hex(.toolCardBackground, appearance))
            #expect(ForkContrast.ratio(glyph, card) >= ForkContrast.graphicMinimum)
        }
    }

    @Test func resolvedNamedColourMatchesTheTable() {
        let light = UITraitCollection(userInterfaceStyle: .light)
        let color = ForkColor.uiColor(named: .violet).resolvedColor(with: light)
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        color.getRed(&r, green: &g, blue: &b, alpha: &a)
        let expected = ForkNamedColour.hex(.violet, .light)
        #expect(abs(r - CGFloat((expected >> 16) & 0xFF) / 255) < 0.003)
        #expect(abs(g - CGFloat((expected >> 8) & 0xFF) / 255) < 0.003)
        #expect(abs(b - CGFloat(expected & 0xFF) / 255) < 0.003)
    }
}
