import Foundation

struct ChatEntryMapper {
    /// Per-message memo (text-performance-plan P2.3). nil maps every message on every call.
    /// A message is a hit only when it `==` the message that was mapped, so the output never differs from a full map.
    private let cache: ChatEntryMappingCache?

    init() {
        self.cache = ChatEntryMappingCache()
    }

    init(cache: ChatEntryMappingCache?) {
        self.cache = cache
    }

    func entries(from messages: [ChatMessage]) -> [ChatEntry] {
        guard let cache else { return entriesUncached(from: messages) }

        let known = cache.snapshot()
        var kept: [UUID: ChatEntryMappingCache.Item] = [:]
        kept.reserveCapacity(messages.count)
        var entries: [ChatEntry] = []
        entries.reserveCapacity(messages.count * 2)

        for message in messages {
            if let item = known[message.id], item.message == message {
                entries.append(contentsOf: item.entries)
                kept[message.id] = item
                continue
            }
            var mapped: [ChatEntry] = []
            mapMessage(message, into: &mapped)
            entries.append(contentsOf: mapped)
            kept[message.id] = ChatEntryMappingCache.Item(message: message, entries: mapped)
        }

        cache.replace(with: kept)
        return entries
    }

    /// The reference mapping: every message, no memo. The golden tests compare `entries(from:)` against this.
    func entriesUncached(from messages: [ChatMessage]) -> [ChatEntry] {
        var entries: [ChatEntry] = []
        entries.reserveCapacity(messages.count * 2)

        for message in messages {
            mapMessage(message, into: &entries)
        }

        return entries
    }

    private func mapMessage(_ message: ChatMessage, into entries: inout [ChatEntry]) {
        switch message.role {
        case .user:
            mapUserMessage(message, into: &entries)
        case .assistant:
            mapAssistantMessage(message, into: &entries)
        case .system:
            mapSystemMessage(message, into: &entries)
        }
    }

    private func mapUserMessage(_ message: ChatMessage, into entries: inout [ChatEntry]) {
        if !message.images.isEmpty {
            entries.append(.userImages(messageId: message.id, images: message.images))
        }

        let text = message.content.trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.isEmpty {
            entries.append(.userText(messageId: message.id, text: text))
        }
    }

    private func mapAssistantMessage(_ message: ChatMessage, into entries: inout [ChatEntry]) {
        let segments = resolvedSegments(for: message)
        let fileChangeSegments = segments.filter { FileChangeSummary.isFileChangeSegment($0) }
        let contentSegments = segments.filter { !FileChangeSummary.isFileChangeSegment($0) }

        var hasVisibleContent = false

        for segment in contentSegments {
            switch segment.kind {
            case .message:
                if let media = segment.media {
                    entries.append(.media(messageId: message.id, segmentId: segment.id, item: media))
                    hasVisibleContent = true
                    continue
                }
                let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !text.isEmpty else { continue }
                entries.append(.assistantMarkdown(messageId: message.id, segmentId: segment.id, text: text))
                // PLAN 5.4: a fenced html block gets its own row with the "HTML preview" button, after the text.
                let htmlBlocks = HTMLFencePrefilter.mayContainHTMLFence(text) ? HTMLFenceScanner.htmlBlocks(in: text) : []
                for (index, html) in htmlBlocks.enumerated() {
                    entries.append(.media(
                        messageId: message.id,
                        segmentId: segment.id,
                        item: ForkMediaItem(content: .html(html)),
                        index: index
                    ))
                }
                hasVisibleContent = true
            case .thought:
                let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !text.isEmpty else { continue }
                entries.append(.assistantThought(messageId: message.id, segmentId: segment.id, text: text, isStreaming: message.isStreaming))
                hasVisibleContent = true
            case .plan:
                let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !text.isEmpty else { continue }
                entries.append(.assistantPlan(messageId: message.id, segmentId: segment.id, text: text, isStreaming: message.isStreaming))
                hasVisibleContent = true
            case .toolCall:
                entries.append(.toolCall(messageId: message.id, segment: segment, isStreaming: message.isStreaming))
                hasVisibleContent = true
            }
        }

        let fileChangeItems = FileChangeSummary.items(from: fileChangeSegments)
        if !fileChangeItems.isEmpty {
            entries.append(.fileChanges(messageId: message.id, items: fileChangeItems))
            hasVisibleContent = true
        }

        if message.isStreaming {
            entries.append(.streamingIndicator(messageId: message.id, suffix: hasVisibleContent ? "tail" : "solo"))
        }
    }

    private func mapSystemMessage(_ message: ChatMessage, into entries: inout [ChatEntry]) {
        let text = message.content.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        entries.append(.system(messageId: message.id, text: text, isError: message.isError))
    }

    private func resolvedSegments(for message: ChatMessage) -> [AssistantSegment] {
        if !message.segments.isEmpty {
            return message.segments
        }

        let parsed = parseAssistantContent(message.content)
        return parsed.compactMap { segment in
            if segment.isToolCall {
                let parsed = parseToolCallDisplay(from: segment.text)
                return AssistantSegment(kind: .toolCall, text: parsed.title, toolCall: parsed)
            }

            let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return nil }
            return AssistantSegment(kind: .message, text: text)
        }
    }

    private struct ContentSegment {
        let text: String
        let isToolCall: Bool
    }

    private func parseAssistantContent(_ content: String) -> [ContentSegment] {
        var segments: [ContentSegment] = []
        var currentText = ""

        let lines = content.components(separatedBy: "\n")
        for line in lines {
            if line.hasPrefix("Tool call:") {
                if !currentText.isEmpty {
                    segments.append(ContentSegment(text: currentText.trimmingCharacters(in: .whitespacesAndNewlines), isToolCall: false))
                    currentText = ""
                }
                segments.append(ContentSegment(text: line, isToolCall: true))
            } else {
                if !currentText.isEmpty {
                    currentText += "\n"
                }
                currentText += line
            }
        }

        if !currentText.isEmpty {
            segments.append(ContentSegment(text: currentText.trimmingCharacters(in: .whitespacesAndNewlines), isToolCall: false))
        }

        return segments
    }

    private func parseToolCallDisplay(from text: String) -> ToolCallDisplay {
        var displayContent = text
        if displayContent.hasPrefix("Tool call: ") {
            displayContent = String(displayContent.dropFirst("Tool call: ".count))
        }

        var toolKind: String? = nil
        if displayContent.hasPrefix("["), let endBracket = displayContent.firstIndex(of: "]") {
            toolKind = String(displayContent[displayContent.index(after: displayContent.startIndex)..<endBracket])
            displayContent = String(displayContent[displayContent.index(after: endBracket)...]).trimmingCharacters(in: .whitespaces)
        }

        var status: String? = nil
        if let statusStart = displayContent.lastIndex(of: "("),
           let statusEnd = displayContent.lastIndex(of: ")"),
           statusStart < statusEnd {
            status = String(displayContent[displayContent.index(after: statusStart)..<statusEnd])
            displayContent = String(displayContent[..<statusStart]).trimmingCharacters(in: .whitespaces)
        }

        return ToolCallDisplay(toolCallId: nil, title: displayContent, kind: toolKind, status: status)
    }
}
