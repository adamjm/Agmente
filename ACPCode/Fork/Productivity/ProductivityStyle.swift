import SwiftUI

/// The wireframes' card row: a glyph in its own column, a bold title, grey lines under it.
struct ProdIconRow<Extra: View>: View {
    let glyph: String
    var tone: ForkTone = .accent
    let title: String
    var detail: String?
    var chevron = false
    @ViewBuilder var extra: () -> Extra

    var body: some View {
        HStack(spacing: ForkSpacing.s12) {
            Image(systemName: glyph)
                .foregroundStyle(ForkColor.tone(tone))
                .frame(width: 22)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Text(verbatim: title)
                    .font(ForkType.rowTitle)
                    .foregroundStyle(ForkColor.textPrimary)
                if let detail {
                    Text(verbatim: detail)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                extra()
            }
            Spacer(minLength: 0)
            if chevron {
                Image(systemName: "chevron.right")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityHidden(true)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
    }
}

extension ProdIconRow where Extra == EmptyView {
    init(glyph: String, tone: ForkTone = .accent, title: String, detail: String? = nil, chevron: Bool = false) {
        self.init(glyph: glyph, tone: tone, title: title, detail: detail, chevron: chevron) { EmptyView() }
    }
}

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
    /// The gateway's zone (its `timezone`), so times and days read as the Mac's clock does. Set when a gateway
    /// answer is mapped; the phone's own zone until then.
    nonisolated(unsafe) private(set) static var timeZone: TimeZone = .current

    /// Called by the gateway mapping with the zone the gateway reported.
    static func adopt(_ zone: TimeZone) {
        timeZone = zone
    }

    static var calendar: Calendar {
        calendar(in: timeZone)
    }

    static func calendar(in zone: TimeZone) -> Calendar {
        var calendar = Calendar.current
        calendar.timeZone = zone
        return calendar
    }

    static func time(_ date: Date) -> String {
        time(date, in: timeZone)
    }

    static func time(_ date: Date, in zone: TimeZone) -> String {
        var style = Date.FormatStyle(date: .omitted, time: .shortened)
        style.timeZone = zone
        return date.formatted(style)
    }

    /// Any date style, shown in the gateway's zone.
    static func format(_ date: Date, _ style: Date.FormatStyle) -> String {
        format(date, style, in: timeZone)
    }

    static func format(_ date: Date, _ style: Date.FormatStyle, in zone: TimeZone) -> String {
        var style = style
        style.timeZone = zone
        return date.formatted(style)
    }

    static func day(_ date: Date) -> String {
        day(date, in: timeZone)
    }

    static func day(_ date: Date, in zone: TimeZone) -> String {
        format(date, .dateTime.weekday(.wide).day().month(.wide), in: zone)
    }

    /// True when `zone` is the phone's own zone. A routine in another zone says so on screen.
    static func isPhoneZone(_ zone: TimeZone) -> Bool {
        zone.identifier == TimeZone.current.identifier
    }

    /// A readable name for a zone, for example "New Zealand Time".
    static func zoneName(_ zone: TimeZone) -> String {
        zone.localizedName(for: .generic, locale: .current) ?? zone.identifier
    }
}
