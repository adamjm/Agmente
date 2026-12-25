#if canImport(UIKit)
import UIKit
import ListViewKit
import MarkdownView
import ACP
import ACPClient

enum MarkdownStyle {
    case assistant
    case thought
    case plan

    var backgroundColor: UIColor {
        switch self {
        case .assistant:
            // Bob's prose sits on the page with no card.
            return .clear
        case .thought:
            return UIColor.systemGray6
        case .plan:
            return UIColor.systemBlue.withAlphaComponent(0.08)
        }
    }

    var horizontalPadding: CGFloat {
        switch self {
        case .assistant:
            return 0
        case .thought, .plan:
            return 10
        }
    }

    var verticalPadding: CGFloat {
        switch self {
        case .assistant:
            return 8
        case .thought, .plan:
            return 10
        }
    }
}

final class HighPerformanceChatListView: UIView {
    static let rowInsets = UIEdgeInsets(top: 0, left: 14, bottom: 12, right: 14)
    private static let thoughtExpandedHashSalt = 0x5F3759DF
    private let updateQueue = DispatchQueue(label: "acpcode.chat.render.queue", qos: .userInteractive)
    /// Drops a render pass that a newer `render` call has replaced (text-performance-plan P2.1).
    private let renderGate = LatestWinsGate()

    private lazy var listView: ListViewKit.ListView<ChatEntry> = .init()
    /// Measured height rows (height-cache misses), for tests.
    private var rowMeasurementCount = 0
    /// Rows measured while the last snapshot was applied, before the list's background measuring.
    private var rowsMeasuredByLastApply = 0

    private let mapper = ChatEntryMapper()
    /// Which long entries show only a cut prefix and which the person expanded (text-performance-plan P3.1).
    private let longMessages: LongMessagePolicy
    private let markdownCache: ChatMarkdownPackageCache
    private let heightCache = ChatHeightCache()
    /// Which rows are shown: the last `ChatWindow.pageSize` rows, or from the held id (long-thread-performance-plan, section 3).
    private var chatWindow = ChatWindow()
    /// The entry ids of the last completed render, so caches are pruned only when an id went away (P3.3).
    private var lastLiveEntryIds: Set<String> = []

    private lazy var sizingLabel: UILabel = {
        let label = UILabel()
        label.numberOfLines = 0
        return label
    }()

    private lazy var sizingMarkdownView: MarkdownTextView = {
        let view = MarkdownTextView()
        view.throttleInterval = 1 / 60
        return view
    }()

    private var rawEntries: [ChatEntry] = []
    private var entries: [ChatEntry] = []
    private var renderedEntries: [ChatEntry] = []
    private var pendingEntries: [ChatEntry]?
    private var pendingEntriesAnimated: Bool = false
    private var pendingScrollToBottomAnimated: Bool = false
    private var expandedThoughtEntryIds: Set<String> = []
    private var isAutoScrollingToBottom = true
    private var autoScrollTolerance: CGFloat = 4
    private var lastReportedAtBottom: Bool?
    private var isAtBottomCheckScheduled = false

    var actionHandlers: ChatEntryActionHandlers = .none
    var config: ChatRendererConfig = .default {
        didSet {
            autoScrollTolerance = config.autoScrollTolerance
            if longMessages.limit != config.maxMarkdownCharacters {
                longMessages.limit = config.maxMarkdownCharacters
                markdownCache.removeAll()
                heightCache.removeAll()
                listView.reloadData()
            }
        }
    }

    var onAtBottomChanged: ((Bool) -> Void)?

    /// Runs when a person starts dragging the transcript. Not called for programmatic scrolls.
    /// Defaults to dropping the composer keyboard: UIKit's interactive dismissal cannot reach the SwiftUI TextEditor.
    var onUserDragBegan: @MainActor () -> Void = { ForkKeyboard.dismiss() }

    /// Changes whenever `theme` changes. Read on the main thread, passed to background parsing as a value.
    private var themeVersion = 0
    private var thoughtThemeCache: (version: Int, theme: MarkdownTheme)?

