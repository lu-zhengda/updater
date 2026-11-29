import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelSurfaceTests: XCTestCase {
    func testPanelSurfaceClearsTheWindowShadowAndKeepsPartialFills() {
        onMain {
            let window = NSWindow(
                contentRect: NSRect(x: 0, y: 0, width: 200, height: 200),
                styleMask: [.borderless],
                backing: .buffered,
                defer: false
            )
            window.hasShadow = true
            window.isReleasedWhenClosed = false
            let full = NSView(frame: NSRect(x: 0, y: 0, width: 200, height: 200))
            full.wantsLayer = true
            full.layer?.backgroundColor = NSColor.blue.cgColor
            let small = NSView(frame: NSRect(x: 10, y: 10, width: 20, height: 20))
            small.wantsLayer = true
            small.layer?.backgroundColor = NSColor.red.cgColor
            window.contentView?.addSubview(full)
            window.contentView?.addSubview(small)
            PanelSurface.prepare(window)
            XCTAssertFalse(window.hasShadow)
            XCTAssertFalse(window.isOpaque)
            XCTAssertEqual(window.contentView?.layer?.masksToBounds, true)
            XCTAssertEqual(window.contentView?.layer?.cornerRadius, 26)
            XCTAssertEqual(full.layer?.masksToBounds, true)
            XCTAssertEqual(small.layer?.backgroundColor, NSColor.red.cgColor)
            window.close()
        }
    }
}

final class SettingsWindowTests: XCTestCase {
    func testSessionRestoresAccessory() {
        var session = SettingsSession()
        XCTAssertEqual(session.policy, .accessory)
        let fronting = session.open()
        XCTAssertTrue(fronting.created)
        XCTAssertEqual(fronting.activationPolicy, .regular)
        XCTAssertTrue(fronting.activatesIgnoringOtherApps)
        XCTAssertTrue(fronting.makeKeyAndOrderFront)
        XCTAssertTrue(fronting.orderFrontRegardless)
        XCTAssertEqual(session.policy, .regular)
        let again = session.open()
        XCTAssertFalse(again.created)
        session.close()
        XCTAssertEqual(session.policy, .accessory)
        XCTAssertEqual(SettingsFronting.activationAfterClose, .accessory)
    }

    func testWindowTitleMatchesToggle() {
        onMain {
            let window = SettingsWindowPresenter().makeWindow(root: Color.clear)
            XCTAssertEqual(window.title, "Updater")
            XCTAssertTrue(window.styleMask.contains(.titled))
            XCTAssertTrue(window.styleMask.contains(.closable))
            XCTAssertTrue(window.styleMask.contains(.miniaturizable))
            XCTAssertTrue(window.styleMask.contains(.resizable))
            XCTAssertFalse(window.styleMask.contains(.fullSizeContentView))
            XCTAssertEqual(window.titleVisibility, .visible)
            XCTAssertFalse(window.titlebarAppearsTransparent)
            XCTAssertEqual(window.contentView?.bounds.width ?? 0, 720, accuracy: 1)
            XCTAssertEqual(window.contentView?.bounds.height ?? 0, 660, accuracy: 1)
            window.close()
        }
    }
}

final class SourceContractTests: XCTestCase {
    func testPanelSourceKeepsTheDesignRules() throws {
        let root = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
        let sources = root.appendingPathComponent("ui/Sources/UpdaterUI")
        let files = try FileManager.default.contentsOfDirectory(at: sources, includingPropertiesForKeys: nil)
        var text = ""
        for file in files where file.pathExtension == "swift" {
            text += try String(contentsOf: file, encoding: .utf8)
            text += "\n"
        }
        XCTAssertEqual(text.components(separatedBy: "glassEffect").count - 1, 1)
        for banned in [".buttonStyle(.glass)", ".alert(", ".confirmationDialog(", ".help(", "Back Up", "check failed", "Undo", "fullSizeContentView"] {
            XCTAssertFalse(text.contains(banned), banned)
        }
        XCTAssertTrue(text.contains("title = \"Updater\""))
        XCTAssertTrue(text.contains(".regular.tint(Color.black.opacity(0.2))"))
        XCTAssertTrue(text.contains("scheme == .dark ? 1"))
        XCTAssertFalse(text.contains("LinearGradient(colors: [Color(red:"))
    }
}
