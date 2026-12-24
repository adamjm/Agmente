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

/// What waits for an answer in the workspace: calls a live session is holding, then the proposals routine runs
/// stored, oldest first. Each is shown in full on its review screen before anything can be approved.
struct ProposalInboxView: View {
    let service: any ProductivityService
    @ObservedObject var inbox: ApprovalsInboxModel
    let projects: [GatewayProject]
    let sessions: [GatewaySession]

    /// The held approvals that belong to the workspace; a code project's stay on the gateway home.
    /// None while the Mac cannot be reached: nothing can be answered then (6.4).
    static func workspaceApprovals(_ approvals: [GatewayApproval], projects: [GatewayProject],
                                   offline: Bool = false) -> [GatewayApproval] {
        guard !offline else { return [] }
        let workspace = Set(projects.filter(\.isProductivityWorkspace).map(\.id))
        return approvals.filter { workspace.contains($0.projectId) }
    }

    private var held: [GatewayApproval] { Self.workspaceApprovals(inbox.approvals, projects: projects, offline: isOffline) }

    @State private var proposals: [ProdProposal] = []
    @State private var phase: Phase = .loading
    @State private var isOffline = false
    @StateObject private var changes = ProposalInboxChanges()

    private enum Phase: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    var body: some View {
        List {
            if let notice = inbox.notice {
                Label(notice, systemImage: "info.circle")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }
            if let message = inbox.errorMessage {
                Label(message, systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.tone(.approval))
                    .forkPageRow()
            }
            ForEach(held) { approval in
                ApprovalCard(
                    approval: approval,
                    projectName: projects.first { $0.id == approval.projectId }?.name,
                    projectKind: ApprovalProjectKind.of(projectId: approval.projectId, in: projects),
                    sessionTitle: sessions.first { $0.sessionId == approval.sessionId }?.title,
                    busy: inbox.answering.contains(approval.approvalId),
                    onAnswer: { option in Task { await inbox.answer(approval, option: option) } },
                    onCancel: { Task { await inbox.cancel(approval) } }
                )
                .forkPageRow()
            }
            switch phase {
            case .loading:
                ProgressView().frame(maxWidth: .infinity).forkPageRow()
            case .failed(let text):
                Label(text, systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("proposalInboxError")
                    .forkPageRow()
            case .loaded:
                if proposals.isEmpty && held.isEmpty {
                    Text("Nothing is waiting for approval.")
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("proposalInboxEmpty")
                        .forkPageRow()
                }
            }
            ForEach(Array(proposals.enumerated()), id: \.element.id) { index, proposal in
                NavigationLink {
                    ProposalReviewView(service: service, proposalId: proposal.id)
                } label: {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(verbatim: proposal.title)
                            .font(ForkType.rowTitle)
                        Text(verbatim: ProposalReviewModel.visible(proposal.summary))
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                        if let block = proposal.blockReason, block != GatewayProductivityService.argumentsMissingText {
                            Text("Cannot be approved here")
                                .font(.footnote)
                                .foregroundStyle(ForkColor.tone(.approval))
                        }
                    }
                }
                .forkCardRow(ForkCardPosition(index: index, count: proposals.count))
            }
        }
        .forkCardList()
        .navigationTitle("Approvals")
        .task(id: changes.count) { await refresh() }
        .refreshable { await refresh() }
    }

    private func refresh() async {
        async let stored: Void = load()
        await inbox.refresh()
        await stored
    }

    private func load() async {
        do {
            // Rehearsal rows never wait for anyone; they belong to the rehearsal screen only.
            proposals = try await service.pendingProposals()
                .filter { $0.blockReason != GatewayProductivityService.rehearsalText }
            phase = .loaded
            isOffline = false
        } catch {
            isOffline = productivityIsConnectionError(error)
            phase = .failed(ProdToolCopy.message(for: error))
        }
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