    /// The thought theme for the current `theme`, made once per theme instead of once per row configure.
    private func currentThoughtTheme() -> MarkdownTheme {
        if let cached = thoughtThemeCache, cached.version == themeVersion {
            return cached.theme
        }
        let made = Self.makeThoughtMarkdownTheme(from: theme)
        thoughtThemeCache = (themeVersion, made)
        return made
    }

    private(set) var theme: MarkdownTheme = ForkMarkdownTheme.make() {
        didSet {
            // The markdown cache keys on this version, so a new theme never reuses a package made for the old one.
            themeVersion &+= 1
            listView.reloadData()
        }
    }

    override init(frame: CGRect) {
        let longMessages = LongMessagePolicy()
        self.longMessages = longMessages
        self.markdownCache = ChatMarkdownPackageCache(longMessages: longMessages)
        super.init(frame: frame)
        backgroundColor = .clear

        autoScrollTolerance = config.autoScrollTolerance

        listView.delegate = self
        listView.estimatedRowHeight = 60
        registerRows()
        listView.backgroundColor = .clear
        listView.alwaysBounceVertical = true
        listView.alwaysBounceHorizontal = false
        listView.showsVerticalScrollIndicator = true
        listView.showsHorizontalScrollIndicator = false
        listView.contentInsetAdjustmentBehavior = .never
        // Keyboard follows a slow drag interactively. A drag that begins also dismisses it outright via
        // onUserDragBegan (scrollViewWillBeginDragging), because the SwiftUI TextEditor composer is outside this scroll view.
        listView.keyboardDismissMode = .interactive

        addSubview(listView)
        listView.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            listView.leadingAnchor.constraint(equalTo: leadingAnchor),
            listView.trailingAnchor.constraint(equalTo: trailingAnchor),
            listView.topAnchor.constraint(equalTo: topAnchor),
            listView.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func setTheme(_ theme: MarkdownTheme) {
        self.theme = theme
    }

    func updateContentInsets(_ insets: UIEdgeInsets) {
        listView.contentInset = insets
        listView.scrollIndicatorInsets = insets
    }

    func render(
        messages: [ChatMessage],
        animated: Bool = true,
        scrollToBottomAnimated: Bool? = nil,
        isReplayingHistory: Bool = false
    ) {
        let scrollToBottomAnimated = scrollToBottomAnimated ?? animated
        let theme = self.theme
        let thoughtTheme = currentThoughtTheme()
        let version = themeVersion
        let anchor = !isReplayingHistory
        // Copies taken on the main thread. The background pass reads only these values, never the view's state.
        let windowCopy = chatWindow
        let expandedThoughtIds = expandedThoughtEntryIds
        let longMessages = self.longMessages
        let ticket = renderGate.begin()
        updateQueue.async { [weak self] in
            guard let self, self.renderGate.isCurrent(ticket) else { return } // a newer pass will run with newer messages
            let newEntries = ChatPerf.interval("map entries") { self.mapper.entries(from: messages) }

            // Parse only the rows the window shows, and only the thoughts the person expanded.
            var passWindow = windowCopy
            passWindow.hold(newEntries, anchor: anchor)
            let start = passWindow.startIndex(in: newEntries)
            let toParse: [ChatEntry] = newEntries[start...].compactMap { entry in
                guard entry.kind == .assistantMarkdown || entry.kind == .assistantThought || entry.kind == .assistantPlan else {
                    return nil
                }
                guard !entry.text.isEmpty else { return nil }
                if entry.kind == .assistantThought, !expandedThoughtIds.contains(entry.id) { return nil }
                return Self.displayEntry(entry, expandedThoughtIds: expandedThoughtIds, longMessages: longMessages)
            }
            markdownCache.ensureCapacity(toParse.count)
            for entry in toParse {
                let entryTheme = entry.kind == .assistantThought ? thoughtTheme : theme
                _ = markdownCache.package(for: entry, theme: entryTheme, themeVersion: version)
            }

            DispatchQueue.main.async { [weak self] in
                guard let self, self.renderGate.isCurrent(ticket) else { return }
                self.rawEntries = newEntries
                self.chatWindow.hold(newEntries, anchor: anchor)
                self.pruneExpandedThoughtState(using: newEntries)
                self.pruneCaches(using: newEntries)
                let visibleEntries = self.visibleEntries(from: newEntries)
                if visibleEntries == self.renderedEntries {
                    self.flushPendingEntriesIfPossible()
                    return
                }
                self.applyEntries(
                    visibleEntries,
                    animated: animated,
                    scrollToBottomAnimated: scrollToBottomAnimated
                )
            }
        }
    }

    func scrollToBottom(animated: Bool = true) {
        let target = listView.maximumContentOffset
        if abs(listView.contentOffset.y - target.y) <= 0.5 {
            isAutoScrollingToBottom = true
            reportAtBottomIfChanged(true)
            return
        }
        // The list measures the last rows before it moves, which matters now that unmeasured rows are estimates.
        listView.scrollToBottom(animated: animated)
        isAutoScrollingToBottom = true
        reportAtBottomIfChanged(true)
    }

    private func updateAutoScrollingFromCurrentOffset() {
        let isNearBottom = isContentOffsetNearBottom()
        if isNearBottom {
            isAutoScrollingToBottom = true
        }
        reportAtBottomIfChanged(isNearBottom)
        flushPendingEntriesIfPossible()
    }

    private func isContentOffsetNearBottom() -> Bool {
        abs(listView.contentOffset.y - listView.maximumContentOffset.y) <= autoScrollTolerance
    }

    private func reportAtBottomIfChanged(_ isAtBottom: Bool) {
        guard lastReportedAtBottom != isAtBottom else { return }
        lastReportedAtBottom = isAtBottom
        onAtBottomChanged?(isAtBottom)
    }

    /// Called when a user drag on the transcript begins.
    func transcriptDidBeginUserDrag() {
        onUserDragBegan()
    }

    private func isThoughtExpanded(for entry: ChatEntry) -> Bool {
        expandedThoughtEntryIds.contains(entry.id)
    }

    private func pruneExpandedThoughtState(using entries: [ChatEntry]) {
        let validIds = Set(entries.lazy.filter { $0.kind == .assistantThought }.map(\.id))
        expandedThoughtEntryIds.formIntersection(validIds)
    }

    /// Drops cached packages, heights and "Show more" state of entry ids that left the transcript (P3.3).
    /// Runs only when an id went away, so a streaming chunk (no id change) pays one set comparison.
    private func pruneCaches(using entries: [ChatEntry]) {
        let liveIds = Set(entries.map(\.id))
        defer { lastLiveEntryIds = liveIds }
        guard !lastLiveEntryIds.isSubset(of: liveIds) else { return }
        longMessages.prune(keeping: liveIds)
        markdownCache.prune(keeping: liveIds)
        heightCache.prune(keeping: liveIds)
    }

    /// The entries the list shows: the window's rows, mapped for expand state, with "Show earlier" first when rows are hidden.
    /// The cut happens here, after the mapping, so expand state survives it (long-thread-performance-plan, section 3).
    private func visibleEntries(from rawEntries: [ChatEntry]) -> [ChatEntry] {
        let start = chatWindow.startIndex(in: rawEntries)
        var visible: [ChatEntry] = []
        visible.reserveCapacity(rawEntries.count - start + 1)
        if start > 0 {
            visible.append(.showEarlier(hidden: start))
        }
        // The list traps on a repeated id. None is produced today; drop one rather than crash on it.
        var seenIds = Set<String>()
        for entry in rawEntries[start...] where seenIds.insert(entry.id).inserted {
            visible.append(Self.displayEntry(entry, expandedThoughtIds: expandedThoughtEntryIds, longMessages: longMessages))
        }
        return visible
    }

    /// One entry as the list shows it: the expanded salt for an expanded thought or long entry.
    private static func displayEntry(
        _ entry: ChatEntry,
        expandedThoughtIds: Set<String>,
        longMessages: LongMessagePolicy
    ) -> ChatEntry {
        var visible = entry
        if entry.kind == .assistantThought, expandedThoughtIds.contains(entry.id) {
            visible = visible.withContentHashSalt(thoughtExpandedHashSalt)
        }
        // An expanded long entry changes its hash, so the diff, the caches and the row token all see the change.
        let isLongKind = entry.kind == .assistantMarkdown || entry.kind == .assistantThought || entry.kind == .assistantPlan
        if isLongKind, longMessages.isExpandedLong(id: entry.id, text: entry.text) {
            visible = visible.withContentHashSalt(LongMessagePolicy.expandedHashSalt)
        }
        return visible
    }

    /// "Show earlier": 200 more rows above the first shown row. The reader keeps the row they were looking at.
    private func showEarlierRows() {
        isAutoScrollingToBottom = false
        pendingEntries = nil
        pendingEntriesAnimated = false
        pendingScrollToBottomAnimated = false

        chatWindow.showEarlier(rawEntries)
        applyEntries(visibleEntries(from: rawEntries), animated: false, scrollToBottomAnimated: false)
        reportAtBottomIfChanged(isContentOffsetNearBottom())
    }

    /// The first shown row that is not the "Show earlier" row, with its distance from the top of the visible area.
    private func firstVisibleContentRow() -> (id: String, offset: CGFloat)? {
        for index in listView.indicesForVisibleRows where index < renderedEntries.count {
            let entry = renderedEntries[index]
            guard entry.kind != .showEarlier else { continue }
            return (entry.id, listView.rectForRow(at: index).minY - listView.contentOffset.y)
        }
        return nil
    }

    /// The height of the "Show more" control when the entry shows only a cut prefix, else zero.
    private func showMoreHeight(for entry: ChatEntry) -> CGFloat {
        longMessages.isTruncated(id: entry.id, text: entry.text) ? ShowMoreControl.height() : 0
    }

    /// The row's "Show more" handler when the entry shows only a cut prefix, else nil.
    private func showMoreHandler(for entry: ChatEntry) -> (() -> Void)? {
        guard longMessages.isTruncated(id: entry.id, text: entry.text) else { return nil }
        let entryId = entry.id
        return { [weak self] in self?.expandLongMessage(entryId: entryId) }
    }

    /// Shows the whole text of one long entry. The state is per entry id and outlives re-renders and theme changes.
    private func expandLongMessage(entryId: String) {
        guard longMessages.expand(entryId) else { return }
        // The entry grows downward from where the person tapped, so do not jump to the bottom of a long text.
        isAutoScrollingToBottom = false
        let visibleEntries = visibleEntries(from: rawEntries)
        guard visibleEntries != renderedEntries else { return }
        applyEntries(visibleEntries, animated: false, scrollToBottomAnimated: false)
    }

    private func toggleThoughtExpansion(entryId: String) {
        guard let entry = rawEntries.first(where: { $0.id == entryId && $0.kind == .assistantThought }) else {
            return
        }

        if expandedThoughtEntryIds.contains(entryId) {
            expandedThoughtEntryIds.remove(entryId)
        } else {
            expandedThoughtEntryIds.insert(entryId)
        }

        let visibleEntries = visibleEntries(from: rawEntries)
        guard visibleEntries != renderedEntries else { return }
        heightCache.removeAll()
        applyEntries(
            visibleEntries,
            animated: true,
            scrollToBottomAnimated: true
        )
    }

    private func applyEntries(
        _ visibleEntries: [ChatEntry],
        animated: Bool,
        scrollToBottomAnimated: Bool
    ) {
        if shouldDeferEntriesApplication() {
            pendingEntries = visibleEntries
            pendingEntriesAnimated = pendingEntriesAnimated || animated
            pendingScrollToBottomAnimated = pendingScrollToBottomAnimated || scrollToBottomAnimated
            return
        }

        pendingEntries = nil
        pendingEntriesAnimated = false
        pendingScrollToBottomAnimated = false
        let measuredBefore = rowMeasurementCount
        ChatPerf.interval("apply snapshot") {
            applyKeepingReader(visibleEntries, animated: animated)
        }
        if isAutoScrollingToBottom {
            scrollToBottom(animated: scrollToBottomAnimated)
        }
        rowsMeasuredByLastApply = rowMeasurementCount - measuredBefore
    }

    /// Gives the list its rows. When the list is not following the bottom, the first row on screen stays where it
    /// is: the library adds the growth of a row cut off at the top to the offset, which moves the text being read
    /// ("Show more", a streaming reply, a tool card receiving its output).
    private func applyKeepingReader(_ newEntries: [ChatEntry], animated: Bool) {
        // Read the anchor first: it is looked up by index in the rows shown now.
        let anchor = isAutoScrollingToBottom ? nil : firstVisibleContentRow()
        renderedEntries = newEntries
        entries = newEntries
        listView.apply(newEntries, animated: animated)
        guard let anchor, newEntries.contains(where: { $0.id == anchor.id }) else { return }
        listView.layoutIfNeeded()
        let minY = listView.minimumContentOffset.y
        let maxY = listView.maximumContentOffset.y
        let target = min(max(listView.rectForRow(with: anchor.id).minY - anchor.offset, minY), maxY)
        guard abs(listView.contentOffset.y - target) > 0.5 else { return }
        listView.setContentOffset(CGPoint(x: listView.contentOffset.x, y: target), animated: false)
    }

    private func shouldDeferEntriesApplication() -> Bool {
        if isAutoScrollingToBottom {
            return false
        }
        return listView.isTracking || listView.isDragging || listView.isDecelerating
    }

    private func flushPendingEntriesIfPossible() {
        guard !shouldDeferEntriesApplication() else { return }
        guard let pendingEntries else { return }
        let animated = pendingEntriesAnimated
        let scrollToBottomAnimated = pendingScrollToBottomAnimated
        self.pendingEntries = nil
        pendingEntriesAnimated = false
        pendingScrollToBottomAnimated = false

        guard renderedEntries != pendingEntries else { return }

        applyKeepingReader(pendingEntries, animated: animated)
        if isAutoScrollingToBottom {
            scrollToBottom(animated: scrollToBottomAnimated)
        }
    }

    private func boundingHeight(for text: String, font: UIFont, width: CGFloat, lineLimit: Int = 0) -> CGFloat {
        sizingLabel.font = font
        sizingLabel.numberOfLines = lineLimit
        sizingLabel.text = text
        return ceil(sizingLabel.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height)
    }

    private static func makeThoughtMarkdownTheme(from baseTheme: MarkdownTheme) -> MarkdownTheme {
        var thoughtTheme = baseTheme
        let thoughtBodyFont = baseTheme.fonts.footnote.withWeight(.medium)
        thoughtTheme.align(to: thoughtBodyFont.pointSize)
        thoughtTheme.fonts.body = thoughtBodyFont
        thoughtTheme.fonts.bold = thoughtBodyFont
        thoughtTheme.fonts.italic = thoughtBodyFont
        thoughtTheme.fonts.footnote = thoughtBodyFont
        thoughtTheme.fonts.codeInline = UIFont.monospacedSystemFont(ofSize: thoughtBodyFont.pointSize, weight: .medium)
        thoughtTheme.fonts.code = UIFont.monospacedSystemFont(
            ofSize: ceil(thoughtBodyFont.pointSize * MarkdownTheme.codeScale),
            weight: .medium
        )
        return thoughtTheme
    }
}

// MARK: - Test access

extension HighPerformanceChatListView {
    /// The entry ids of the rows the list shows, in order (including "Show earlier").
    var renderedEntryIdsForTesting: [String] { renderedEntries.map(\.id) }

