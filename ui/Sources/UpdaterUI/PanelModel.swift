import SwiftUI

enum PanelPhase: String, Codable, Equatable {
    case checking
    case updates
    case updating
    case upToDate
    case checkFailed
}

enum RowOutcome: String, Codable, Equatable {
    case pending
    case active
    case queued
    case done
    case current

    var sortIndex: Int {
        switch self {
        case .done: 0
        case .active: 1
        case .queued: 2
        case .pending: 3
        case .current: 4
        }
    }
}

struct PanelRow: Equatable, Identifiable, Codable {
    var id: String
    var name: String
    var current: String
    var latest: String?
    var native: Bool
    var pinned: Bool
    var ignored: Bool
    var iconPath: String
    var outcome: RowOutcome
    var progress: Double?
    var recheckFailed = false

    init(
        id: String,
        name: String,
        current: String = "",
        latest: String? = nil,
        native: Bool = false,
        pinned: Bool = false,
        ignored: Bool = false,
        iconPath: String = "",
        outcome: RowOutcome = .current,
        progress: Double? = nil
    ) {
        self.id = id
        self.name = name
        self.current = current
        self.latest = latest
        self.native = native
        self.pinned = pinned
        self.ignored = ignored
        self.iconPath = iconPath
        self.outcome = outcome
        self.progress = progress
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? id
        current = try c.decodeIfPresent(String.self, forKey: .current) ?? ""
        latest = try c.decodeIfPresent(String.self, forKey: .latest)
        native = try c.decodeIfPresent(Bool.self, forKey: .native) ?? false
        pinned = try c.decodeIfPresent(Bool.self, forKey: .pinned) ?? false
        ignored = try c.decodeIfPresent(Bool.self, forKey: .ignored) ?? false
        iconPath = try c.decodeIfPresent(String.self, forKey: .iconPath) ?? ""
        outcome = try c.decodeIfPresent(RowOutcome.self, forKey: .outcome) ?? .current
        progress = try c.decodeIfPresent(Double.self, forKey: .progress)
        recheckFailed = try c.decodeIfPresent(Bool.self, forKey: .recheckFailed) ?? false
    }
}

struct CheckFailure: Equatable, Codable {
    let name: String
    let source: String
    let reason: String

    var detail: String {
        let label = switch source {
        case "github": "GitHub"
        case "sparkle": "Sparkle"
        case "mas": "App Store"
        case "brew", "brew-info", "formula": "Homebrew"
        case "electron": "Electron"
        case "", "applications", "unknown": ""
        default: source
        }
        return label.isEmpty ? reason : "\(label) · \(reason)"
    }
}

struct PanelSnapshot: Equatable, Codable {
    var phase: PanelPhase
    var checked: Int
    var total: Int
    var minutesLeft: Int?
    var updateAutomatically: Bool
    var checkHours: Int
    var openAtLogin: Bool
    var rows: [PanelRow]
    var checkFailed = false
    var uncheckedApps = 0
    var failures: [CheckFailure] = []
    var canInspectFailures: Bool { checkFailed && !isBusy && !failures.isEmpty }
    var lastChecked: Date?

