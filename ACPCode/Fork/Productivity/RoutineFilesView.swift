import SwiftUI

// Builder: files (docs/design/productivity-area-plan.md, 6.12). Read and edit the two routine files.
// Permissions are not in these files. The model is in this file, beside the view that uses it.

enum RoutineFileKind: String, CaseIterable, Identifiable {
    case agent = "agent.md"
    case skill = "SKILL.md"

    var id: String { rawValue }
}

enum RoutineFileRules {
    static let maxBytes = 64 * 1024
    /// The list keeps the newest versions only.
    static let maxVersions = 20

    static func isWithinLimit(_ text: String) -> Bool {
        text.utf8.count <= maxBytes
    }

    /// Blank-line separated, so VoiceOver reads one element per paragraph. No text is changed.
    static func paragraphs(_ text: String) -> [String] {
        text.components(separatedBy: "\n\n")
    }
}

/// A line diff, for "Compare". Both sides are split on newlines.
enum RoutineLineDiff {
    enum Kind: Equatable {
        case same
        case added
        case removed
    }

    struct Line: Equatable {
        let kind: Kind
        let text: String
    }

    /// Longer files are not compared line by line. The table is sized by the line count squared.
    static let maxLines = 1_500

    /// Nil when either side is too long to compare.
    static func diff(old: String, new: String) -> [Line]? {
        let a = old.components(separatedBy: "\n")
        let b = new.components(separatedBy: "\n")
        guard a.count <= maxLines, b.count <= maxLines else { return nil }
        let n = a.count
        let m = b.count
        let width = m + 1
        // table[i * width + j] is the longest common run of a[i...] and b[j...].
        var table = [UInt16](repeating: 0, count: (n + 1) * width)
        var i = n - 1
        while i >= 0 {
            var j = m - 1
            while j >= 0 {
                table[i * width + j] = a[i] == b[j]
                    ? table[(i + 1) * width + (j + 1)] + 1
                    : max(table[(i + 1) * width + j], table[i * width + (j + 1)])
                j -= 1
            }
            i -= 1
        }
        var lines: [Line] = []
        var x = 0
        var y = 0
        while x < n && y < m {
            if a[x] == b[y] {
                lines.append(Line(kind: .same, text: a[x]))
                x += 1
                y += 1
            } else if table[(x + 1) * width + y] >= table[x * width + (y + 1)] {
                lines.append(Line(kind: .removed, text: a[x]))
                x += 1
            } else {
                lines.append(Line(kind: .added, text: b[y]))
                y += 1
            }
        }
        while x < n {
            lines.append(Line(kind: .removed, text: a[x]))
            x += 1
        }
        while y < m {
            lines.append(Line(kind: .added, text: b[y]))
            y += 1
        }
        return lines
    }
}

@MainActor
final class RoutineFilesModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        case ready
        case failed(String)
    }

    @Published private(set) var phase: Phase = .loading
    @Published private(set) var files: ProdRoutineFiles?
    @Published var selected: RoutineFileKind = .agent
    @Published private(set) var isSaving = false
    @Published private(set) var message: String?

    let routineId: String
    private let service: any ProductivityService

    init(service: any ProductivityService, routineId: String) {
        self.service = service
        self.routineId = routineId
    }

    func load() async {
        if files == nil { phase = .loading }
        do {
            files = try await service.files(routineId: routineId)
            phase = .ready
        } catch {
            phase = .failed(RoutineErrorText.text(error))
        }
    }

    var versions: [ProdRoutineFiles.Version] {
        Array((files?.versions ?? []).prefix(RoutineFileRules.maxVersions))
    }

    var current: ProdRoutineFiles.Version? {
        files?.versions.first(where: \.isCurrent)
    }

    var hasCompare: Bool {
        versions.count > 1
    }

    func text(of version: ProdRoutineFiles.Version, _ kind: RoutineFileKind) -> String {
        kind == .agent ? version.agent : version.skill
    }

    var currentText: String {
        guard let current else { return "" }
        return text(of: current, selected)
    }

    /// Lines from the version to the current one. Nil when either is too long to compare.
    func diff(against version: ProdRoutineFiles.Version) -> [RoutineLineDiff.Line]? {
        RoutineLineDiff.diff(old: text(of: version, selected), new: currentText)
    }

    /// Saves one file as the next version, after the gate. The other file keeps the text of `base`,
    /// the version the person was reading (the current one when not given). If that version is no
    /// longer current the service refuses. The service pauses the routine, so the view says so.
    func save(kind: RoutineFileKind, newText: String, base: ProdRoutineFiles.Version? = nil,
              gate: any ProductivityGate) async -> Bool {
        message = nil
        guard RoutineFileRules.isWithinLimit(newText) else {
            message = "This file is over 64 KiB. Shorten it to save."
            return false
        }
        guard let current = base ?? current, !isSaving else { return false }
        isSaving = true
        defer { isSaving = false }
        guard await gate.confirm(reason: "Save this routine file") else {
            message = "Not confirmed. Nothing was saved."
            return false
        }
        let agent = kind == .agent ? newText : current.agent
        let skill = kind == .skill ? newText : current.skill
        do {
            files = try await service.saveFiles(
                routineId: routineId,
                currentVersion: current.number,
                agent: agent,
                skill: skill
            )
            return true
        } catch {
            message = RoutineErrorText.text(error)
            if error as? ProductivityError == .staleVersion, let newer = try? await service.files(routineId: routineId) {
                files = newer
            }
            return false
        }
    }
}

struct RoutineFilesView: View {
    @StateObject private var model: RoutineFilesModel
    private let gate: any ProductivityGate
    /// The file and version as they were when Edit was tapped.
    private struct EditTarget: Identifiable {
        let kind: RoutineFileKind
        let version: ProdRoutineFiles.Version
        let text: String
        var id: String { kind.rawValue }
    }