    /// The markdown cache this view parses into.
    var markdownCacheForTesting: ChatMarkdownPackageCache { markdownCache }

    /// The frame of a shown row, in the list's content coordinates.
    func rowRectForTesting(id: String) -> CGRect { listView.rectForRow(with: id) }

    var contentOffsetYForTesting: CGFloat { listView.contentOffset.y }

    /// What a tap on "Show earlier" does.
    func showEarlierForTesting() { showEarlierRows() }

    /// What a tap on "Show more" does.
    func showMoreForTesting(entryId: String) { expandLongMessage(entryId: entryId) }

    func setContentOffsetYForTesting(_ y: CGFloat) {
        listView.setContentOffset(CGPoint(x: listView.contentOffset.x, y: y), animated: false)
    }

    /// Scrolls the list to its top, as a person does by dragging.
    func scrollToTopForTesting() {
        listView.setContentOffset(listView.minimumContentOffset, animated: false)
    }

    /// The first shown row that is not "Show earlier", with its offset from the top of the visible area.
    func firstVisibleContentRowForTesting() -> (id: String, offset: CGFloat)? {
        firstVisibleContentRow()
    }

    /// How many times a row was measured (a height cache miss).
    var rowMeasurementCountForTesting: Int { rowMeasurementCount }

    var rowsMeasuredByLastApplyForTesting: Int { rowsMeasuredByLastApply }
}

extension HighPerformanceChatListView: UIScrollViewDelegate {
    func scrollViewWillBeginDragging(_ scrollView: UIScrollView) {
        isAutoScrollingToBottom = false
        reportAtBottomIfChanged(false)
        transcriptDidBeginUserDrag()
    }

