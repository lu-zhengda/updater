import XCTest
@testable import UpdaterUI

final class PanelModelTests: XCTestCase {
    func testUpdateAutomaticallyDefaultsOff() {
        onMain {
            let snapshot = PanelSnapshot()
            XCTAssertFalse(snapshot.updateAutomatically)
            XCTAssertEqual(snapshot.checkHours, 24)
            XCTAssertEqual(snapshot.phase, .upToDate)
            XCTAssertNil(snapshot.minutesLeft)
            XCTAssertEqual(snapshot.title, "Up to Date")
        }
    }

    func testTitlesAndQuietRows() {
        onMain {
            let one = PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "1", latest: "2", outcome: .pending),
            ])
            XCTAssertEqual(one.title, "1 Update")
            XCTAssertEqual(one.badgeCount, 1)
            let many = PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "a", name: "A", outcome: .pending),
                PanelRow(id: "b", name: "B", outcome: .pending),
            ])
            XCTAssertEqual(many.title, "2 Updates")
            let checking = PanelSnapshot(phase: .checking, checked: 18, total: 42)
            XCTAssertEqual(checking.title, "Checking")
            XCTAssertEqual(checking.liveValue, "18 of 42")
            XCTAssertNil(PanelSnapshot(phase: .updating, rows: [
                PanelRow(id: "a", name: "A", outcome: .active),
            ]).minutesLeft)
        }
    }

    func testDecodeOmitsFailureFieldsAndDefaultsOff() throws {
        let json = """
        {"phase":"updates","rows":[{"id":"zoom","name":"Zoom","current":"1.0","latest":"1.1","outcome":"pending"}]}
        """.data(using: .utf8)!
        let snapshot = try JSONDecoder().decode(PanelSnapshot.self, from: json)
        XCTAssertFalse(snapshot.updateAutomatically)
        XCTAssertEqual(snapshot.checkHours, 24)
        XCTAssertEqual(snapshot.rows.first?.outcome, .pending)
        XCTAssertNil(snapshot.minutesLeft)
    }

    func testPinnedSortsFirstAndIgnoredLeavesTheUpdateList() {
        onMain {
            let snapshot = PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "1", latest: "2", outcome: .pending),
                PanelRow(id: "ray", name: "Raycast", current: "1", pinned: true),
                PanelRow(id: "chrome", name: "Google Chrome", current: "1"),
                PanelRow(id: "slack", name: "Slack", current: "4", ignored: true),
            ])
            XCTAssertEqual(snapshot.updateRows.map(\.id), ["zoom"])
            XCTAssertEqual(snapshot.upToDateRows.map(\.id), ["ray", "chrome"])
            XCTAssertEqual(snapshot.ignoredRows.map(\.id), ["slack"])
            XCTAssertTrue(AppControls.showsPin(true))
            XCTAssertFalse(AppControls.showsPin(false))
        }
    }

    func testHoverIsOnePointerAndClearsOnStructureChange() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(rows: [
                PanelRow(id: "a", name: "A", outcome: .pending),
                PanelRow(id: "b", name: "B"),
            ]))
            store.pointerMoved(over: "a", at: CGPoint(x: 0, y: 0))
            XCTAssertEqual(store.pointer, .none)
            store.pointerMoved(over: "a", at: CGPoint(x: 4, y: 0))
            XCTAssertEqual(store.pointer, .hover("a"))
            store.pointerMoved(over: "b", at: CGPoint(x: 8, y: 2))
            XCTAssertEqual(store.pointer, .hover("b"))
            XCTAssertNil(store.pointer.plate("a"))
            store.upToDateExpanded = true
            store.noteStructureChanged()
            XCTAssertEqual(store.pointer, .none)
            store.pointerMoved(over: "b", at: CGPoint(x: 8, y: 2))
            XCTAssertEqual(store.pointer, .none)
            store.pointerMoved(over: "b", at: CGPoint(x: 20, y: 2))
            XCTAssertEqual(store.pointer, .hover("b"))
        }
    }

    func testAppControlsAndKeyboard() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "1", latest: "2", outcome: .pending),
                PanelRow(id: "ray", name: "Raycast", current: "1", pinned: true),
            ]))
            XCTAssertEqual(AppControls.menu(id: "zoom", pinned: false, ignored: false).map(\.title), ["Pin", "Ignore"])
            XCTAssertEqual(AppControls.settingsSwitch(id: "zoom", isOn: false), .ignore("zoom"))
            XCTAssertEqual(AppControls.applying(.pin("zoom"), pinned: false, ignored: false).pinned, true)
            var commands: [PanelCommand] = []
            store.onCommand = { commands.append($0) }
            store.focusFirst()
            XCTAssertEqual(store.focusID, "all")
            XCTAssertTrue(store.handle(.down))
            XCTAssertEqual(store.focusID, "zoom")
            XCTAssertTrue(store.handle(.activate))
            XCTAssertEqual(commands, [.update("zoom")])
            store.apply(.pin("zoom"))
            XCTAssertEqual(store.pointer, .none)
            XCTAssertEqual(store.snapshot.rows.first { $0.id == "zoom" }?.pinned, true)
            XCTAssertEqual(store.snapshot.updateRows.map(\.id), [])
            XCTAssertEqual(commands.last, .pin("zoom"))
            XCTAssertTrue(store.handle(.escape))
            XCTAssertEqual(commands.last, .close)
        }
    }
}

enum RowOutcomeCoverage {
    static func name(_ outcome: RowOutcome) -> String {
        switch outcome {
        case .pending: "pending"
        case .active: "active"
        case .queued: "queued"
        case .done: "done"
        case .current: "current"
        }
    }
}

func onMain(_ body: @escaping @MainActor () -> Void) {
    let exp = XCTestExpectation(description: "main")
    DispatchQueue.main.async {
        MainActor.assumeIsolated {
            body()
            exp.fulfill()
        }
    }
    XCTWaiter().wait(for: [exp], timeout: 10)
}
