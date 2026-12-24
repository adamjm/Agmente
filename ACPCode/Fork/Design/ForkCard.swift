import SwiftUI

// Cards, section headers and screen titles from the wireframes (D-152).

/// Where a row sits in its card, so that a List can draw one card across several rows.
enum ForkCardPosition: Equatable {
    case only, first, middle, last

    init(index: Int, count: Int) {
        if count <= 1 { self = .only }
        else if index == 0 { self = .first }
        else if index >= count - 1 { self = .last }
        else { self = .middle }
    }

    var isTop: Bool { self == .first || self == .only }
    var isBottom: Bool { self == .last || self == .only }
}

/// The outline of one row's share of a card: the sides always, the top and bottom only at the ends.
struct ForkCardEdge: Shape {
    let position: ForkCardPosition
    var radius: CGFloat = ForkLayout.cardRadius

    func path(in rect: CGRect) -> Path {
        let r = min(radius, rect.width / 2, rect.height / 2)
        var path = Path()
        if position.isTop {
            path.move(to: CGPoint(x: rect.minX, y: position.isBottom ? rect.maxY - r : rect.maxY))
            path.addLine(to: CGPoint(x: rect.minX, y: rect.minY + r))
            path.addQuadCurve(to: CGPoint(x: rect.minX + r, y: rect.minY), control: CGPoint(x: rect.minX, y: rect.minY))
            path.addLine(to: CGPoint(x: rect.maxX - r, y: rect.minY))
            path.addQuadCurve(to: CGPoint(x: rect.maxX, y: rect.minY + r), control: CGPoint(x: rect.maxX, y: rect.minY))
            path.addLine(to: CGPoint(x: rect.maxX, y: position.isBottom ? rect.maxY - r : rect.maxY))
        } else {
            path.move(to: CGPoint(x: rect.minX, y: rect.minY))
            path.addLine(to: CGPoint(x: rect.minX, y: position.isBottom ? rect.maxY - r : rect.maxY))
            path.move(to: CGPoint(x: rect.maxX, y: rect.minY))
            path.addLine(to: CGPoint(x: rect.maxX, y: position.isBottom ? rect.maxY - r : rect.maxY))
        }
        if position.isBottom {
            path.move(to: CGPoint(x: rect.minX, y: rect.maxY - r))
            path.addQuadCurve(to: CGPoint(x: rect.minX + r, y: rect.maxY), control: CGPoint(x: rect.minX, y: rect.maxY))
            path.addLine(to: CGPoint(x: rect.maxX - r, y: rect.maxY))
            path.addQuadCurve(to: CGPoint(x: rect.maxX, y: rect.maxY - r), control: CGPoint(x: rect.maxX, y: rect.maxY))
        }
        return path
    }
}

private struct ForkCardRowBackground: View {
    let position: ForkCardPosition
    let border: Color

    var body: some View {
        UnevenRoundedRectangle(topLeadingRadius: position.isTop ? ForkLayout.cardRadius : 0,
                               bottomLeadingRadius: position.isBottom ? ForkLayout.cardRadius : 0,
                               bottomTrailingRadius: position.isBottom ? ForkLayout.cardRadius : 0,
                               topTrailingRadius: position.isTop ? ForkLayout.cardRadius : 0)
            .fill(ForkColor.card)
            .overlay(ForkCardEdge(position: position).stroke(border, lineWidth: 1))
            .overlay(alignment: .bottom) {
                if !position.isBottom {
                    Rectangle().fill(ForkColor.divider).frame(height: 1).padding(.horizontal, 1)
                }
            }
            .padding(.horizontal, ForkSpacing.s16)
    }
}

extension View {
    /// A List or Form drawn on the page colour with no system grouping. Rows use `forkCardRow`.
    /// Swipe actions, refresh and row identifiers keep working.
    func forkCardList() -> some View {
        listStyle(.plain)
            .scrollContentBackground(.hidden)
            .background(ForkColor.page)
    }

    /// One row of a card. `border` is for a card that reports a state (a failed run, a selected item).
    func forkCardRow(_ position: ForkCardPosition = .only, border: Color = ForkColor.border) -> some View {
        listRowBackground(ForkCardRowBackground(position: position, border: border))
            .listRowSeparator(.hidden)
            .listRowInsets(EdgeInsets(top: ForkSpacing.s12, leading: ForkSpacing.s16 * 2,
                                      bottom: ForkSpacing.s12, trailing: ForkSpacing.s16 * 2))
    }

    /// A row of a card list that sits on the page, outside any card (a title, a note, a plain button).
    func forkPageRow() -> some View {
        listRowBackground(ForkColor.page)
            .listRowSeparator(.hidden)
            .listRowInsets(EdgeInsets(top: ForkSpacing.s8, leading: ForkSpacing.s16,
                                      bottom: ForkSpacing.s8, trailing: ForkSpacing.s16))
    }

    /// The simple case for a grouped List or Form that keeps its system shape: page and card colours only.
    func forkPage() -> some View {
        scrollContentBackground(.hidden)
            .background(ForkColor.page)
    }

    /// A card around content that is not in a List.
    func forkCard(border: Color = ForkColor.border) -> some View {
        background(RoundedRectangle(cornerRadius: ForkLayout.cardRadius).fill(ForkColor.card))
            .overlay(RoundedRectangle(cornerRadius: ForkLayout.cardRadius).strokeBorder(border, lineWidth: 1))
    }
}

/// The small bold heading above a card, with an optional count or note on the right.
struct ForkSectionHeader: View {
    let title: String
    var detail: String?

    var body: some View {
        HStack(alignment: .firstTextBaseline) {
            Text(title)
                .font(ForkType.sectionHeader)
                .foregroundStyle(ForkColor.textPrimary)
            Spacer()
            if let detail {
                Text(detail)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
        .textCase(nil)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }
}

/// The large title of a top-level screen with its grey line.
struct ForkScreenHeader: View {
    let title: String
    var subtitle: String?

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            Text(title)
                .font(ForkType.screenTitle)
                .foregroundStyle(ForkColor.textPrimary)
                .accessibilityAddTraits(.isHeader)
            if let subtitle {
                Text(subtitle)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
