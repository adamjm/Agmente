import SwiftUI

/// The Code and Productivity switch at the top of the drawer. The chosen side is filled: ink for Code, plum for
/// Productivity. The words and glyphs carry the choice; the fill is not the only signal.
struct AreaSwitch: View {
    @Binding var area: AppArea
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        HStack(spacing: 4) {
            ForEach(AppArea.allCases, id: \.self) { item in
                button(item)
            }
        }
        .padding(4)
        .background(RoundedRectangle(cornerRadius: 14).fill(Color(.tertiarySystemFill)))
    }

    private func button(_ item: AppArea) -> some View {
        let selected = area == item
        return Button {
            area = item
        } label: {
            Label(item.title, systemImage: item.glyph)
                .font(.subheadline.weight(.bold))
                .lineLimit(1)
                .minimumScaleFactor(0.8)
                .frame(maxWidth: .infinity, minHeight: 44)
                .foregroundStyle(selected ? selectedText(item) : ForkColor.textPrimary)
                .background(RoundedRectangle(cornerRadius: 11).fill(selected ? selectedFill(item) : .clear))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("areaSwitch.\(item.rawValue)")
        .accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func selectedFill(_ item: AppArea) -> Color {
        if item == .productivity { return ForkColor.buttonPrimary }
        return colorScheme == .dark ? .white : Color(red: 0x1C / 255, green: 0x1C / 255, blue: 0x1E / 255)
    }

    private func selectedText(_ item: AppArea) -> Color {
        item == .code && colorScheme == .dark ? .black : .white
    }
}

/// "3 waiting in Productivity": what needs the person in the area they are not looking at.
struct OtherAreaBar: View {
    let count: Int
    let area: AppArea
    let open: () -> Void

    var body: some View {
        if count > 0 {
            Button(action: open) {
                HStack(spacing: 10) {
                    Image(systemName: "exclamationmark.circle")
                    Text("\(count) waiting in \(area.title)")
                        .font(.subheadline.weight(.semibold))
                    Spacer(minLength: 8)
                    Image(systemName: "chevron.right")
                        .font(.footnote.weight(.semibold))
                }
                .foregroundStyle(ForkColor.tone(.approval))
                .padding(.horizontal, 16)
                .frame(minHeight: 48)
                .background(RoundedRectangle(cornerRadius: ForkLayout.buttonRadius).fill(ForkColor.toneFill(.approval)))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("otherAreaBar")
        }
    }
}
