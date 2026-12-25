import SwiftUI

// The one badge for a glyph, a word and a tone (plan 27.2, item 6). A status in a session row uses ForkStatusPill,
// which takes its words from the session status. Every other badge in the app is this view.

/// A capsule with a glyph and a word in a status tone. Status is always a glyph plus a word (D-103).
struct ForkBadge: View {
    let text: String
    let glyph: String
    var tone: ForkTone = .neutral

    var body: some View {
        Label(text, systemImage: glyph)
            .labelStyle(.titleAndIcon)
            .font(ForkType.pill)
            .padding(.horizontal, ForkSpacing.s8)
            .padding(.vertical, 3)
            .background(Capsule().fill(ForkColor.toneFill(tone)))
            .foregroundStyle(ForkColor.tone(tone))
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(text)
    }
}
