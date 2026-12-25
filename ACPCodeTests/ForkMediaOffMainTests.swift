import Foundation
import Testing
import ACPClient
@testable import ACPCode

/// Which blocks decode image bytes, and how a placeholder is replaced (goals plan 23.5, part F).
struct ForkMediaOffMainTests {
    private let png = "iVBORw0KGgo="

    @Test func imageBlocksAndImageBlobsNeedTheDecoder() {
        #expect(ForkMediaIngest.needsDecode(.image(mimeType: "image/png", data: png, uri: nil)))
        #expect(ForkMediaIngest.needsDecode(.resource(uri: nil, mimeType: "image/png", blob: png, text: nil)))
    }

    @Test func otherBlocksStaySynchronous() {
        #expect(!ForkMediaIngest.needsDecode(.resource(uri: nil, mimeType: "image/png", blob: nil, text: nil)))
        #expect(!ForkMediaIngest.needsDecode(.resource(uri: nil, mimeType: "text/html", blob: nil, text: "<p>x</p>")))
        #expect(!ForkMediaIngest.needsDecode(.resource(uri: nil, mimeType: "text/plain", blob: png, text: nil)))
        #expect(!ForkMediaIngest.needsDecode(.resourceLink(uri: "https://e.com/a", name: nil, title: nil, mimeType: nil, size: nil)))
    }

    @Test func decodedItemTakesThePlaceholderId() {
        let pending = ForkMediaItem(content: ForkMediaIngest.pendingImage.content)
        let decoded = ForkMediaItem(content: .html("<p>ok</p>"))
        let resolved = decoded.replacing(pending: pending.id)
        #expect(resolved.id == pending.id)
        #expect(resolved.fallbackText == "[HTML]")
        guard case .html(let source) = resolved.content else { Issue.record("expected the decoded content"); return }
        #expect(source == "<p>ok</p>")
    }

    @Test func thePendingPlaceholderSaysItIsLoading() {
        guard case .placeholder(_, let detail) = ForkMediaIngest.pendingImage.content else {
            Issue.record("expected a placeholder"); return
        }
        #expect(detail == "Loading image…")
    }
}
