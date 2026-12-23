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
        HStack {
            Text(title)
            Spacer()
            if let detail { Text(detail) }
        }
        .font(ForkType.sectionHeader)
        .foregroundStyle(ForkColor.textSecondary)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }
}

extension View {
    /// The filled purple button used for the main action on a screen.
    func prodPrimaryButton() -> some View {
        self.buttonStyle(.borderedProminent)
            .tint(Color(red: 0x5B / 255, green: 0x3F / 255, blue: 0xC4 / 255))
            .controlSize(.large)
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
