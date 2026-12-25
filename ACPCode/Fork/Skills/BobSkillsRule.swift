import ACPClient

/// When a project offers its Bob skills (goals plan 23.2, part B). Only a project whose runner is Bob: the runner's
/// id or its name contains "bob", in any letter case. One rule, so the screen and its tests agree.
enum BobSkillsRule {
    static func offersSkills(projectRunner: String?, runners: [GatewayRunner]) -> Bool {
        guard let runnerId = projectRunner, !runnerId.isEmpty else { return false }
        if runnerId.localizedCaseInsensitiveContains("bob") { return true }
        let name = runners.first { $0.id == runnerId }?.name ?? ""
        return name.localizedCaseInsensitiveContains("bob")
    }
}