    func scrollViewDidEndDecelerating(_ scrollView: UIScrollView) {
        updateAutoScrollingFromCurrentOffset()
    }

    func scrollViewDidEndDragging(_ scrollView: UIScrollView, willDecelerate decelerate: Bool) {
        if !decelerate {
            updateAutoScrollingFromCurrentOffset()
        }
    }

    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        scheduleAtBottomCheck()
    }

    /// Checked one run loop turn later: while the list measures rows in the background it moves the offset before
    /// it updates the content size, so a check made here would compare the new offset with the old size.
    private func scheduleAtBottomCheck() {
        guard !isAtBottomCheckScheduled else { return }
        isAtBottomCheckScheduled = true
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.isAtBottomCheckScheduled = false
            self.reportAtBottomIfChanged(self.isContentOffsetNearBottom())
        }
    }
}

// MARK: - Rows

extension HighPerformanceChatListView {
    /// One registration per entry kind. Each `when` predicate matches one kind, so a row is never ambiguous.
    private func registerRows() {
        listView.rows {
            row(UserTextRowView.self, for: .userText)
            row(UserImagesRowView.self, for: .userImages)
            row(MarkdownRowView.self, for: .assistantMarkdown)
            row(ThoughtRowView.self, for: .assistantThought)
            row(PlanRowView.self, for: .assistantPlan)
            row(ToolCallRowView.self, for: .toolCall)
            row(FileChangesRowView.self, for: .fileChanges)
            row(ForkMediaRowView.self, for: .media)
            row(SystemRowView.self, for: .system)
            row(ErrorRowView.self, for: .error)
            row(StreamingIndicatorRowView.self, for: .streamingIndicator)
            row(ShowEarlierRowView.self, for: .showEarlier)
        }
    }

