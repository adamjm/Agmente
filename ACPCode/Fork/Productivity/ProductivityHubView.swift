import SwiftUI
import ACPClient

/// The Productivity entry on the gateway home (D-138). It appears only when the gateway reports the `productivity`
/// extension. Today, Upcoming and Tasks are not shown: the gateway has no such methods yet.
struct ProductivityHubView: View {
    let service: any ProductivityService
    let onStartSession: (String) -> Void
    let onClose: () -> Void

    var body: some View {
        NavigationStack {
            List {
                NavigationLink {
                    ProposalInboxView(service: service)
                } label: {
                    Label("Approvals", systemImage: "hand.raised")
                }
                .accessibilityIdentifier("productivityApprovals")

                NavigationLink {
                    ToolsView(service: service, onStart: onStartSession)
                } label: {
                    Label("Tools", systemImage: "wrench.and.screwdriver")
                }
                .accessibilityIdentifier("productivityTools")

                NavigationLink {
                    NewAssistantSessionView(service: service, onStart: onStartSession)
                } label: {
                    Label("New session", systemImage: "plus.bubble")
                }
                .accessibilityIdentifier("productivityNewSession")

                NavigationLink {
                    RoutinesView(service: service)
                } label: {
                    Label("Routines", systemImage: "clock.arrow.circlepath")
                }
                .accessibilityIdentifier("productivityRoutines")
            }
            .navigationTitle("Productivity")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Done", action: onClose)
                }
            }
        }
    }
}

/// A screen for a feature the gateway does not have yet. It says so plainly and offers nothing to act on.
struct ProductivityUnavailableView: View {
    let title: String

    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: "clock.badge.questionmark")
                .font(.largeTitle)
                .foregroundStyle(.secondary)
            Text(ProductivityError.unavailable.message)
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
        }
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle(title)
        .accessibilityIdentifier("productivityUnavailable")
    }
}

/// The proposals waiting for an approval on the gateway, oldest first. Each row opens the review screen, where
/// the action is shown in full before anything can be approved.
struct ProposalInboxView: View {
    let service: any ProductivityService

    @State private var proposals: [ProdProposal] = []
    @State private var phase: Phase = .loading

    private enum Phase: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    var body: some View {
        List {
            switch phase {
            case .loading:
                ProgressView().frame(maxWidth: .infinity)
            case .failed(let text):
                Label(text, systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                    .accessibilityIdentifier("proposalInboxError")
            case .loaded:
                if proposals.isEmpty {
                    Text("Nothing is waiting for approval.")
                        .foregroundStyle(.secondary)
                        .accessibilityIdentifier("proposalInboxEmpty")
                }
            }
            ForEach(proposals) { proposal in
                NavigationLink {
                    ProposalReviewView(service: service, proposalId: proposal.id)
                } label: {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(verbatim: proposal.title)
                            .font(.headline)
                        Text(verbatim: ProposalReviewModel.visible(proposal.summary))
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                        if let block = proposal.blockReason, block != GatewayProductivityService.argumentsMissingText {
                            Text("Cannot be approved here")
                                .font(.footnote)
                                .foregroundStyle(.orange)
                        }
                    }
                }
            }
        }
        .navigationTitle("Approvals")
        .task { await load() }
        .refreshable { await load() }
    }

    private func load() async {
        do {
            // Rehearsal rows never wait for anyone; they belong to the rehearsal screen only.
            proposals = try await service.pendingProposals()
                .filter { $0.blockReason != GatewayProductivityService.rehearsalText }
            phase = .loaded
        } catch {
            phase = .failed(ProdToolCopy.message(for: error))
        }
    }
}
