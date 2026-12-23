import SwiftUI

/// Run marks for the Routines screen (plan 6.13). A mark is a glyph and a word, never colour alone (D-103).
enum RunMarks {
    /// The row shows the last this many runs. Assumes `lastRuns` is oldest first (verify against the gateway).
    static let window = 7
    /// The legend lists these four. "Running" has its own word on the row.
    static let legend: [ProdRunMark] = [.done, .needsApproval, .failed, .missed]

    static func recent(_ marks: [ProdRunMark]) -> [ProdRunMark] {
        Array(marks.suffix(window))
    }

    static func glyph(_ mark: ProdRunMark) -> String {
        switch mark {
        case .done: return "checkmark"
        case .needsApproval: return "exclamationmark.circle"
        case .failed: return "xmark"
        case .missed: return "minus"
        case .running: return "arrow.triangle.2.circlepath"
        }
    }

    static func tone(_ mark: ProdRunMark) -> ForkTone {
        switch mark {
        case .done: return .ok
        case .needsApproval: return .approval
        case .failed: return .error
        case .missed: return .neutral
        case .running: return .running
        }
    }

    /// The word shown with the mark. It is also the legend text.
    static func word(_ mark: ProdRunMark) -> String {
        mark.rawValue
    }

    /// "Last 7 runs: 5 done, 1 missed, 1 needs approval". Counts appear in the order each mark first occurs.
    static func summary(_ marks: [ProdRunMark]) -> String {
        let shown = recent(marks)
        guard !shown.isEmpty else { return "No runs yet" }
        var order: [ProdRunMark] = []
        var counts: [ProdRunMark: Int] = [:]
        for mark in shown {
            if counts[mark] == nil { order.append(mark) }
            counts[mark, default: 0] += 1
        }
        let parts = order.map { "\(counts[$0, default: 0]) \(word($0).lowercased())" }
        let head = shown.count == 1 ? "Last run" : "Last \(shown.count) runs"
        return head + ": " + parts.joined(separator: ", ")
    }
}

/// One run mark: a tinted square with the glyph, or a small spinner while the run is open.
struct RunMarkChip: View {
    let mark: ProdRunMark
    @ScaledMetric(relativeTo: .body) private var size: CGFloat = 28

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 8, style: .continuous).fill(ForkColor.toneFill(RunMarks.tone(mark)))
            if mark == .running {
                ProgressView().controlSize(.small)
            } else {
                Image(systemName: RunMarks.glyph(mark))
                    .font(.caption.weight(.bold))
                    .foregroundStyle(ForkColor.tone(RunMarks.tone(mark)))
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// The last runs of one routine, read as one element.
struct RunMarkRow: View {
    let marks: [ProdRunMark]
    @ScaledMetric(relativeTo: .body) private var size: CGFloat = 28

    var body: some View {
        // A grid, so the marks wrap at large text sizes.
        LazyVGrid(columns: [GridItem(.adaptive(minimum: size, maximum: size), spacing: ForkSpacing.s8)],
                  alignment: .leading,
                  spacing: ForkSpacing.s8) {
            ForEach(RunMarks.recent(marks).indices, id: \.self) { index in
                RunMarkChip(mark: RunMarks.recent(marks)[index])
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(verbatim: RunMarks.summary(marks)))
    }
}

/// The key under the list: one item per mark, glyph and word.
struct RunMarkLegend: View {
    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 130), alignment: .leading)],
                  alignment: .leading,
                  spacing: ForkSpacing.s8) {
            ForEach(RunMarks.legend, id: \.self) { mark in
                HStack(spacing: ForkSpacing.s8) {
                    RunMarkChip(mark: mark)
                    Text(verbatim: RunMarks.word(mark))
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                .accessibilityElement(children: .combine)
            }
        }
    }
}
