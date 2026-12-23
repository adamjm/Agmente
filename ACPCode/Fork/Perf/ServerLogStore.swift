import Foundation
import Combine

/// The Server Logs lines. Kept apart from AppViewModel so that a new log line redraws only the views that
/// read the log, not the whole app shell (D-136).
@MainActor
final class ServerLogStore: ObservableObject {
    @Published private(set) var lines: [LogLine] = []

    /// Appends one line and drops the oldest lines beyond `limit`. Publishes once.
    func append(_ line: LogLine, limit: Int) {
        var next = lines
        next.append(line)
        if next.count > limit {
            next.removeFirst(next.count - limit)
        }
        lines = next
    }

    /// Replaces every line. Publishes once.
    func replace(_ lines: [LogLine]) {
        self.lines = lines
    }
}
