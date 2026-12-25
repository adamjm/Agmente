import SwiftUI
import ACPClient

/// The skills of one project, opened from its screen (goals plan 23.2). It reuses the skills list and editor.
struct ProjectSkillsScreen: View {
    @StateObject private var model: SkillsModel

    init(client: GatewayClient, projectId: String) {
        _model = StateObject(wrappedValue: SkillsModel(
            client: GatewaySkillsClient(caller: client.connection, projectId: projectId),
            gate: BiometricSkillSaveGate()
        ))
    }

    var body: some View {
        SkillsListView(model: model)
            .navigationTitle("Skills")
            .task { await model.refresh() }
    }
}
