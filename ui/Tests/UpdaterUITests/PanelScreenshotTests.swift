import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelScreenshotTests: XCTestCase {
    func testWritesPanelScreenshots() throws {
        guard let raw = ProcessInfo.processInfo.environment["PANEL_SCREENSHOT_DIR"], raw.hasPrefix("/") else {
            throw XCTSkip("set PANEL_SCREENSHOT_DIR to an absolute path to write panel screenshots")
        }
        let root = URL(fileURLWithPath: raw, isDirectory: true)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        onMain {
            for scheme in [ColorScheme.light, ColorScheme.dark] {
                let store = PanelStore()
                store.replace(Self.demoSnapshot())
                store.upToDateExpanded = true
                let name = scheme == .dark ? "panel-dark" : "panel-light"
                guard let rep = Self.capture(PanelView(store: store, chrome: false), scheme: scheme) else {
                    XCTFail("\(name) did not render")
                    continue
                }
                guard let data = rep.representation(using: .png, properties: [:]) else {
                    XCTFail("\(name) did not encode")
                    continue
                }
                do {
                    try data.write(to: root.appendingPathComponent("\(name).png"))
                } catch {
                    XCTFail("\(name) was not written: \(error)")
                }
                XCTAssertGreaterThan(rep.pixelsWide, 300)
                XCTAssertGreaterThan(rep.pixelsHigh, 200)
            }
        }
    }

    static func demoSnapshot() -> PanelSnapshot {
        PanelSnapshot(
            phase: .updates,
            checked: 64,
            total: 64,
            rows: [
                demoRow("Visual Studio Code", current: "1.150.2", latest: "1.151.1"),
                demoRow("Google Chrome", current: "143.0.7499.110", latest: "144.0.7559.60"),
                demoRow("1Password", current: "8.12.1", latest: "8.12.4"),
                demoRow("Ghostty", current: "1.3.0", latest: "1.3.1"),
                demoRow("Notion", current: "5.2.0"),
                demoRow("Linear", current: "1.31.0"),
                demoRow("Cursor", current: "2.4.21"),
            ]
        )
    }

    static func demoRow(_ name: String, current: String, latest: String? = nil) -> PanelRow {
        PanelRow(
            id: name.lowercased().replacingOccurrences(of: " ", with: "-"),
            name: name,
            current: current,
            latest: latest,
            iconPath: "/Applications/\(name).app",
            outcome: latest == nil ? .current : .pending
        )
    }

    @MainActor
    static func capture<V: View>(_ view: V, scheme: ColorScheme) -> NSBitmapImageRep? {
        GlassWarmup.prepare()
        let dark = scheme == .dark
        let backdrop = dark ? Color(white: 0.13) : Color(white: 0.97)
        let root = view
            .background(backdrop)
            .environment(\.colorScheme, scheme)
            .fixedSize()
        let controller = NSHostingController(rootView: root)
        let window = NSWindow(contentViewController: controller)
        window.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        window.isReleasedWhenClosed = false
        window.setIsVisible(false)
        let host = controller.view
        let size = host.fittingSize
        window.setContentSize(size)
        host.frame = NSRect(origin: .zero, size: size)
        host.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.3))
        let scale: CGFloat = 2
        guard let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: Int(size.width * scale),
            pixelsHigh: Int(size.height * scale),
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        ) else {
            window.close()
            return nil
        }
        rep.size = size
        host.cacheDisplay(in: host.bounds, to: rep)
        window.close()
        return rep
    }
}
