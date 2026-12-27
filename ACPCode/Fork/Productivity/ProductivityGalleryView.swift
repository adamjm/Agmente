#if DEBUG
import SwiftUI

/// Debug only. Shows the productivity screens with sample data, before the gateway can feed them.
/// Launch with `-productivityGallery` for the list, or `-productivityGallery <screen>` to open one.
struct ProductivityGalleryView: View {
    enum Screen: String, CaseIterable, Identifiable {
        case today, upcoming, review, tasks, asleep, tools, rules, session, routines, builder, routine, rehearsal, files
        var id: String { rawValue }
    }

    static var requested: Bool { ProcessInfo.processInfo.arguments.contains("-productivityGallery") }

    private static var requestedScreen: Screen? {
        let args = ProcessInfo.processInfo.arguments
        guard let i = args.firstIndex(of: "-productivityGallery"), i + 1 < args.count else { return nil }
        return Screen(rawValue: args[i + 1])
    }

    @State private var service = SampleProductivityService()
    @State private var path: [Screen] = requestedScreen.map { [$0] } ?? []
    private let gate = OpenProductivityGate()

    var body: some View {
        NavigationStack(path: $path) {
            List(Screen.allCases) { screen in
                NavigationLink(screen.rawValue.capitalized, value: screen)
            }
            .navigationTitle("Sample screens")
            .navigationDestination(for: Screen.self) { destination($0) }
        }
    }

    @ViewBuilder
    private func destination(_ screen: Screen) -> some View {
        switch screen {
        case .today: TodayView(service: service)
        case .upcoming: UpcomingView(service: service).navigationTitle("Upcoming")
        case .review: ProposalReviewView(service: service, proposalId: "p1")
        case .tasks: TasksView(service: service)
        case .asleep:
            AsleepTodayView(lastAnswered: Date().addingTimeInterval(-32_400), cached: nil,
                            queue: PendingTaskQueue(), retry: {}).navigationTitle("Today")
        case .tools: ToolsView(service: service, gate: gate)
        case .rules: ToolServerView(serverId: "mail", service: service, gate: gate,
                                    admin: GatewayMCPAdminModel(serverId: UUID(), clientProvider: { nil }))
        case .session: NewAssistantSessionView(service: service, onStart: { _ in })
        case .routines: RoutinesView(service: service, gate: gate)
        case .builder: RoutineBuilderView(service: service, gate: gate)
        case .routine: RoutineReviewView(service: service, routineId: "r1", gate: gate)
        case .rehearsal: RehearsalView(service: service, routineId: "r1", gate: gate)
        case .files: RoutineFilesView(service: service, routineId: "r1", gate: gate)
        }
    }
}
#endif
