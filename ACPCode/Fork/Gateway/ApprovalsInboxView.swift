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

/// Every open approval of the gateway, with the options the agent offered. Nothing is chosen for the
/// person: each option is a button, and "Cancel request" tells the agent the request was cancelled.
struct ApprovalsInboxView: View {
    @ObservedObject var inbox: ApprovalsInboxModel
    /// For the project and session names on each card.
    let projects: [GatewayProject]
    let sessions: [GatewaySession]
    var excluding: Set<String> = []
    let onClose: () -> Void

    private var shown: [GatewayApproval] { inbox.approvals.filter { !excluding.contains($0.projectId) } }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let notice = inbox.notice {
                        Label(notice, systemImage: "info.circle")
                            .font(.footnote)
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityIdentifier("approvalsNotice")
                    }
                    if let message = inbox.errorMessage {
                        Label(message, systemImage: "exclamationmark.triangle")
                            .font(.footnote)
                            .foregroundStyle(ForkColor.tone(.approval))
                            .accessibilityIdentifier("approvalsError")
                    }
                    if shown.isEmpty {
                        Text("No approvals waiting")
                            .font(.subheadline)
                            .foregroundStyle(ForkColor.textSecondary)
                            .frame(maxWidth: .infinity)
                            .padding(.top, 40)
                            .accessibilityIdentifier("approvalsEmpty")
                    }
                    ForEach(shown) { approval in
                        ApprovalCard(
                            approval: approval,
                            projectName: projects.first { $0.id == approval.projectId }?.name,
                            projectKind: ApprovalProjectKind.of(projectId: approval.projectId, in: projects),
                            sessionTitle: sessions.first { $0.sessionId == approval.sessionId }?.title,
                            busy: inbox.answering.contains(approval.approvalId),
                            onAnswer: { option in Task { await inbox.answer(approval, option: option) } },
                            onCancel: { Task { await inbox.cancel(approval) } }
                        )
                    }
                }
                .padding(16)
            }
            .background(ForkColor.page)
            .refreshable { await inbox.refresh() }
            .navigationTitle("Approvals")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("Done", action: onClose) }
            }
            .task { await inbox.refresh() }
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
            Text([projectName, sessionTitle ?? "New Chat"].compactMap { $0 }.joined(separator: " · "))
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