    private func row<RowView: ListViewKit.ListRowView>(
        _: RowView.Type,
        for kind: ChatEntry.Kind
    ) -> ListRow<ChatEntry, RowView> {
        ListRow<ChatEntry, RowView>()
            .when { $0.kind == kind }
            .height { [weak self] entry, context in
                guard let self else { return 0 }
                return ChatPerf.interval("heightFor") { self.rowHeight(for: entry, listWidth: context.width) }
            }
            .configure { [weak self] view, entry, _ in self?.configure(view, with: entry) }
    }

    private func rowHeight(for entry: ChatEntry, listWidth: CGFloat) -> CGFloat {
        let width = max(0, listWidth - Self.rowInsets.left - Self.rowInsets.right)
        if width <= 0 {
            return 0
        }

        let sizeCategory = traitCollection.preferredContentSizeCategory.rawValue
        if let cached = heightCache.height(for: entry, width: width, sizeCategory: sizeCategory) {
            return cached
        }
        rowMeasurementCount += 1

        let height: CGFloat
        switch entry.kind {
        case .userText:
            let maxBubbleWidth = max(0, width - 50)
            let textWidth = max(0, maxBubbleWidth - 20)
            let textHeight = boundingHeight(for: entry.text, font: .preferredFont(forTextStyle: .callout), width: textWidth)
            height = textHeight + 14

        case .userImages:
            height = 80

        case .assistantMarkdown:
            sizingMarkdownView.theme = theme
            let package = markdownCache.package(for: entry, theme: theme, themeVersion: themeVersion)
            sizingMarkdownView.setMarkdownManually(package)
            let markdownWidth = max(0, width - (MarkdownStyle.assistant.horizontalPadding * 2))
            let size = sizingMarkdownView.boundingSize(for: markdownWidth)
            height = ceil(size.height) + (MarkdownStyle.assistant.verticalPadding * 2) + showMoreHeight(for: entry)

        case .assistantPlan:
            sizingMarkdownView.theme = theme
            let package = markdownCache.package(for: entry, theme: theme, themeVersion: themeVersion)
            sizingMarkdownView.setMarkdownManually(package)
            let markdownWidth = max(0, width - (MarkdownStyle.plan.horizontalPadding * 2))
            let size = sizingMarkdownView.boundingSize(for: markdownWidth)
            height = ceil(size.height) + (MarkdownStyle.plan.verticalPadding * 2) + showMoreHeight(for: entry)

        case .assistantThought:
            let isExpanded = isThoughtExpanded(for: entry)
            if isExpanded {
                let thoughtTheme = currentThoughtTheme()
                sizingMarkdownView.theme = thoughtTheme
                let package = markdownCache.package(for: entry, theme: thoughtTheme, themeVersion: themeVersion)
                sizingMarkdownView.setMarkdownManually(package)
                let markdownWidth = max(0, width - (ThoughtRowView.horizontalPadding * 2))
                let markdownSize = sizingMarkdownView.boundingSize(for: markdownWidth)
                height = ThoughtRowView.collapsedHeight + ThoughtRowView.contentSpacing + ceil(markdownSize.height) + ThoughtRowView.bottomPadding + showMoreHeight(for: entry)
            } else {
                height = ThoughtRowView.collapsedHeight
            }

        case .toolCall:
            let payload = ToolCallRowView.Payload(entry: entry, fileContext: actionHandlers.fileContext)
            height = ToolCallRowView.estimatedHeight(for: payload, width: width)

        case .fileChanges:
            height = FileChangesRowView.estimatedHeight(for: entry.fileChanges, width: width)

        case .media:
            height = entry.media.map { ForkMediaRowView.height(for: $0, width: width) } ?? 0

        case .system, .error:
            let textHeight = boundingHeight(for: entry.text, font: .preferredFont(forTextStyle: .footnote), width: width - 16)
            height = textHeight + 16

        case .streamingIndicator:
            height = 34

        case .showEarlier:
            height = ShowEarlierRowView.height
        }

        let finalHeight = height + Self.rowInsets.bottom
        heightCache.store(height: finalHeight, for: entry, width: width, sizeCategory: sizeCategory)
        return finalHeight
    }

