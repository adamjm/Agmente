import SwiftUI

/// The sidebar's header: the app title. Search is the system search bar below it, so there is one search control.
struct SidebarTitleBar: View {
    let title: String

    var body: some View {
        Text(title)
            .font(.largeTitle.weight(.bold))
            .foregroundStyle(.primary)
            .lineLimit(1)
            .accessibilityAddTraits(.isHeader)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
            .padding(.top, 4)
    }
}

/// The sidebar's bottom: what waits in the other area, then Settings and connections (D-152).
struct SidebarBottomBar<Notice: View>: View {
    let onSettings: () -> Void
    @ViewBuilder var notice: () -> Notice

    var body: some View {
        VStack(spacing: ForkSpacing.s4) {
            notice()
            SidebarNavRow(title: "Settings and connections", systemImage: "slider.horizontal.3",
                          identifier: "sidebarAvatarButton", action: onSettings)
                .frame(minHeight: 44)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
    }
}

/// "New session" in the code area's drawer, with the custom working directory in its menu.
struct SidebarNewSessionRow: View {
    let isConnected: Bool
    let onNewSession: () -> Void
    let onCustomDirectory: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 0) {
                SidebarNavRow(title: "New session", systemImage: "plus", identifier: "newSessionButton",
                              action: onNewSession)
                Menu {
                    Button(action: onCustomDirectory) {
                        Label("Custom Working Directory…", systemImage: "folder")
                    }
                } label: {
                    Image(systemName: "chevron.down")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(ForkColor.textSecondary)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel("New session options")
                .accessibilityIdentifier("newSessionMenuButton")
            }
            .disabled(!isConnected)
            .opacity(isConnected ? 1 : 0.5)
            if let reason = NewSessionHint.disabledReason(isConnected: isConnected) {
                Text(reason)
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .padding(.horizontal, 16)
                    .accessibilityIdentifier("newSessionDisabledReason")
            }
        }
    }
}
