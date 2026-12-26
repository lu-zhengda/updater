import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelClickTests: XCTestCase {
    func testNativeClickOnUpdateAllIndividualRowAndHoveredActions() {
        onMain {
            let app = NSApplication.shared
            app.setActivationPolicy(.accessory)

            let store = PanelStore()
            let bridge = ActionBridge()
            BridgeCapture.reset()
            bridge.handler = bridgeCaptureCallback

            var commands: [PanelCommand] = []
            store.onCommand = { command in
                commands.append(command)
                switch command {
                case .update(let id):
                    bridge.send("update", id)
                case .updateAll:
                    bridge.send("updateAll", "")
                case .pin(let id):
                    bridge.send("pin", id)
                case .unpin(let id):
                    bridge.send("unpin", id)
                case .ignore(let id):
                    bridge.send("ignore", id)
                case .unignore(let id):
                    bridge.send("unignore", id)
                default:
                    break
                }
            }
            store.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "com.example.alpha", name: "Alpha", current: "1.0", latest: "2.0", outcome: .pending),
                PanelRow(id: "com.example.beta", name: "Beta", current: "1.0", latest: "2.0", outcome: .pending),
                PanelRow(id: "com.example.gamma", name: "Gamma", current: "1.0", latest: "2.0", outcome: .active),
                PanelRow(id: "com.example.pinned", name: "PinnedApp", current: "1.0", pinned: true),
            ]))
            store.upToDateExpanded = true

            let frames = ClickFrameBox()
            let root = PanelRoot(store: store)
                .overlayPreferenceValue(PanelFrameKey.self) { prefs in
                    GeometryReader { proxy in
                        FrameCaptureView(prefs: prefs, proxy: proxy, box: frames)
                    }
                }

            let host = NSHostingView(rootView: root)
            let window = KeyPanel(
                contentRect: NSRect(x: 200, y: 200, width: Metrics.panelWidth, height: 360),
                styleMask: [.borderless, .nonactivatingPanel],
                backing: .buffered,
                defer: false
            )
            window.isOpaque = false
            window.backgroundColor = .clear
            window.isReleasedWhenClosed = false
            window.contentView = host
            window.orderFrontRegardless()
            window.makeKey()
            settle(host)

            defer {
                window.orderOut(nil)
                BridgeCapture.reset()
            }

            func click(_ swiftUIPoint: CGPoint) {
                let pt = NSPoint(x: swiftUIPoint.x, y: host.bounds.height - swiftUIPoint.y)
                let down = NSEvent.mouseEvent(
                    with: .leftMouseDown,
                    location: pt,
                    modifierFlags: [],
                    timestamp: ProcessInfo.processInfo.systemUptime,
                    windowNumber: window.windowNumber,
                    context: nil,
                    eventNumber: 1,
                    clickCount: 1,
                    pressure: 1
                )!
                let up = NSEvent.mouseEvent(
                    with: .leftMouseUp,
                    location: pt,
                    modifierFlags: [],
                    timestamp: ProcessInfo.processInfo.systemUptime + 0.03,
                    windowNumber: window.windowNumber,
                    context: nil,
                    eventNumber: 2,
                    clickCount: 1,
                    pressure: 0
                )!
                window.sendEvent(down)
                RunLoop.current.run(until: Date().addingTimeInterval(0.04))
                window.sendEvent(up)
                RunLoop.current.run(until: Date().addingTimeInterval(0.12))
            }

            let original = store.snapshot
            var failed = PanelSnapshot(phase: .checkFailed)
            failed.checkFailed = true
            failed.uncheckedApps = 1
            failed.failures = [CheckFailure(name: "Atlas", source: "sparkle", reason: "Timed out")]
            store.replace(failed)
            settle(host)
            guard let notice = frames.rects["check-notice"] else { return XCTFail("No disclosure") }
            click(CGPoint(x: notice.midX, y: notice.midY))
            XCTAssertTrue(store.failuresExpanded)
            XCTAssertNotNil(frames.rects["card-failures"])
            XCTAssertTrue(commands.isEmpty)
            store.replace(original)
            settle(host)
            XCTAssertFalse(store.failuresExpanded)
            XCTAssertNil(frames.rects["card-failures"])

            guard let updateAllRect = frames.rects["update-all-frame"],
                  let alphaNameRect = frames.rects["name-com.example.alpha"],
                  let betaUpdateRect = frames.rects["update-com.example.beta"],
                  let gammaNameRect = frames.rects["name-com.example.gamma"] else {
                XCTFail("missing unhovered panel rects: \(frames.rects.keys.sorted())")
                return
            }

            // 1. Update All button dispatches updateAll across the C action bridge.
            click(CGPoint(x: updateAllRect.midX, y: updateAllRect.midY))
            XCTAssertEqual(commands, [.updateAll])
            XCTAssertEqual(BridgeCapture.events, ["updateAll:"])

            // 2. Clicking Alpha row body dispatches only Alpha.
            commands.removeAll()
            BridgeCapture.reset()
            click(CGPoint(x: alphaNameRect.midX, y: alphaNameRect.midY))
            XCTAssertEqual(commands, [.update("com.example.alpha")])
            XCTAssertEqual(BridgeCapture.events, ["update:com.example.alpha"])

            // 3. Clicking Beta trailing arrow dispatches only Beta.
            commands.removeAll()
            BridgeCapture.reset()
            click(CGPoint(x: betaUpdateRect.midX, y: betaUpdateRect.midY))
            XCTAssertEqual(commands, [.update("com.example.beta")])
            XCTAssertEqual(BridgeCapture.events, ["update:com.example.beta"])

            // 4. Hover Alpha -> verify non-overlapping hit rects for name, Pin, Ignore, and Update arrow.
            store.pointer = .hover("com.example.alpha")
            settle(host)
            guard let hoveredNameRect = frames.rects["name-com.example.alpha"],
                  let pinRect = frames.rects["action-com.example.alpha-Pin"],
                  let ignoreRect = frames.rects["action-com.example.alpha-Ignore"],
                  let alphaUpdateRect = frames.rects["update-com.example.alpha"] else {
                XCTFail("missing hovered Alpha rects: \(frames.rects.keys.sorted())")
                return
            }
            XCTAssertFalse(hoveredNameRect.intersects(pinRect), "name overlaps Pin: \(hoveredNameRect) vs \(pinRect)")
            XCTAssertFalse(hoveredNameRect.intersects(ignoreRect), "name overlaps Ignore: \(hoveredNameRect) vs \(ignoreRect)")
            XCTAssertFalse(hoveredNameRect.intersects(alphaUpdateRect), "name overlaps Update: \(hoveredNameRect) vs \(alphaUpdateRect)")
            XCTAssertFalse(pinRect.intersects(ignoreRect), "Pin overlaps Ignore: \(pinRect) vs \(ignoreRect)")
            XCTAssertFalse(pinRect.intersects(alphaUpdateRect), "Pin overlaps Update: \(pinRect) vs \(alphaUpdateRect)")
            XCTAssertFalse(ignoreRect.intersects(alphaUpdateRect), "Ignore overlaps Update: \(ignoreRect) vs \(alphaUpdateRect)")

            // 5. Clicking hovered Alpha trailing arrow dispatches only Alpha update.
            commands.removeAll()
            BridgeCapture.reset()
            click(CGPoint(x: alphaUpdateRect.midX, y: alphaUpdateRect.midY))
            XCTAssertEqual(commands, [.update("com.example.alpha")])
            XCTAssertEqual(BridgeCapture.events, ["update:com.example.alpha"])

            // 6. Clicking revealed Pin on hovered Alpha dispatches ONLY .pin (no .update).
            commands.removeAll()
            BridgeCapture.reset()
            store.pointer = .hover("com.example.alpha")
            settle(host)
            guard let livePinRect = frames.rects["action-com.example.alpha-Pin"] else {
                XCTFail("missing live Pin rect")
                return
            }
            click(CGPoint(x: livePinRect.midX, y: livePinRect.midY))
            XCTAssertEqual(commands, [.pin("com.example.alpha")])
            XCTAssertEqual(BridgeCapture.events, ["pin:com.example.alpha"])

            // 7. Clicking revealed Ignore on hovered Beta dispatches ONLY .ignore (no .update).
            commands.removeAll()
            BridgeCapture.reset()
            store.pointer = .hover("com.example.beta")
            settle(host)
            guard let liveIgnoreRect = frames.rects["action-com.example.beta-Ignore"] else {
                XCTFail("missing live Ignore rect: \(frames.rects.keys.sorted())")
                return
            }
            click(CGPoint(x: liveIgnoreRect.midX, y: liveIgnoreRect.midY))
            XCTAssertEqual(commands, [.ignore("com.example.beta")])
            XCTAssertEqual(BridgeCapture.events, ["ignore:com.example.beta"])

            // 8. Clicking revealed Unpin on hovered pinned row dispatches ONLY .unpin (no .update).
            commands.removeAll()
            BridgeCapture.reset()
            store.pointer = .hover("com.example.pinned")
            settle(host)
            guard let unpinRect = frames.rects["action-com.example.pinned-Unpin"] else {
                XCTFail("missing live Unpin rect: \(frames.rects.keys.sorted())")
                return
            }
            click(CGPoint(x: unpinRect.midX, y: unpinRect.midY))
            XCTAssertEqual(commands, [.unpin("com.example.pinned")])
            XCTAssertEqual(BridgeCapture.events, ["unpin:com.example.pinned"])

            // 9. Negative control: clicking an already-active row emits nothing.
            commands.removeAll()
            BridgeCapture.reset()
            click(CGPoint(x: gammaNameRect.midX, y: gammaNameRect.midY))
            XCTAssertEqual(commands, [])
            XCTAssertEqual(BridgeCapture.events, [])
        }
    }
}

private final class ClickFrameBox {
    var rects: [String: CGRect] = [:]
}

private struct FrameCaptureView: View {
    let prefs: [String: Anchor<CGRect>]
    let proxy: GeometryProxy
    let box: ClickFrameBox

    var body: some View {
        var resolved: [String: CGRect] = [:]
        for (k, anchor) in prefs {
            resolved[k] = proxy[anchor]
        }
        box.rects = resolved
        return Color.clear
    }
}

@MainActor
private func settle(_ host: NSView) {
    host.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.15))
    host.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.08))
}

private enum BridgeCapture {
    nonisolated(unsafe) static var events: [String] = []
    static func reset() { events.removeAll() }
}

private func bridgeCaptureCallback(_ kind: UnsafeMutablePointer<CChar>?, _ arg: UnsafeMutablePointer<CChar>?) {
    let k = kind.map { String(cString: $0) } ?? ""
    let a = arg.map { String(cString: $0) } ?? ""
    BridgeCapture.events.append("\(k):\(a)")
}
