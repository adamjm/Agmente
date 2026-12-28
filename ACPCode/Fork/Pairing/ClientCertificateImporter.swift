import Security
import SwiftUI
import UniformTypeIdentifiers

/// Asks for a client certificate file (.p12) and its passphrase, and hands back the identity (FR-14). The file's
/// bytes and the passphrase are dropped at once. Used by the server form and by pairing.
private struct ClientCertificateImporter: ViewModifier {
    @Binding var isPresented: Bool
    let onImport: (SecIdentity) -> Void
    let onError: (String) -> Void

    @State private var pending: Data?
    @State private var passphrase = ""
    @State private var askingPassphrase = false

    func body(content: Content) -> some View {
        content
            .fileImporter(isPresented: $isPresented, allowedContentTypes: [.pkcs12]) { result in
                guard case .success(let url) = result else { return }
                let scoped = url.startAccessingSecurityScopedResource()
                defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                guard let data = try? Data(contentsOf: url) else {
                    onError("The certificate file could not be read.")
                    return
                }
                pending = data
                passphrase = ""
                askingPassphrase = true
            }
            .alert("Certificate passphrase", isPresented: $askingPassphrase) {
                SecureField("Passphrase", text: $passphrase)
                Button("Import") { importPending() }
                Button("Cancel", role: .cancel) { pending = nil; passphrase = "" }
            }
    }

    private func importPending() {
        defer { pending = nil; passphrase = "" }
        guard let pending else { return }
        do {
            onImport(try ClientIdentityStore.importPKCS12(pending, passphrase: passphrase))
        } catch {
            onError(error.localizedDescription)
        }
    }
}

extension View {
    /// See `ClientCertificateImporter`.
    func clientCertificateImporter(
        isPresented: Binding<Bool>,
        onImport: @escaping (SecIdentity) -> Void,
        onError: @escaping (String) -> Void
    ) -> some View {
        modifier(ClientCertificateImporter(isPresented: isPresented, onImport: onImport, onError: onError))
    }
}