    init(
        phase: PanelPhase = .upToDate,
        checked: Int = 0,
        total: Int = 0,
        minutesLeft: Int? = nil,
        updateAutomatically: Bool = false,
        checkHours: Int = 24,
        openAtLogin: Bool = false,
        rows: [PanelRow] = []
    ) {
        self.phase = phase
        self.checked = checked
        self.total = total
        self.minutesLeft = minutesLeft
        self.updateAutomatically = updateAutomatically
        self.checkHours = checkHours
        self.openAtLogin = openAtLogin
        self.rows = rows
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        phase = try c.decodeIfPresent(PanelPhase.self, forKey: .phase) ?? .upToDate
        checked = try c.decodeIfPresent(Int.self, forKey: .checked) ?? 0
        total = try c.decodeIfPresent(Int.self, forKey: .total) ?? 0
        minutesLeft = try c.decodeIfPresent(Int.self, forKey: .minutesLeft)
        updateAutomatically = try c.decodeIfPresent(Bool.self, forKey: .updateAutomatically) ?? false
        checkHours = try c.decodeIfPresent(Int.self, forKey: .checkHours) ?? 24
        openAtLogin = try c.decodeIfPresent(Bool.self, forKey: .openAtLogin) ?? false
        rows = try c.decodeIfPresent([PanelRow].self, forKey: .rows) ?? []
        checkFailed = try c.decodeIfPresent(Bool.self, forKey: .checkFailed) ?? false
        failures = try c.decodeIfPresent([CheckFailure].self, forKey: .failures) ?? []
        uncheckedApps = try c.decodeIfPresent(Int.self, forKey: .uncheckedApps) ?? 0
        lastChecked = try c.decodeIfPresent(Double.self, forKey: .lastChecked)
            .map(Date.init(timeIntervalSince1970:))
    }

    var updateRows: [PanelRow] {
        rows.filter { !$0.ignored && $0.outcome != .current }
            .sorted { $0.outcome.sortIndex < $1.outcome.sortIndex }
    }

    var upToDateRows: [PanelRow] {
        rows.filter { !$0.ignored && $0.outcome == .current }
            .sorted { lhs, rhs in
                if lhs.pinned != rhs.pinned { return lhs.pinned }
                return lhs.name.localizedCaseInsensitiveCompare(rhs.name) == .orderedAscending
            }
    }

    var ignoredRows: [PanelRow] {
        rows.filter(\.ignored).sorted {
            $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending
        }
    }

    var badgeCount: Int {
        rows.filter {
            !$0.ignored && ($0.outcome == .pending || $0.outcome == .active || $0.outcome == .queued)
        }.count
    }

    var title: String {
        switch phase {
        case .updates:
            let count = badgeCount
            return count == 1 ? "1 Update" : "\(count) Updates"
        case .checking:
            return "Checking"
        case .updating:
            let batch = updateRows
            let done = batch.filter { $0.outcome == .done }.count
            let total = max(batch.count, 1)
            return "Updating \(min(done + 1, total)) of \(total)"
        case .upToDate:
            return "Up to Date"
        case .checkFailed:
            guard uncheckedApps > 0 else { return "Couldn\u{2019}t Check" }
            return uncheckedApps == 1 ? "Couldn\u{2019}t Check 1 App" : "Couldn\u{2019}t Check \(uncheckedApps) Apps"
        }
    }

    func checkNotice(now: Date) -> String? {
        guard checkFailed, !isBusy else { return nil }
        var parts: [String] = []
        if phase != .checkFailed {
            let count = uncheckedApps == 0 ? "some apps" : uncheckedApps == 1 ? "1 app" : "\(uncheckedApps) apps"
            parts.append("Couldn\u{2019}t check \(count).")
        }
        if phase == .checkFailed && canInspectFailures && lastChecked == nil { return "Check details" }
        if let age = age(now: now) { parts.append("Last checked \(age).") }
        return parts.isEmpty ? nil : parts.joined(separator: " ")
    }

    func checkedAge(now: Date) -> String? {
        checkFailed || isBusy ? nil : age(now: now)
    }

    private func age(now: Date) -> String? {
        guard let lastChecked else { return nil }
        if now.timeIntervalSince(lastChecked) < 60 { return "just now" }
        let formatter = RelativeDateTimeFormatter()
        formatter.locale = Locale(identifier: "en_US")
        formatter.unitsStyle = .short
        return formatter.localizedString(for: lastChecked, relativeTo: now).replacingOccurrences(of: ".", with: "")
    }

    var liveValue: String? {
        switch phase {
        case .checking:
            guard total > 0 else { return nil }
            return "\(checked) of \(total)"
        case .updating:
            guard let minutesLeft else { return nil }
            return minutesLeft == 1 ? "1 min left" : "\(minutesLeft) min left"
        case .updates, .upToDate, .checkFailed:
            return nil
        }
    }

