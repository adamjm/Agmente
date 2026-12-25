import Foundation

extension AppViewModel {
    /// The selected gateway's id when it offers `mcpAdmin` (goals Phase 24), else nil.
    var mcpAdminServerId: UUID? {
        selectedGatewayInfo?.supports("mcpAdmin") == true ? selectedServerId : nil
    }
}
