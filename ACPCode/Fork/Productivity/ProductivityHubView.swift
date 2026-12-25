import SwiftUI
import ACPClient

/// A screen for a feature the gateway does not have yet. It says so plainly and offers nothing to act on.
struct ProductivityUnavailableView: View {
    let title: String

    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: "clock.badge.questionmark")
                .font(.largeTitle)
                .foregroundStyle(ForkColor.textSecondary)
            Text(ProductivityError.unavailable.message)
                .font(.subheadline)
                .foregroundStyle(ForkColor.textSecondary)
                .multilineTextAlignment(.center)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(ForkColor.page)
        .navigationTitle(title)
        .accessibilityIdentifier("productivityUnavailable")
    }
}

/// Counts `proposals` change notices, so the inbox reads its stored proposals again.
@MainActor
final class ProposalInboxChanges: ObservableObject, ProductivityChangeListener {
    @Published private(set) var count = 0

    init() {
        ProductivityChangeHub.shared.register(self)
    }

    var changeServerId: String? { nil }
    var watchedChanges: Set<GatewayProductivityChange> { [.proposals] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        count += 1
    }
}