    var progress: Double? {
        switch phase {
        case .checking:
            guard total > 0 else { return 0 }
            return min(1, Double(checked) / Double(total))
        case .updating:
            let batch = updateRows
            guard !batch.isEmpty else { return 0 }
            let done = batch.filter { $0.outcome == .done }.count
            let active = batch.first { $0.outcome == .active }?.progress ?? 0
            return min(1, (Double(done) + active) / Double(batch.count))
        case .updates, .upToDate, .checkFailed:
            return nil
        }
    }

    var sectionTitle: String { phase == .upToDate || checkFailed ? "APPS" : "UP TO DATE" }

    var showsUpdateAll: Bool { phase == .updates && badgeCount > 0 }

    var isBusy: Bool {
        switch phase {
        case .checking, .updating: true
        case .updates, .upToDate, .checkFailed: false
        }
    }

    var layoutToken: String {
        rows.map { "\($0.id)|\($0.pinned)|\($0.ignored)|\($0.outcome.rawValue)" }.joined(separator: ";")
    }
}

enum PanelPointer: Equatable {
    case none
    case hover(String)
    case press(String)

    func plate(_ id: String) -> Bool? {
        switch self {
        case .none:
            return nil
        case .hover(let hovered):
            return hovered == id ? false : nil
        case .press(let pressed):
            return pressed == id ? true : nil
        }
    }

    func matches(_ id: String) -> Bool {
        switch self {
        case .none:
            return false
        case .hover(let value), .press(let value):
            return value == id
        }
    }
}

enum PanelCommand: Equatable {
    case check
    case update(String)
    case updateAll
    case pin(String)
    case unpin(String)
    case ignore(String)
    case unignore(String)
    case auto(Bool)
    case interval(Int)
    case login(Bool)
    case settings
    case quit
    case close
}

enum AppControlCommand: Equatable, Identifiable {
    case pin(String)
    case unpin(String)
    case ignore(String)
    case unignore(String)

    var id: String {
        switch self {
        case .pin(let row): "pin-\(row)"
        case .unpin(let row): "unpin-\(row)"
        case .ignore(let row): "ignore-\(row)"
        case .unignore(let row): "unignore-\(row)"
        }
    }

    var rowID: String {
        switch self {
        case .pin(let row), .unpin(let row), .ignore(let row), .unignore(let row):
            row
        }
    }

    var title: String {
        switch self {
        case .pin: "Pin"
        case .unpin: "Unpin"
        case .ignore: "Ignore"
        case .unignore: "Unignore"
        }
    }

    var panelCommand: PanelCommand {
        switch self {
        case .pin(let row): .pin(row)
        case .unpin(let row): .unpin(row)
        case .ignore(let row): .ignore(row)
        case .unignore(let row): .unignore(row)
        }
    }
}

enum AppControls {
    static func menu(id: String, pinned: Bool, ignored: Bool) -> [AppControlCommand] {
        [pinned ? .unpin(id) : .pin(id), ignored ? .unignore(id) : .ignore(id)]
    }

    static func settingsSwitch(id: String, isOn: Bool) -> AppControlCommand {
        isOn ? .unignore(id) : .ignore(id)
    }

    static func showsPin(_ pinned: Bool) -> Bool { pinned }

    static func applying(_ command: AppControlCommand, pinned: Bool, ignored: Bool) -> (pinned: Bool, ignored: Bool) {
        switch command {
        case .pin: (true, ignored)
        case .unpin: (false, ignored)
        case .ignore: (pinned, true)
        case .unignore: (pinned, false)
        }
    }
}

enum PanelKey: Equatable {
    case up
    case down
    case left
    case right
    case activate
    case check
    case updateAll
    case settings
    case quit
    case escape
    case pin
    case ignore
}

@MainActor
final class PanelStore: ObservableObject {
    @Published var snapshot = PanelSnapshot()
    @Published var pointer = PanelPointer.none
    @Published var focusID: String?
    @Published var failuresExpanded = false
    @Published var upToDateExpanded = false
    @Published var ignoredExpanded = false
    @Published var panelLimit: CGFloat = 720
    @Published private(set) var hoverArmed = false

