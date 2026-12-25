import SwiftUI
import ACPClient

/// A banner at the top of the gateway home: how many approvals wait, and a way into the inbox.
struct ApprovalsBanner: View {
    @ObservedObject var inbox: ApprovalsInboxModel
    /// Projects whose approvals are counted and listed elsewhere (the productivity workspace).
    var excluding: Set<String> = []
    let open: () -> Void

    private var count: Int { AreaRules.codeApprovalCount(inbox.approvals.map(\.projectId), workspace: excluding) }

    var body: some View {
        if count > 0 {
            Button(action: open) {
                HStack(spacing: 10) {
                    Image(systemName: "hand.raised.fill").foregroundStyle(ForkColor.tone(.approval))
                    Text(count == 1 ? "1 approval waiting" : "\(count) approvals waiting")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.primary)
                    Spacer()
                    Image(systemName: "chevron.right").font(.footnote.weight(.semibold)).foregroundStyle(.tertiary)
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
                .frame(maxWidth: .infinity)
                .forkCard()
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("approvalsBanner")
            .accessibilityLabel(count == 1 ? "1 approval waiting" : "\(count) approvals waiting")
        }
    }
}

/// One row of the approvals inbox (plan 27.2, item 7). A held call is a coding or a workspace approval; a proposal
/// is a stored action of a routine run. The rules on who may answer where are unchanged: `ApprovalCard` decides,
/// for each held call, between an inline answer and the review sheet (D-142).
enum ApprovalInboxRow: Identifiable, Equatable {
    case approval(GatewayApproval)
    case proposal(ProdProposal)

    var id: String {
        switch self {
        case .approval(let approval): return "approval-\(approval.approvalId)"
        case .proposal(let proposal): return "proposal-\(proposal.id)"
        }
    }

    var date: Date? {
        switch self {
        case .approval(let approval): return approval.sinceDate
        // A proposal has no creation time on the phone, so it has no date and follows the dated approvals.
        case .proposal: return nil
        }
    }
}

enum ApprovalInboxOrder {
    /// Newest first. A row with no time goes last, in the order it came, so the order is stable.
    static func newestFirst(_ rows: [ApprovalInboxRow]) -> [ApprovalInboxRow] {
        let numbered = rows.enumerated().map { (order: $0.offset, row: $0.element) }
        return numbered.sorted { lhs, rhs in
            switch (lhs.row.date, rhs.row.date) {
            case let (left?, right?):
                if left != right { return left > right }
                return lhs.order < rhs.order
            case (_?, nil): return true
            case (nil, _?): return false
            case (nil, nil): return lhs.order < rhs.order
            }
        }
        .map(\.row)
    }
}

/// The one approvals screen (plan 27.2, item 7): coding approvals, workspace approvals and the stored proposals of
/// routine runs, newest first. The coding sheet and the workspace page both open it. Nothing is chosen for the
/// person: each option is a button, and "Cancel request" tells the agent the request was cancelled.
struct ApprovalsInboxView: View {
    @ObservedObject var inbox: ApprovalsInboxModel
    /// For the project and session names on each card.
    let projects: [GatewayProject]
    let sessions: [GatewaySession]
    /// The workspace's stored proposals are read through this service. Nil shows held calls only.
    var service: (any ProductivityService)? = nil
    /// Set for a sheet, which gets its own navigation bar and a Done button. Nil for a page pushed in the app.
    var onClose: (() -> Void)? = nil

    @State private var proposals: [ProdProposal] = []
    @State private var phase: Phase = .loading
    @State private var isOffline = false
    @StateObject private var changes = ProposalInboxChanges()

    private enum Phase: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    private var workspaceIds: Set<String> { Set(projects.filter(\.isProductivityWorkspace).map(\.id)) }

    /// The held approvals that belong to the workspace. None while the Mac cannot be reached: nothing can be
    /// answered then (6.4).
    static func workspaceApprovals(_ approvals: [GatewayApproval], projects: [GatewayProject],
                                   offline: Bool = false) -> [GatewayApproval] {
        guard !offline else { return [] }
        let workspace = Set(projects.filter(\.isProductivityWorkspace).map(\.id))
        return approvals.filter { workspace.contains($0.projectId) }
    }

    private var rows: [ApprovalInboxRow] {
        let held = inbox.approvals.filter { approval in
            !workspaceIds.contains(approval.projectId) || !isOffline
        }
        return ApprovalInboxOrder.newestFirst(held.map { .approval($0) } + proposals.map { .proposal($0) })
    }

    var body: some View {
        if let onClose {
            NavigationStack {
                list
                    .toolbar {
                        ToolbarItem(placement: .confirmationAction) { Button("Done", action: onClose) }
                    }
            }
        } else {
            list
        }
    }

