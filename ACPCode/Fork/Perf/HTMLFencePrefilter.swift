import Foundation

/// A cheap necessary condition for `HTMLFenceScanner` to find a block (docs/design/text-performance-plan.md, P2.3).
///
/// The scanner's pattern is `(?m)^[ \t]{0,3}```[ \t]*(?:html|htm)[^\n]*\n...` with `.caseInsensitive`. A match therefore
/// needs three backticks in a row, then spaces or tabs, then `htm` in any ASCII case. This scan looks for exactly that
/// and nothing weaker or stronger on the parts it checks, so it never rejects text the scanner would match. It ignores
/// the line-start, the closing fence and the size limit, which only make the scanner stricter. When it says no, the
/// scanner's result is `[]` and the regex is skipped; when it says yes the scanner runs unchanged.
///
/// Scans UTF-8 bytes (a backtick, space, tab and the letters h, t, m are single ASCII bytes and never occur inside a
/// multi-byte sequence), so it needs no Unicode case folding. No non-ASCII character case-folds to h, t or m.
enum HTMLFencePrefilter {
    static func mayContainHTMLFence(_ text: String) -> Bool {
        var text = text
        return text.withUTF8 { scan($0) }
    }

    private static func scan(_ bytes: UnsafeBufferPointer<UInt8>) -> Bool {
        let count = bytes.count
        guard count >= 6 else { return false } // "```htm"
        let tick: UInt8 = 0x60
        var index = 0
        while index + 2 < count {
            guard bytes[index] == tick else {
                index += 1
                continue
            }
            guard bytes[index + 1] == tick, bytes[index + 2] == tick else {
                // Skip past the run's first byte; a longer run is revisited from its next byte.
                index += 1
                continue
            }
            var next = index + 3
            while next < count, bytes[next] == 0x20 || bytes[next] == 0x09 { next += 1 }
            if next + 2 < count,
               bytes[next] | 0x20 == 0x68, // h
               bytes[next + 1] | 0x20 == 0x74, // t
               bytes[next + 2] | 0x20 == 0x6D { // m
                return true
            }
            index += 1
        }
        return false
    }
}
