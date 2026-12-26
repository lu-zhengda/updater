import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class CheckStatusTests: XCTestCase {
    func testFailedCheckNeverReadsAsUpToDate() throws {
        let json = """
        {"phase":"checkFailed","checkFailed":true,"uncheckedApps":34,"rows":[{"id":"a","name":"Alpha","current":"1.0","outcome":"current"}]}
        """.data(using: .utf8)!
        let snapshot = try JSONDecoder().decode(PanelSnapshot.self, from: json)
        XCTAssertEqual(snapshot.phase, .checkFailed)
        XCTAssertEqual(snapshot.title, "Couldn\u{2019}t Check 34 Apps")
        XCTAssertEqual(snapshot.sectionTitle, "APPS")
        XCTAssertFalse(snapshot.isBusy)
        XCTAssertNil(snapshot.checkNotice(now: Date()))
        XCTAssertNil(snapshot.checkedAge(now: Date()))
    }

    func testFailureIsSaidOnce() {
        let now = Date()
        for (unchecked, title, notice) in [
            (0, "Couldn\u{2019}t Check", "Couldn\u{2019}t check some apps."),
            (1, "Couldn\u{2019}t Check 1 App", "Couldn\u{2019}t check 1 app."),
            (3, "Couldn\u{2019}t Check 3 Apps", "Couldn\u{2019}t check 3 apps."),
        ] {
            var snapshot = PanelSnapshot(phase: .checkFailed)
            snapshot.checkFailed = true
            snapshot.uncheckedApps = unchecked
            XCTAssertEqual(snapshot.title, title)
            XCTAssertNil(snapshot.checkNotice(now: now))
            snapshot.lastChecked = now
            XCTAssertEqual(snapshot.checkNotice(now: now), "Last checked just now.")
            snapshot.phase = .updates
            XCTAssertEqual(snapshot.checkNotice(now: now), notice + " Last checked just now.")
        }
    }

    func testKnownUpdatesStayListedBesideTheNotice() {
        var snapshot = PanelSnapshot(phase: .updates, rows: [
            PanelRow(id: "zoom", name: "Zoom", current: "1", latest: "2", outcome: .pending),
        ])
        let now = Date()
        XCTAssertNil(snapshot.checkNotice(now: now))
        XCTAssertEqual(snapshot.sectionTitle, "UP TO DATE")
        snapshot.checkFailed = true
        XCTAssertEqual(snapshot.title, "1 Update")
        XCTAssertEqual(snapshot.sectionTitle, "APPS")
        XCTAssertEqual(
            snapshot.checkNotice(now: now),
            "Couldn\u{2019}t check some apps."
        )
        snapshot.lastChecked = now.addingTimeInterval(-26 * 3600)
        XCTAssertNil(snapshot.checkedAge(now: now))
        XCTAssertEqual(
            snapshot.checkNotice(now: now),
            "Couldn\u{2019}t check some apps. Last checked 1 day ago."
        )
        snapshot.phase = .checking
        XCTAssertNil(snapshot.checkNotice(now: now))
    }

    func testInspectFailuresAndRetry() throws {
        let json = """
        {"phase":"checkFailed","checkFailed":true,"uncheckedApps":1,
         "failures":[{"name":"Atlas","source":"sparkle","reason":"Timed out"}]}
        """
        let snapshot = try JSONDecoder().decode(PanelSnapshot.self, from: Data(json.utf8))
        XCTAssertEqual(snapshot.failures.first?.detail, "Sparkle · Timed out")
        let store = PanelStore()
        store.replace(snapshot)
        store.focusFirst()
        XCTAssertEqual(store.focusID, "failures")
        _ = store.handle(.right)
        XCTAssertTrue(store.failuresExpanded)
        _ = store.handle(.left)
        XCTAssertFalse(store.failuresExpanded)
        _ = store.handle(.activate)
        XCTAssertTrue(store.failuresExpanded)
        var commands: [PanelCommand] = []
        store.onCommand = { commands.append($0) }
        _ = store.handle(.check)
        XCTAssertEqual(commands, [.check])
        store.replace(PanelSnapshot(phase: .checking))
        XCTAssertFalse(store.failuresExpanded)
        XCTAssertNil(store.focusID)
    }

    func testFailureDisclosurePreviews() throws {
        let store = PanelStore()
        var snapshot = PanelSnapshot(phase: .updates, rows: [
            PanelRow(id: "fold", name: "Fold", current: "3.2.0", latest: "3.2.1", outcome: .pending),
            PanelRow(id: "toggle", name: "Toggle", current: "1.8.0", latest: "1.8.2", outcome: .pending),
        ] + (1...193).map { PanelRow(id: "app\($0)", name: $0 == 1 ? "Atlas" : "App \($0)", current: "1", outcome: .current) })
        snapshot.checkFailed = true
        snapshot.uncheckedApps = 1
        snapshot.failures = [CheckFailure(name: "Atlas", source: "sparkle", reason: "Timed out")]
        store.replace(snapshot)
        for state in ["after", "expanded"] {
            store.failuresExpanded = state == "expanded"
            for scheme in [ColorScheme.light, .dark] {
                let view = PanelView(store: store)
                    .background(Color(white: scheme == .light ? 0.96 : 0.16), in: RoundedRectangle(cornerRadius: 22))
                    .environment(\.colorScheme, scheme)
                let rep = try XCTUnwrap(render(view, size: CGSize(width: 380, height: 360)))
                StatusBarIconReference.writePNG(rep, name: "failure-\(state)-\(scheme)")
            }
        }
    }

    func testLastCheckedAges() {
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        var snapshot = PanelSnapshot()
        XCTAssertNil(snapshot.checkedAge(now: now))
        snapshot.lastChecked = now.addingTimeInterval(-20)
        XCTAssertEqual(snapshot.checkedAge(now: now), "just now")
        snapshot.lastChecked = now.addingTimeInterval(-5 * 60)
        XCTAssertEqual(snapshot.checkedAge(now: now), "5 min ago")
        snapshot.lastChecked = now.addingTimeInterval(-26 * 3600)
        XCTAssertEqual(snapshot.checkedAge(now: now), "1 day ago")
        snapshot.phase = .checking
        XCTAssertNil(snapshot.checkedAge(now: now))
    }

    func testNoticeAndAgeFitThePanel() {
        onMain {
            for scheme in [ColorScheme.light, .dark] {
                let current = PanelRow(id: "a", name: "Alpha", current: "1.0")
                var failed = PanelSnapshot(phase: .checkFailed, rows: [current])
                failed.checkFailed = true
                failed.uncheckedApps = 134
                failed.lastChecked = Date().addingTimeInterval(-50 * 60)
                var pending = failed
                pending.phase = .updates
                pending.rows.append(PanelRow(id: "z", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending))
                var one = failed
                one.uncheckedApps = 1
                var never = failed
                never.uncheckedApps = 0
                never.lastChecked = nil
                var some = pending
                some.uncheckedApps = 0
                var clear = PanelSnapshot(phase: .upToDate, rows: [current])
                clear.lastChecked = failed.lastChecked
                for (name, snapshot) in [("failed", failed), ("failed-one", one), ("failed-never", never), ("pending", pending), ("pending-some", some), ("clear", clear)] {
                    let store = PanelStore()
                    store.replace(snapshot)
                    let frames = CheckFrames()
                    let view = PanelView(store: store, chrome: false)
                        .overlayPreferenceValue(PanelFrameKey.self) { slots in
                            GeometryReader { proxy in
                                let _ = frames.rects = slots.mapValues { proxy[$0] }
                                Color.clear
                            }
                        }
                        .background(scheme == .dark ? Color.black : Color.white)
                        .environment(\.colorScheme, scheme)
                    capture(view, size: CGSize(width: 360, height: 280), name: "check-\(name)-\(scheme)")
                    let checked = frames.rects["header-checked"]
                    let button = frames.rects["glyph-check"] ?? .zero
                    XCTAssertLessThan(frames.rects["header-title"]?.maxX ?? .infinity, button.minX, name)
                    XCTAssertEqual(checked != nil, name == "clear", name)
                    if let checked {
                        XCTAssertGreaterThan(checked.width, 40, name)
                        XCTAssertLessThan(checked.maxX, button.minX, name)
                    }
                    let notice = frames.rects["check-notice"]
                    XCTAssertEqual(notice != nil, name != "clear" && name != "failed-never", name)
                    if let notice {
                        XCTAssertGreaterThan(notice.height, 14, name)
                        XCTAssertLessThanOrEqual(notice.maxX, Metrics.panelWidth, name)
                    }
                }
            }
        }
    }
}

private func capture<V: View>(_ view: V, size: CGSize, name: String) {
    let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
    let window = NSWindow(
        contentRect: NSRect(origin: .zero, size: size),
        styleMask: [.borderless],
        backing: .buffered,
        defer: false
    )
    window.isReleasedWhenClosed = false
    window.contentView = host
    host.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    if let image = host.bitmapImageRepForCachingDisplay(in: host.bounds) {
        host.cacheDisplay(in: host.bounds, to: image)
        StatusBarIconReference.writePNG(image, name: name)
    }
    window.close()
}

private final class CheckFrames {
    var rects: [String: CGRect] = [:]
}