    private var list: some View {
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
                if rows.isEmpty {
                    Text("Nothing is waiting for approval.")
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("proposalInboxEmpty")
                        .forkPageRow()
                }
            }
            ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                switch row {
                case .approval(let approval):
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
                case .proposal(let proposal):
                    if let service {
                        NavigationLink {
                            ProposalReviewView(service: service, proposalId: proposal.id)
                        } label: {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(verbatim: proposal.title)
                                    .font(ForkType.rowTitle)
                                ProposalPreviewLines(proposal: proposal)
                                if let block = proposal.blockReason, block != GatewayProductivityService.argumentsMissingText {
                                    Text("Cannot be approved here")
                                        .font(.footnote)
                                        .foregroundStyle(ForkColor.tone(.approval))
                                }
                            }
                        }
                        .forkCardRow(ForkCardPosition(index: index, count: rows.count))
                    }
                }
            }
        }
        .forkCardList()
        .background(ForkColor.page)
        .navigationTitle("Approvals")
#if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
#endif
        .task(id: changes.count) { await refresh() }
        .refreshable { await refresh() }
    }

    private func refresh() async {
        async let stored: Void = load()
        await inbox.refresh()
        await stored
    }

    private func load() async {
        guard let service else {
            proposals = []
            phase = .loaded
            return
        }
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

struct ApprovalCard: View {
    let approval: GatewayApproval
    let projectName: String?
    let projectKind: ApprovalProjectKind
    let sessionTitle: String?
    let busy: Bool
    let onAnswer: (GatewayApprovalOption) -> Void
    let onCancel: () -> Void
    @State private var reviewing = false

    var body: some View {
        // FR-56: a productivity approval is answered only from the review sheet, where its arguments are shown.
        let productivity = ProductivityToolApproval.review(toolCall: approval.toolCall, projectKind: projectKind)
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Image(systemName: approval.kind == "execute" ? "terminal" : "wrench.and.screwdriver")
                    .foregroundStyle(ForkColor.tone(.approval))
                Text(verbatim: ProposalReviewModel.visible(approval.title)).font(.headline).lineLimit(2)
                Spacer()
                if let since = approval.sinceDate {
                    Text(since, style: .relative).font(.caption).foregroundStyle(ForkColor.textSecondary)
                }
            }
            if productivity == nil, let detail = approval.detail {
                Text(detail)
                    .font(.system(.footnote, design: .monospaced))
                    .padding(10)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(ForkColor.page))
                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(ForkColor.border, lineWidth: 1))
                    .textSelection(.enabled)
            }
            Text([projectName, sessionTitle ?? SessionTitle.untitled].compactMap { $0 }.joined(separator: " · "))
                .font(.caption)
                .foregroundStyle(ForkColor.textSecondary)
                .lineLimit(1)
            if productivity != nil {
                Button { reviewing = true } label: {
                    Label("Review and answer", systemImage: "doc.text.magnifyingglass")
                        .font(.subheadline.weight(.semibold))
                        .frame(maxWidth: .infinity)
                }
                .buttonStyle(.bordered)
                .disabled(busy)
                .accessibilityIdentifier("approvalReview.\(approval.approvalId)")
            } else {
                HStack(spacing: 8) {
                    ForEach(approval.options) { option in
                        Button { onAnswer(option) } label: {
                            Text(option.name).font(.subheadline.weight(.semibold)).frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.bordered)
                        .tint(ForkColor.tone(option.isAllow ? .ok : .error))
                        .disabled(busy)
                        .accessibilityIdentifier("approvalOption.\(approval.approvalId).\(option.optionId)")
                    }
                }
            }
            Button("Cancel request", role: .cancel, action: onCancel)
                .font(.footnote)
                // In a List row, a default button would fire on any tap on the card.
                .buttonStyle(.borderless)
                .disabled(busy)
                .accessibilityIdentifier("approvalCancel.\(approval.approvalId)")
        }
        .padding(14)
        .forkCard()
        .opacity(busy ? 0.6 : 1)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("approval.\(approval.approvalId)")
        .sheet(isPresented: $reviewing) {
            if let productivity {
                ProductivityApprovalSheet(
                    approval: productivity,
                    choices: approval.options.map {
                        ProductivityApprovalChoice(optionId: $0.optionId, name: $0.name, isAllow: !$0.kind.hasPrefix("reject"))
                    }
                ) { optionId in
                    if let option = approval.options.first(where: { $0.optionId == optionId }) { onAnswer(option) }
                }
            }
        }
    }
}