    /// Fills a row view with its entry. A plan row is a MarkdownRowView and an error row is a SystemRowView, so their cases cover them.
    private func configure(_ rowView: ListViewKit.ListRowView, with entry: ChatEntry) {
        switch rowView {
        case let row as UserTextRowView:
            row.text = entry.text

        case let row as UserImagesRowView:
            row.images = entry.images

        case let row as MarkdownRowView:
            let package = markdownCache.package(for: entry, theme: theme, themeVersion: themeVersion)
            row.setMarkdown(
                package,
                theme: theme,
                renderToken: "\(entry.id)#\(entry.contentHash)",
                onShowMore: showMoreHandler(for: entry)
            )

        case let row as ThoughtRowView:
            let thoughtTheme = currentThoughtTheme()
            // A collapsed thought shows no text, so it is not parsed (long-thread-performance-plan, section 3, item 8).
            let isExpanded = isThoughtExpanded(for: entry)
            let package = isExpanded
                ? markdownCache.package(for: entry, theme: thoughtTheme, themeVersion: themeVersion)
                : nil
            row.configure(
                markdown: package,
                theme: thoughtTheme,
                renderToken: "\(entry.id)#\(entry.contentHash)",
                isExpanded: isExpanded,
                isStreaming: entry.isStreaming,
                onShowMore: showMoreHandler(for: entry),
                onToggle: { [weak self] in
                    self?.toggleThoughtExpansion(entryId: entry.id)
                }
            )

        case let row as ToolCallRowView:
            let payload = ToolCallRowView.Payload(entry: entry, fileContext: actionHandlers.fileContext)
            row.configure(
                payload: payload,
                onACPPermission: { [weak self] requestId, optionId in
                    self?.actionHandlers.onACPPermissionResponse?(requestId, optionId)
                },
                onJSONRPCPermission: { [weak self] requestId, optionId in
                    self?.actionHandlers.onJSONRPCPermissionResponse?(requestId, optionId)
                },
                onApprove: { [weak self] requestId, acceptForSession in
                    self?.actionHandlers.onApproveRequest?(requestId, acceptForSession)
                },
                onDecline: { [weak self] requestId in
                    self?.actionHandlers.onDeclineRequest?(requestId)
                },
                onOpenFile: { [weak self] path in
                    self?.actionHandlers.onOpenFile?(path)
                }
            )

        case let row as FileChangesRowView:
            row.configure(
                items: entry.fileChanges,
                onUndo: { [weak self] in
                    self?.actionHandlers.onUndoFileChanges?()
                },
                onReview: { [weak self] items in
                    self?.actionHandlers.onReviewFileChanges?(items)
                },
                onTurnDiff: actionHandlers.canTurnDiff?(entry.messageId) == true
                    ? { [weak self] in self?.actionHandlers.onTurnDiff?(entry.messageId) }
                    : nil
            )

        case let row as ForkMediaRowView:
            if let media = entry.media {
                row.configure(item: media, onPreviewHTML: actionHandlers.onPreviewHTML)
            }

        case let row as SystemRowView:
            row.text = entry.text

        case let row as StreamingIndicatorRowView:
            row.text = entry.text

        case let row as ShowEarlierRowView:
            row.configure(title: entry.text) { [weak self] in
                self?.showEarlierRows()
            }

        default:
            break
        }
    }
}
#elseif canImport(AppKit)
import AppKit
import MarkdownView
import ACP
import ACPClient

final class HighPerformanceChatListView: NSView {
    static let rowInsets = NSEdgeInsets(top: 0, left: 14, bottom: 12, right: 14)

    var actionHandlers: ChatEntryActionHandlers = .none
    var config: ChatRendererConfig = .default
    var onAtBottomChanged: ((Bool) -> Void)?

    private(set) var theme: MarkdownTheme = .default

    func setTheme(_ theme: MarkdownTheme) {
        self.theme = theme
    }

    func updateContentInsets(_ insets: NSEdgeInsets) {
        // No-op on macOS fallback renderer.
    }

    func render(
        messages: [ChatMessage],
        animated: Bool = true,
        scrollToBottomAnimated: Bool? = nil,
        isReplayingHistory: Bool = false
    ) {
        onAtBottomChanged?(true)
    }

    func scrollToBottom(animated: Bool = true) {
        onAtBottomChanged?(true)
    }
}
#endif