    @State private var editing: EditTarget?
    @State private var comparing: ProdRoutineFiles.Version?

    init(service: any ProductivityService, routineId: String, gate: any ProductivityGate = BiometricProductivityGate()) {
        self.gate = gate
        _model = StateObject(wrappedValue: RoutineFilesModel(service: service, routineId: routineId))
    }

    var body: some View {
        Group {
            switch model.phase {
            case .loading:
                ProgressView("Loading the files")
            case .failed(let message):
                VStack(spacing: ForkSpacing.s16) {
                    Label(message, systemImage: "exclamationmark.triangle")
                    Button("Try again") { Task { await model.load() } }
                        .forkHitTarget()
                }
                .padding()
            case .ready:
                content
            }
        }
        .navigationTitle("Files")
        .navigationBarTitleDisplayMode(.inline)
        .forkFooter {
            Text("An edit pauses the routine until you rehearse it again.")
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
                .multilineTextAlignment(.center)
            Button {
                guard let current = model.current else { return }
                editing = EditTarget(kind: model.selected, version: current, text: model.currentText)
            } label: {
                Label("Edit", systemImage: "chevron.left.forwardslash.chevron.right")
            }
            .buttonStyle(.forkSecondary)
            .disabled(model.current == nil || model.isSaving)
        }
        .sheet(item: $editing) { target in
            RoutineFileEditor(title: target.kind.rawValue, initialText: target.text,
                              failureText: { model.message }) { text in
                await model.save(kind: target.kind, newText: text, base: target.version, gate: gate)
            }
        }
        .sheet(item: $comparing) { version in
            RoutineCompareView(
                title: "\(model.selected.rawValue): version \(version.number) to current",
                lines: model.diff(against: version)
            )
        }
        .task { await model.load() }
    }

    private var content: some View {
        List {
            Section {
                Picker("File", selection: $model.selected) {
                    ForEach(RoutineFileKind.allCases) { kind in
                        Text(verbatim: kind.rawValue).tag(kind)
                    }
                }
                .pickerStyle(.segmented)
                .forkPageRow()
            }

            Section {
                VStack(alignment: .leading, spacing: ForkSpacing.s12) {
                    ForEach(Array(RoutineFileRules.paragraphs(model.currentText).enumerated()), id: \.offset) { _, paragraph in
                        Text(verbatim: paragraph)
                    }
                }
                .font(.footnote.monospaced())
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
                .forkCardRow()
                Text("Permissions aren't in these files. The gateway enforces them, so the agent can't change its own.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .forkPageRow()
            }

            Section {
                ForEach(Array(model.versions.enumerated()), id: \.element.id) { index, version in
                    HStack(spacing: ForkSpacing.s12) {
                        ProdIconRow(glyph: "doc", tone: .neutral,
                                    title: "Version \(version.number)\(version.isCurrent ? ", in use" : "")",
                                    detail: version.note)
                        if version.isCurrent {
                            ForkBadge(text: "Current", glyph: "checkmark", tone: .ok)
                        } else if model.hasCompare {
                            Button("Compare") { comparing = version }
                                .font(ForkType.rowMeta.weight(.semibold))
                                .buttonStyle(.borderless)
                                .tint(ForkColor.tone(.accent))
                                .forkHitTarget()
                        }
                    }
                    .forkCardRow(ForkCardPosition(index: index, count: model.versions.count))
                }
            } header: {
                ForkSectionHeader(title: "Versions")
            }

            // Extra skills of a built agent, read only (D-165). Edits to them happen in the builder.
            if let skills = model.files?.skills, !skills.isEmpty {
                Section {
                    ForEach(skills) { skill in
                        DisclosureGroup(skill.name) {
                            Text(skill.content)
                                .font(.system(.footnote, design: .monospaced))
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .textSelection(.enabled)
                        }
                        .forkCardRow()
                    }
                } header: {
                    ForkSectionHeader(title: "Skills")
                }
            }

            if let message = model.message {
                Section {
                    ProdIconRow(glyph: "exclamationmark.triangle", tone: .error, title: message)
                        .forkCardRow()
                }
            }
        }
        .forkCardList()
        .listSectionSpacing(.compact)
    }
}

/// The line diff for one version. Each line is marked by its word as well as its sign.
private struct RoutineCompareView: View {
    @Environment(\.dismiss) private var dismiss
    let title: String
    let lines: [RoutineLineDiff.Line]?

    var body: some View {
        NavigationStack {
            List {
                if let lines {
                    ForEach(Array(lines.enumerated()), id: \.offset) { _, line in
                        HStack(alignment: .top, spacing: ForkSpacing.s8) {
                            Text(sign(line.kind))
                                .font(.system(.body, design: .monospaced))
                                .foregroundStyle(ForkColor.textSecondary)
                                .accessibilityHidden(true)
                            Text(verbatim: line.text.isEmpty ? " " : line.text)
                                .font(.system(.body, design: .monospaced))
                        }
                        .accessibilityElement(children: .combine)
                        .accessibilityLabel("\(word(line.kind)): \(line.text)")
                    }
                } else {
                    Label("These files are too long to compare line by line.", systemImage: "exclamationmark.triangle")
                }
            }
            .forkPage()
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
        }
    }

    private func sign(_ kind: RoutineLineDiff.Kind) -> String {
        switch kind {
        case .same: return " "
        case .added: return "+"
        case .removed: return "-"
        }
    }

    private func word(_ kind: RoutineLineDiff.Kind) -> String {
        switch kind {
        case .same: return "Unchanged"
        case .added: return "Added"
        case .removed: return "Removed"
        }
    }
}
