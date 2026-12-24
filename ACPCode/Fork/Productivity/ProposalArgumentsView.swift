import SwiftUI

/// Shows every argument of a proposal, as plain text (plan 6.3). Nothing is hidden:
/// invisible and reordering characters are shown as markers.
struct ProposalArgumentsView: View {
    let fields: ProposalReviewModel.Fields
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let to = fields.to {
                row(label: "To", value: to)
                Divider().overlay(ForkColor.divider)
            }
            if let subject = fields.subject {
                row(label: "Subject", value: subject)
                Divider().overlay(ForkColor.divider)
            }
            ForEach(Array(fields.others.enumerated()), id: \.offset) { index, argument in
                row(label: argument.key, value: argument.value)
                if index < fields.others.count - 1 || fields.body != nil {
                    Divider().overlay(ForkColor.divider)
                }
            }
            if let body = fields.body {
                pieces(ProposalReviewModel.visible(body))
                    .font(.body)
                    .foregroundStyle(ForkColor.textPrimary)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(ForkSpacing.s16)
                    .accessibilityLabel(Text(verbatim: "Body, \(ProposalReviewModel.visible(body))"))
            }
        }
        .forkCard()
    }

    /// One very tall `Text` can fail to draw, so long values are laid out in pieces. Nothing is cut.
    static func chunks(_ text: String, size: Int = 2_000) -> [String] {
        var out: [String] = []
        var rest = Substring(text)
        while rest.count > size {
            let head = rest.prefix(size)
            // Break after a newline when the piece has one, else at the size.
            let end = head.lastIndex(of: "\n").map { rest.index(after: $0) } ?? head.endIndex
            out.append(String(rest[..<end]))
            rest = rest[end...]
        }
        out.append(String(rest))
        return out
    }

    private func pieces(_ text: String) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(Self.chunks(text).enumerated()), id: \.offset) { _, piece in
                Text(verbatim: piece)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private func row(label: String, value: String) -> some View {
        let label = ProposalReviewModel.visible(label)
        let value = ProposalReviewModel.visible(value)
        let layout = dynamicTypeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s4))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: ForkSpacing.s12))
        return layout {
            Text(verbatim: label)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
                .frame(minWidth: 72, alignment: .leading)
            pieces(value)
                .font(.body)
                .foregroundStyle(ForkColor.textPrimary)
                .frame(maxWidth: .infinity, alignment: .leading)
                .textSelection(.enabled)
        }
        .padding(.horizontal, ForkSpacing.rowHorizontal)
        .padding(.vertical, ForkSpacing.rowVertical)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(verbatim: "\(label), \(value)"))
    }
}
