import SwiftUI

/// Shared pieces for the productivity screens. Status is always a glyph plus a word (D-103).
struct ProdPill: View {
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

extension ProdFlag {
    var glyph: String {
        switch self {
        case .clash: return "arrow.triangle.merge"
        case .early: return "sunrise"
        case .noTimeSetAside: return "clock.badge.exclamationmark"
        case .missingPreparation: return "exclamationmark.bubble"
        }
    }
}

struct ProdSectionHeader: View {
    let title: String
    var detail: String?

    var body: some View {
        ForkSectionHeader(title: title, detail: detail)
    }
}

extension View {
    /// The filled plum button used for the main action on a screen.
    func prodPrimaryButton() -> some View {
        self.buttonStyle(.forkPrimary)
    }
}

enum ProdFormat {
    static func time(_ date: Date) -> String {
        date.formatted(date: .omitted, time: .shortened)
    }

    static func day(_ date: Date) -> String {
        date.formatted(.dateTime.weekday(.wide).day().month(.wide))
    }
}
