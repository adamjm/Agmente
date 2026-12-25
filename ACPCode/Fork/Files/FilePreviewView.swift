import SwiftUI
import QuickLook
import ACPClient

extension View {
    /// Shows the preview of a project file while `target` is set. Nothing is shown without a gateway source.
    func filePreviewSheet(_ target: Binding<FileOpenTarget?>, source: ProjectFileSource?) -> some View {
        sheet(item: target) { item in
            if let source {
                FilePreviewSheet(target: item, source: source)
            }
        }
    }
}

/// Downloads a file, then shows it: QuickLook for most types, plain text for text and code, and the sandboxed
/// HTML preview for HTML and SVG (never QuickLook). A share button is offered for every type (FR-86, D-166).
struct FilePreviewSheet: View {
    let target: FileOpenTarget
    let source: ProjectFileSource

    @Environment(\.dismiss) private var dismiss
    @State private var progress: Double = 0
    @State private var phase: Phase = .loading
    @State private var showingHTML = false
    /// Counts the tries. Closing the sheet cancels the running one.
    @State private var attempt = 0

    private enum Phase {
        case loading
        case failed(String)
        /// Downloaded, but not shown in the app. Share still works.
        case shareOnly(URL, String)
        case file(URL, FilePreviewKind, String?)
    }

    var body: some View {
        NavigationStack {
            content
                .navigationTitle(target.name)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("Done") { dismiss() }
                            .accessibilityIdentifier("filePreviewDone")
                    }
                    if let url = downloaded {
                        ToolbarItem(placement: .primaryAction) {
                            ShareLink(item: url) {
                                Label("Share", systemImage: "square.and.arrow.up")
                            }
                            .accessibilityLabel("Share \(target.name)")
                        }
                    }
                }
        }
        .task(id: attempt) { await start() }
        .onDisappear { if let url = downloaded { FileDownloader.discard(url) } }
        .sheet(isPresented: $showingHTML) {
            if case .file(_, _, let text?) = phase {
                AgentHTMLPreviewSheet(html: text)
            }
        }
    }

    private var downloaded: URL? {
        switch phase {
        case .file(let url, _, _), .shareOnly(let url, _): return url
        case .loading, .failed: return nil
        }
    }

    @ViewBuilder
    private var content: some View {
        switch phase {
        case .loading:
            VStack(spacing: 16) {
                ProgressView(value: progress)
                    .padding(.horizontal, 32)
                Text("Downloading \(target.name)")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
            }
            .accessibilityElement(children: .combine)
        case .failed(let text):
            VStack(spacing: 16) {
                Text(text)
                    .font(.body)
                    .multilineTextAlignment(.center)
                    .accessibilityIdentifier("filePreviewError")
                Button("Try again") {
                    progress = 0
                    phase = .loading
                    attempt += 1
                }
                .buttonStyle(.bordered)
                .controlSize(.large)
            }
            .padding(24)
        case .shareOnly(_, let text):
            Text(text)
                .font(.body)
                .multilineTextAlignment(.center)
                .padding(24)
                .accessibilityIdentifier("filePreviewShareOnly")
        case .file(let url, let kind, let text):
            switch kind {
            case .html:
                VStack(spacing: 16) {
                    Text("This page runs in a sandbox with no network.")
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .multilineTextAlignment(.center)
                    Button("Open preview") { showingHTML = true }
                        .buttonStyle(.borderedProminent)
                        .accessibilityIdentifier("filePreviewOpenHTML")
                }
                .padding(24)
            case .text:
                ScrollView {
                    Text(text ?? "")
                        .font(.system(.footnote, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .textSelection(.enabled)
                }
            case .webArchive:
                EmptyView() // share only, see start()
            case .other:
                QuickLookPreview(url: url)
            case .unsupported:
                VStack(spacing: 16) {
                    Text("No preview for this file.")
                        .font(.body)
                        .multilineTextAlignment(.center)
                    ShareLink(item: url) {
                        Label("Share", systemImage: "square.and.arrow.up")
                    }
                    .buttonStyle(.borderedProminent)
                    .accessibilityIdentifier("filePreviewUnsupportedShare")
                }
                .padding(24)
                .accessibilityIdentifier("filePreviewUnsupported")
            }
        }
    }

    private func start() async {
        guard case .loading = phase else { return }
        let downloader = FileDownloader()
        do {
            let result = try await downloader.download(
                projectId: target.projectId, path: target.path, source: source
            ) { fraction in
                Task { @MainActor in progress = fraction }
            }
            if Task.isCancelled {
                FileDownloader.discard(result.url)
                return
            }
            let named = FilePreviewKind.kind(projectName: target.name, localName: result.url.lastPathComponent)
            if named == .webArchive {
                phase = .shareOnly(result.url, "This is a saved web page, so it is not opened here. Use Share to open it elsewhere.")
                return
            }
            // A type QuickLook shows goes to QuickLook at any size, as before.
            if named == .other, FilePreviewKind.isQuickLookType(projectName: target.name, localName: result.url.lastPathComponent) {
                phase = .file(result.url, .other, nil)
                return
            }
            guard result.size <= FilePreviewKind.maxTextBytes else {
                phase = .shareOnly(result.url, "This file is too large to show here. Use Share to open it elsewhere.")
                return
            }
            let data = try Data(contentsOf: result.url)
            if named == .other {
                // No known type: text when the bytes are text, else no preview (fix 4).
                let fallback = FilePreviewKind.fallback(for: data)
                phase = .file(result.url, fallback.kind, fallback.text)
            } else {
                phase = .file(result.url, named, String(decoding: data, as: UTF8.self))
            }
        } catch is CancellationError {
            return
        } catch let error as FileDownloadError {
            phase = .failed(Self.downloadText(error))
        } catch {
            phase = .failed(FileRefusalText.text(for: error))
        }
    }

    private static func downloadText(_ error: FileDownloadError) -> String {
        switch error {
        case .tooLarge: return "This file is larger than 100 MB, so the app does not download it."
        case .changedTwice: return "The file changed while it was downloaded. Try again."
        }
    }
}

/// QuickLook for a downloaded file. Used only for types that are not text and not HTML.
struct QuickLookPreview: UIViewControllerRepresentable {
    let url: URL

    func makeCoordinator() -> Coordinator { Coordinator(url: url) }

    func makeUIViewController(context: Context) -> QLPreviewController {
        let controller = QLPreviewController()
        controller.dataSource = context.coordinator
        return controller
    }

    func updateUIViewController(_ controller: QLPreviewController, context: Context) {
        context.coordinator.url = url
        controller.reloadData()
    }

    final class Coordinator: NSObject, QLPreviewControllerDataSource {
        var url: URL

        init(url: URL) {
            self.url = url
        }

        func numberOfPreviewItems(in controller: QLPreviewController) -> Int { 1 }

        func previewController(_ controller: QLPreviewController, previewItemAt index: Int) -> QLPreviewItem {
            url as NSURL
        }
    }
}