    var includesIgnoredSection = false
    var onCommand: (PanelCommand) -> Void = { _ in }
    var onSnapshot: (PanelSnapshot) -> Void = { _ in }
    private var lastPointer: CGPoint?
    private var layoutToken = ""

    func replace(_ next: PanelSnapshot) {
        let token = next.layoutToken
        let changed = token != layoutToken || snapshot.failures != next.failures || snapshot.canInspectFailures != next.canInspectFailures
        if !next.canInspectFailures { failuresExpanded = false }
        layoutToken = token
        snapshot = next
        if changed { noteStructureChanged() }
        onSnapshot(snapshot)
    }

    func apply(_ command: AppControlCommand) {
        snapshot.rows = snapshot.rows.map { row in
            guard row.id == command.rowID else { return row }
            var copy = row
            let next = AppControls.applying(command, pinned: row.pinned, ignored: row.ignored)
            copy.pinned = next.pinned
            copy.ignored = next.ignored
            if next.ignored || (next.pinned && (copy.outcome == .pending || copy.outcome == .queued)) {
                copy.outcome = .current
                copy.latest = nil
                copy.native = false
                copy.progress = nil
            }
            return copy
        }
        layoutToken = snapshot.layoutToken
        noteStructureChanged()
        onCommand(command.panelCommand)
    }

    func activate(_ row: PanelRow) {
        switch row.outcome {
        case .pending, .queued:
            onCommand(.update(row.id))
        case .active, .done, .current:
            break
        }
    }

    func toggleFailures() {
        failuresExpanded.toggle()
        noteStructureChanged()
    }

    func toggleUpToDate() {
        upToDateExpanded.toggle()
        noteStructureChanged()
    }

    func toggleIgnored() {
        ignoredExpanded.toggle()
        noteStructureChanged()
    }

    func togglePinned(_ id: String) {
        guard let row = snapshot.rows.first(where: { $0.id == id }) else { return }
        apply(row.pinned ? .unpin(id) : .pin(id))
    }

    func pointerMoved(over id: String, at location: CGPoint) {
        if let lastPointer, moved(from: lastPointer, to: location) {
            hoverArmed = true
        }
        lastPointer = location
        guard hoverArmed else { return }
        if case .press(let pressed) = pointer, pressed == id { return }
        pointer = .hover(id)
    }

    func pointerEnded(_ id: String) {
        if case .press = pointer { return }
        if pointer.matches(id) { pointer = .none }
    }

    func pointerPressed(_ id: String, down: Bool) {
        guard !id.isEmpty else { return }
        if down {
            pointer = .press(id)
            hoverArmed = true
        } else if case .press(let current) = pointer, current == id {
            pointer = .hover(id)
        }
    }

    func noteScrolled(from old: CGFloat, to new: CGFloat) {
        guard abs(new - old) >= 1 else { return }
        clearHover()
    }

    func clearHover() {
        pointer = .none
        hoverArmed = false
        lastPointer = nil
    }

    func noteStructureChanged() {
        clearHover()
        guard let focusID else { return }
        if focusID == "failures", snapshot.canInspectFailures { return }
        if focusID == "all" || focusID == "uptodate" || focusID == "ignored" { return }
        if !visibleRowIDs().contains(focusID) { self.focusID = nil }
    }

    func focusFirst() {
        focusID = focusTargets().first
    }

