import Foundation

/// Cuts a very long markdown text to a displayable prefix (docs/design/text-performance-plan.md, P3.1).
///
/// Only the displayed text is cut. The model keeps the full text. The limit counts UTF-16 code units, the unit
/// `NSString.length` uses, so a text of exactly `limit` units is not cut.
enum LongMessageCut {
    struct Result: Equatable {
        let text: String
        let isTruncated: Bool
    }

    /// How many characters before the hard limit the cut may move back to find a paragraph or line break.
    static let lookbackCharacters = 2_000

    /// Whether `text` is longer than `limit`. A `limit` of zero or less means no limit.
    static func exceeds(_ text: String, limit: Int) -> Bool {
        guard limit > 0 else { return false }
        // UTF-16 length never exceeds UTF-8 length, so this answers most texts without counting UTF-16.
        if text.utf8.count <= limit { return false }
        return text.utf16.count > limit
    }

    /// The prefix of `text` to display.
    ///
    /// - The cut never splits a character, so it never splits a UTF-16 surrogate pair or an emoji sequence.
    /// - It moves back to the nearest blank line within `lookbackCharacters`, else the nearest line break, else
    ///   it cuts at the limit.
    /// - Trailing whitespace is dropped.
    /// - A code fence still open at the cut is closed with a fence line, so the prefix never ends in broken markup.
    static func cut(_ text: String, limit: Int) -> Result {
        guard exceeds(text, limit: limit) else { return Result(text: text, isTruncated: false) }

        let hardEnd = characterBoundary(in: text, atOrBeforeUTF16Offset: limit)
        let end = preferredBreak(in: text[..<hardEnd]) ?? hardEnd
        var prefix = String(text[..<end])
        while let last = prefix.last, last.isWhitespace {
            prefix.removeLast()
        }
        if let fence = openFence(in: prefix) {
            prefix += "\n" + String(repeating: fence.character, count: fence.length)
        }
        return Result(text: prefix, isTruncated: true)
    }

    /// The nearest index at or before UTF-16 `offset` that lies on a `Character` boundary.
    private static func characterBoundary(in text: String, atOrBeforeUTF16Offset offset: Int) -> String.Index {
        let utf16 = text.utf16
        var index = utf16.index(utf16.startIndex, offsetBy: min(offset, utf16.count))
        while index > utf16.startIndex {
            if let boundary = index.samePosition(in: text) { return boundary }
            index = utf16.index(before: index)
        }
        return text.startIndex
    }

    /// The index to cut at: the start of the nearest blank-line run, else the nearest line break, within the lookback.
    private static func preferredBreak(in prefix: Substring) -> String.Index? {
        var index = prefix.endIndex
        var steps = 0
        var lineBreak: String.Index?
        while index > prefix.startIndex, steps < lookbackCharacters {
            let previous = prefix.index(before: index)
            if prefix[previous].isNewline {
                if previous > prefix.startIndex, prefix[prefix.index(before: previous)].isNewline {
                    var runStart = previous
                    while runStart > prefix.startIndex, prefix[prefix.index(before: runStart)].isNewline {
                        runStart = prefix.index(before: runStart)
                    }
                    if runStart > prefix.startIndex { return runStart }
                } else if lineBreak == nil, previous > prefix.startIndex {
                    lineBreak = previous
                }
            }
            index = previous
            steps += 1
        }
        return lineBreak
    }

    /// The fence still open at the end of `text`, by the CommonMark rules: a run of three or more backticks or
    /// tildes opens it, and a run of the same character that is at least as long, with nothing after it, closes it.
    static func openFence(in text: String) -> (character: Character, length: Int)? {
        var open: (character: Character, length: Int)?
        for line in text.split(whereSeparator: \.isNewline) {
            let trimmed = line.drop(while: { $0 == " " || $0 == "\t" })
            guard let first = trimmed.first, first == "`" || first == "~" else { continue }
            let run = trimmed.prefix(while: { $0 == first })
            guard run.count >= 3 else { continue }
            let rest = trimmed.dropFirst(run.count)
            if let current = open {
                if first == current.character, run.count >= current.length, rest.allSatisfy(\.isWhitespace) {
                    open = nil
                }
            } else if first == "~" || !rest.contains("`") {
                open = (first, run.count)
            }
        }
        return open
    }
}

/// What a long entry shows, and which long entries a person expanded with "Show more".
///
/// Expanded state is per entry id, like the expanded-thought state in the list view. It is read from the render
/// queue and the main thread, so it takes a lock. It lives apart from the caches, so a theme change that clears or
/// re-keys them leaves it alone.
final class LongMessagePolicy: @unchecked Sendable {
    /// XORed into an expanded long entry's content hash, so caches, the render diff and row tokens see a change.
    /// Differs from the thought-expanded salt in `HighPerformanceChatListView`, so the two can combine.
    static let expandedHashSalt = 0x2545F491

    private let lock = NSLock()
    private var limitValue: Int
    private var ids: Set<String> = []

    init(limit: Int = ChatRendererConfig.default.maxMarkdownCharacters) {
        limitValue = limit
    }

    var limit: Int {
        get {
            lock.lock()
            defer { lock.unlock() }
            return limitValue
        }
        set {
            lock.lock()
            limitValue = newValue
            lock.unlock()
        }
    }

    func isExpanded(_ id: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return ids.contains(id)
    }

    /// Marks `id` expanded. Returns whether this changed anything.
    @discardableResult
    func expand(_ id: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return ids.insert(id).inserted
    }

    /// Whether the entry shows only a prefix now: it is over the limit and was not expanded.
    func isTruncated(id: String, text: String) -> Bool {
        let (limit, expanded) = snapshot(id)
        return !expanded && LongMessageCut.exceeds(text, limit: limit)
    }

    /// Whether the entry is over the limit and was expanded (its hash carries `expandedHashSalt`).
    func isExpandedLong(id: String, text: String) -> Bool {
        let (limit, expanded) = snapshot(id)
        return expanded && LongMessageCut.exceeds(text, limit: limit)
    }

    /// The text to parse and draw: the cut prefix of a long entry that was not expanded, else all of `text`.
    func displayText(id: String, text: String) -> String {
        let (limit, expanded) = snapshot(id)
        guard !expanded, LongMessageCut.exceeds(text, limit: limit) else { return text }
        return LongMessageCut.cut(text, limit: limit).text
    }

    /// Forgets every id not in `liveIds`, so removed entries do not accumulate.
    func prune(keeping liveIds: Set<String>) {
        lock.lock()
        ids.formIntersection(liveIds)
        lock.unlock()
    }

    var expandedCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return ids.count
    }

    private func snapshot(_ id: String) -> (limit: Int, expanded: Bool) {
        lock.lock()
        defer { lock.unlock() }
        return (limitValue, ids.contains(id))
    }
}
