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
            var segmentMemo: [UUID: ChatEntryMappingCache.SegmentItem] = [:]
            if message.role == .assistant {
                // Segments unchanged since the last map reuse their rows (P2.3, row cost). Legacy messages with no
                // `segments` are parsed from content with new ids each time, so they are mapped whole.
                segmentMemo = mapAssistantMessage(
                    message,
                    previous: known[message.id]?.segments ?? [:],
                    into: &mapped
                )
            } else {
                mapMessage(message, into: &mapped)
            }
            entries.append(contentsOf: mapped)
            kept[message.id] = ChatEntryMappingCache.Item(message: message, entries: mapped, segments: segmentMemo)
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
            _ = mapAssistantMessage(message, previous: [:], into: &entries)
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

    /// Maps an assistant message. A content segment whose `AssistantSegment` is equal to the one in `previous`, and whose
    /// message streaming flag is the same, reuses the rows it had before; every other content segment is mapped. The
    /// file-change summary and the streaming indicator are always built from the current segments.
    /// Returns the memo for the next map. It is empty for a legacy message, which has no `segments`.
    private func mapAssistantMessage(
        _ message: ChatMessage,
        previous: [UUID: ChatEntryMappingCache.SegmentItem],
        into entries: inout [ChatEntry]
    ) -> [UUID: ChatEntryMappingCache.SegmentItem] {
        let segments = resolvedSegments(for: message)
        let usesSegmentMemo = !message.segments.isEmpty
        // A file change that waits for an approval stays a tool card (with its buttons), not a summary row.
        let fileChangeSegments = segments.filter {
            FileChangeSummary.isFileChangeSegment($0) && !FileChangeSummary.hasOpenApproval($0)
        }
        let contentSegments = segments.filter {
            !FileChangeSummary.isFileChangeSegment($0) || FileChangeSummary.hasOpenApproval($0)
        }

        var hasVisibleContent = false
        var memo: [UUID: ChatEntryMappingCache.SegmentItem] = [:]

        for segment in contentSegments {
            let produced: [ChatEntry]
            if usesSegmentMemo,
               let old = previous[segment.id],
               old.isStreaming == message.isStreaming,
               old.segment == segment {
                produced = old.entries
            } else {
                var rows: [ChatEntry] = []
                mapContentSegment(segment, of: message, into: &rows)
                cache?.recordSegmentMapping()
                produced = rows
            }
            // A segment makes the message visible exactly when it produces a row. Each case above appends one only when
            // it would have marked the message visible before.
            if !produced.isEmpty {
                hasVisibleContent = true
            }
            if usesSegmentMemo {
                memo[segment.id] = ChatEntryMappingCache.SegmentItem(
                    segment: segment,
                    isStreaming: message.isStreaming,
                    entries: produced
                )
            }
            entries.append(contentsOf: produced)
        }

        let fileChangeItems = FileChangeSummary.items(from: fileChangeSegments)
        if !fileChangeItems.isEmpty {
            entries.append(.fileChanges(messageId: message.id, items: fileChangeItems))
            hasVisibleContent = true
        }

        if message.isStreaming {
            entries.append(.streamingIndicator(messageId: message.id, suffix: hasVisibleContent ? "tail" : "solo"))
        }
        return memo
    }

    /// The rows of one content segment (not a file-change summary segment).
    private func mapContentSegment(_ segment: AssistantSegment, of message: ChatMessage, into entries: inout [ChatEntry]) {
        switch segment.kind {
        case .message:
            if let media = segment.media {
                entries.append(.media(messageId: message.id, segmentId: segment.id, item: media))
                return
            }
            let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return }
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
        case .thought:
            let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return }
            entries.append(.assistantThought(messageId: message.id, segmentId: segment.id, text: text, isStreaming: message.isStreaming))
        case .plan:
            let text = segment.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !text.isEmpty else { return }
            entries.append(.assistantPlan(messageId: message.id, segmentId: segment.id, text: text, isStreaming: message.isStreaming))
        case .toolCall:
            entries.append(.toolCall(messageId: message.id, segment: segment, isStreaming: message.isStreaming))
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