    func handle(_ key: PanelKey) -> Bool {
        switch key {
        case .escape:
            onCommand(.close)
        case .check:
            onCommand(.check)
        case .updateAll:
            onCommand(.updateAll)
        case .settings:
            onCommand(.settings)
        case .quit:
            onCommand(.quit)
        case .pin:
            toggleFocusedPin()
        case .ignore:
            toggleFocusedIgnore()
        case .up:
            move(-1)
        case .down:
            move(1)
        case .left:
            if focusID == "failures", failuresExpanded {
                toggleFailures()
            } else if focusID == "uptodate", upToDateExpanded {
                upToDateExpanded = false
                noteStructureChanged()
            } else if focusID == "ignored", ignoredExpanded {
                ignoredExpanded = false
                noteStructureChanged()
            }
        case .right, .activate:
            if focusID == "failures" {
                if key == .activate || !failuresExpanded { toggleFailures() }
            } else if focusID == "uptodate" {
                if !upToDateExpanded {
                    upToDateExpanded = true
                    noteStructureChanged()
                }
            } else if focusID == "ignored" {
                if !ignoredExpanded {
                    ignoredExpanded = true
                    noteStructureChanged()
                }
            } else if key == .activate {
                activateFocused()
            }
        }
        return true
    }

    func focusTargets() -> [String] {
        var ids: [String] = []
        if snapshot.showsUpdateAll { ids.append("all") }
        if snapshot.canInspectFailures { ids.append("failures") }
        ids.append(contentsOf: snapshot.updateRows.map(\.id))
        ids.append("uptodate")
        if upToDateExpanded {
            ids.append(contentsOf: snapshot.upToDateRows.map(\.id))
        }
        if includesIgnoredSection, !snapshot.ignoredRows.isEmpty {
            ids.append("ignored")
            if ignoredExpanded {
                ids.append(contentsOf: snapshot.ignoredRows.map(\.id))
            }
        }
        return ids
    }

    private func visibleRowIDs() -> Set<String> {
        var ids = Set(snapshot.updateRows.map(\.id))
        if upToDateExpanded { ids.formUnion(snapshot.upToDateRows.map(\.id)) }
        if includesIgnoredSection, ignoredExpanded {
            ids.formUnion(snapshot.ignoredRows.map(\.id))
        }
        return ids
    }

    private func move(_ delta: Int) {
        let targets = focusTargets()
        guard let first = targets.first else { return }
        guard let focusID, let index = targets.firstIndex(of: focusID) else {
            self.focusID = first
            return
        }
        let next = index + delta
        if targets.indices.contains(next) { self.focusID = targets[next] }
    }

    func revealsActions(for id: String) -> Bool {
        guard visibleRowIDs().contains(id) else { return false }
        return pointer.matches(id) || focusID == id
    }

    private func focusedRow() -> PanelRow? {
        guard let focusID else { return nil }
        return snapshot.rows.first { $0.id == focusID }
    }

    private func toggleFocusedPin() {
        guard let row = focusedRow() else { return }
        apply(row.pinned ? .unpin(row.id) : .pin(row.id))
    }

    private func toggleFocusedIgnore() {
        guard let row = focusedRow() else { return }
        apply(row.ignored ? .unignore(row.id) : .ignore(row.id))
    }

    private func activateFocused() {
        guard let focusID else { return }
        if focusID == "failures", snapshot.canInspectFailures { return }
        if focusID == "all" {
            onCommand(.updateAll)
            return
        }
        if let row = snapshot.rows.first(where: { $0.id == focusID }) {
            activate(row)
        }
    }

    private func moved(from: CGPoint, to: CGPoint) -> Bool {
        let dx = from.x - to.x
        let dy = from.y - to.y
        return (dx * dx) + (dy * dy) >= 1
    }
}

func versionLine(_ row: PanelRow) -> String {
    if row.outcome == .done {
        return row.native ? "Apple silicon" : (row.latest ?? row.current)
    }
    if row.native { return "Intel \u{2192} Apple silicon" }
    if let latest = row.latest, !latest.isEmpty {
        return "\(row.current) \u{2192} \(latest)"
    }
    return row.current
}

func spokenVersion(_ row: PanelRow) -> String {
    switch row.outcome {
    case .active:
        return "Updating"
    case .done:
        return "Updated"
    case .queued:
        return "Queued"
    case .pending, .current:
        if row.native { return "Intel to Apple silicon" }
        if let latest = row.latest, !latest.isEmpty {
            return "\(row.current) to \(latest)"
        }
        return row.current
    }
}
