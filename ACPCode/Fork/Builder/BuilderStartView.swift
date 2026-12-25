import SwiftUI
import ACPClient

/// "Build with an agent": one text box, then the agents in progress (plan 25.2). Start makes the agent folder and
/// hands its first message to the New Session sheet, which the person then starts with the usual choices.
/// With `showsStart` off it is the list only, for the import bar of an Agents session.
struct BuilderStartView: View {
    @StateObject private var model: BuilderModel
    @State private var goal = ""
    @State private var reviewSlug: String?
    /// The review opens by itself once. After "back" the list stays, or the person could never leave it.
    @State private var didAutoOpen = false
    private let connection: BuilderConnection
    private let routineId: String?
    private let showsStart: Bool
    private let initialReview: String?
    private let onStarted: () -> Void
    private let onRehearse: (String) -> Void

    init(connection: BuilderConnection, routineId: String? = nil, showsStart: Bool = true, initialReview: String? = nil,
         onStarted: @escaping () -> Void = {}, onRehearse: @escaping (String) -> Void = { _ in }) {
        self.connection = connection
        self.routineId = routineId
        self.showsStart = showsStart
        self.initialReview = initialReview
        self.onStarted = onStarted
        self.onRehearse = onRehearse
        _model = StateObject(wrappedValue: BuilderModel(service: connection.service, serverId: connection.serverId))
    }

    var body: some View {
        List {
            if showsStart {
                Section {
                    Text(routineId == nil ? "What should it do?" : "What should it change?")
                        .font(ForkType.rowTitle)
                        .accessibilityAddTraits(.isHeader)
                    TextField("Describe the agent in your own words", text: $goal, axis: .vertical)
                        .lineLimit(3...8)
                        .padding(ForkSpacing.s12)
                        .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 10))
                        .accessibilityLabel("What should the agent do")
                        .accessibilityIdentifier("builderGoal")
                    Text("For example: each morning, list the mail that needs an answer and today's tasks.")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(.secondary)
                    Button {
                        Task {
                            if await model.prepare(goal: goal, routineId: routineId) != nil { onStarted() }
                        }
                    } label: {
                        Label(model.isPreparing ? "Starting" : "Start", systemImage: "hammer")
                            .frame(maxWidth: .infinity)
                    }
                    .prodPrimaryButton()
                    .disabled(!BuilderModel.canStart(goal: goal) || model.isPreparing)
                    .accessibilityIdentifier("builderStart")
                    if let message = model.startMessage {
                        Text(message).font(ForkType.rowMeta).foregroundStyle(.red)
                    }
                }
            }
            BuilderAgentsSection(model: model, onReview: { reviewSlug = $0 })
        }
        .navigationTitle(showsStart ? "Build with an agent" : "Agents")
        .task {
            await model.load()
            guard !didAutoOpen, model.loadMessage == nil else { return }
            didAutoOpen = true
            if reviewSlug == nil, let initialReview, model.folders.contains(where: { $0.slug == initialReview }) {
                reviewSlug = initialReview
            } else if !showsStart, reviewSlug == nil, model.folders.count == 1 {
                reviewSlug = model.folders[0].slug
            }
        }
        .navigationDestination(item: $reviewSlug) { slug in
            BuilderReviewView(
                model: BuilderReviewModel(
                    slug: slug, service: connection.service, gate: BiometricProductivityGate(),
                    signer: connection.signer, deviceReady: { connection.signer.isReady }
                ),
                productivity: connection.productivity,
                serverId: connection.serverId,
                client: connection.client,
                onRehearse: onRehearse,
                onDone: { reviewSlug = nil }
            )
        }
    }
}

/// The agent folders in the Agents project, with their state in words (plan 25.2).
struct BuilderAgentsSection: View {
    @ObservedObject var model: BuilderModel
    let onReview: (String) -> Void

    var body: some View {
        Section("Agents") {
            if model.folders.isEmpty {
                Text("No agents yet.").foregroundStyle(.secondary)
            }
            ForEach(model.folders) { folder in
                Button {
                    onReview(folder.slug)
                } label: {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(folder.name.isEmpty ? folder.slug : folder.name).font(ForkType.rowTitle)
                            .foregroundStyle(ForkColor.textPrimary)
                        Text(folder.stateText()).font(ForkType.rowMeta).foregroundStyle(ForkColor.textSecondary)
                    }
                }
                .accessibilityHint("Opens the review")
            }
            if let message = model.loadMessage {
                Text(message).font(ForkType.rowMeta).foregroundStyle(.red)
            }
        }
    }
}
