import SwiftUI
#if canImport(UIKit)
import UIKit
#endif

/// The bottom tab bar for a gateway server (D-156, PLAN 16.2). A custom view under the navigation stack, not
/// `TabView`, so one navigation path stays the source of truth. Each tab's selected state and waiting count are
/// read by VoiceOver.
struct AreaTabBar: View {
    let tabs: [AreaTab]
    let selected: AreaTab
    /// How many items wait for the person in each tab. Zero shows no badge.
    let waiting: (AreaTab) -> Int
    let onSelect: (AreaTab) -> Void

    var body: some View {
        HStack(spacing: 0) {
            ForEach(tabs, id: \.self) { tab in
                item(tab)
            }
        }
        .padding(.horizontal, 8)
        .padding(.top, 6)
        .padding(.bottom, 4)
        .background(ForkColor.page)
        .overlay(alignment: .top) {
            Rectangle().fill(ForkColor.divider).frame(height: 1)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("areaTabBar")
    }

    private func item(_ tab: AreaTab) -> some View {
        let isSelected = tab == selected
        let count = waiting(tab)
        return Button {
            onSelect(tab)
        } label: {
            VStack(spacing: 3) {
                Image(systemName: tab.glyph)
                    .font(.system(size: 20, weight: .medium))
                    .overlay(alignment: .topTrailing) {
                        if count > 0 { badge(count) }
                    }
                Text(tab.title)
                    .font(.caption2.weight(isSelected ? .bold : .medium))
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
            }
            .frame(maxWidth: .infinity, minHeight: 48)
            .foregroundStyle(isSelected ? ForkColor.textPrimary : ForkColor.textSecondary)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        // As a system tab bar: the text stops growing where the labels still fit, and a long press shows it large.
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .accessibilityShowsLargeContentViewer {
            Label(tab.title, systemImage: tab.glyph)
        }
        .accessibilityLabel(AreaTabs.accessibilityLabel(tab, waiting: count))
        .accessibilityAddTraits(isSelected ? .isSelected : [])
        .accessibilityIdentifier("areaTab.\(tab.rawValue)")
    }

    private func badge(_ count: Int) -> some View {
        Text("\(count)")
            .font(.caption2.weight(.bold))
            .foregroundStyle(.white)
            .padding(.horizontal, 5)
            .frame(minWidth: 18, minHeight: 18)
            .background(Capsule().fill(ForkColor.buttonPrimary))
            .offset(x: 10, y: -6)
            .accessibilityHidden(true)
    }
}

/// Tracks whether the software keyboard is up. The tab bar is hidden then (T-85).
struct KeyboardShownTracker: ViewModifier {
    @Binding var shown: Bool

    func body(content: Content) -> some View {
#if canImport(UIKit)
        content
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in
                shown = true
            }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in
                shown = false
            }
#else
        content
#endif
    }
}
