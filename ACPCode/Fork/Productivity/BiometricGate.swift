import Foundation
import LocalAuthentication

/// Biometrics only, as `BiometricSkillSaveGate`: a passcode does not satisfy it.
struct BiometricProductivityGate: ProductivityGate {
    func confirm(reason: String) async -> Bool {
        let context = LAContext()
        var error: NSError?
        guard context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &error) else { return false }
        return (try? await context.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, localizedReason: reason)) ?? false
    }
}
