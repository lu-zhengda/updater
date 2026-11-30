import AppKit
import InkCheck
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelFitTests: XCTestCase {
    func testTallContentStaysInsideTheVisibleFrame() {
        let visible = CGRect(x: 0, y: 0, width: 1440, height: 820)
        let anchor = CGRect(x: 700, y: 820, width: 36, height: 24)
        let placed = PanelPlacement.frame(
            content: CGSize(width: 340, height: 6136),
            anchor: anchor,
            visible: visible
        )
        XCTAssertGreaterThanOrEqual(placed.minX, visible.minX - 1)
        XCTAssertLessThanOrEqual(placed.maxX, visible.maxX + 1)
        XCTAssertGreaterThanOrEqual(placed.minY, visible.minY - 1)
        XCTAssertLessThanOrEqual(placed.maxY, visible.maxY + 1)
        XCTAssertLessThan(placed.height, 1000)
        XCTAssertLessThanOrEqual(placed.maxY, anchor.minY)
        XCTAssertGreaterThanOrEqual(placed.minY, visible.minY)
        let edge = PanelPlacement.frame(
            content: CGSize(width: 340, height: 400),
            anchor: CGRect(x: -20, y: 820, width: 30, height: 20),
            visible: visible
        )
        XCTAssertGreaterThanOrEqual(edge.minX, visible.minX)
        XCTAssertLessThanOrEqual(edge.maxX, visible.maxX)
        XCTAssertLessThanOrEqual(edge.maxY, 820)
    }

    func testOneHundredSeventyFiveRowsStayOnScreenAndScroll() {
        onMain {
            let store = PanelStore()
            store.panelLimit = 640
            store.replace(PanelSnapshot(phase: .upToDate, rows: fitRows(175)))
            store.upToDateExpanded = true
            let box = FrameBox()
            _ = render(FitProbe(store: store, box: box), size: CGSize(width: 400, height: 900))
            XCTAssertTrue(box.overflow)
            XCTAssertGreaterThan(box.size.height, 80)
            XCTAssertLessThanOrEqual(box.size.height, store.panelLimit + 2)
            XCTAssertLessThan(box.size.height, 1400)
            store.panelLimit = 220
            let capped = FrameBox()
            _ = render(FitProbe(store: store, box: capped), size: CGSize(width: 400, height: 900))
            XCTAssertLessThanOrEqual(capped.size.height, 222)
        }
    }

    func testListsScrollAfterAboutEightRows() {
        onMain {
            XCTAssertFalse(listOverflow(count: 3))
            XCTAssertTrue(listOverflow(count: PanelFit.visibleRows + 1))
        }
    }

    func testHoverClearsWhenPinIgnoreOrScrollChangesTheList() {
        onMain {
            let store = fitStore()
            store.focusID = "code"
            store.pointerMoved(over: "zoom", at: CGPoint(x: 1, y: 1))
            store.pointerMoved(over: "zoom", at: CGPoint(x: 8, y: 1))
            XCTAssertEqual(store.pointer, .hover("zoom"))
            store.togglePinned("zoom")
            XCTAssertEqual(store.pointer, .none)
            XCTAssertEqual(store.focusID, "code")
            XCTAssertEqual(store.snapshot.rows.first { $0.id == "zoom" }?.pinned, true)
            store.pointerMoved(over: "code", at: CGPoint(x: 2, y: 2))
            store.pointerMoved(over: "code", at: CGPoint(x: 10, y: 2))
            store.toggleIgnored()
            XCTAssertEqual(store.pointer, .none)
            store.pointerMoved(over: "code", at: CGPoint(x: 10, y: 2))
            XCTAssertEqual(store.pointer, .none)
            store.pointerMoved(over: "code", at: CGPoint(x: 24, y: 6))
            XCTAssertEqual(store.pointer, .hover("code"))
            store.noteScrolled(from: 0, to: 14)
            XCTAssertEqual(store.pointer, .none)
            store.pointer = .hover("code")
            store.noteScrolled(from: 14, to: 14.4)
            XCTAssertEqual(store.pointer, .hover("code"))
        }
    }

    func testWindowHeightTracksThePanelAndStaysUnderTheAnchor() {
        onMain {
            let host = PanelHost.shared
            let anchor = CGRect(x: 640, y: 760, width: 32, height: 24)
            let visible = CGRect(x: 0, y: 0, width: 1440, height: 780)
            host.anchorOverride = anchor
            host.visibleOverride = visible
            let store = host.store
            store.replace(PanelSnapshot(phase: .upToDate, rows: [
                PanelRow(id: "a", name: "Alpha", current: "1.0"),
                PanelRow(id: "b", name: "Beta", current: "2.0"),
                PanelRow(id: "c", name: "Gamma", current: "3.0", ignored: true),
            ]))
            store.upToDateExpanded = false
            store.ignoredExpanded = false
            host.showPanel()
            settlePanel()
            assertPinned(host, store: store, anchor: anchor)

            store.upToDateExpanded = true
            settlePanel()
            let appsOpen = host.windowFrame.height
            assertPinned(host, store: store, anchor: anchor)

            store.upToDateExpanded = false
            settlePanel()
            XCTAssertLessThan(host.windowFrame.height, appsOpen - 1)
            assertPinned(host, store: store, anchor: anchor)

            store.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "z", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending),
                PanelRow(id: "a", name: "Alpha", current: "1.0"),
                PanelRow(id: "b", name: "Beta", current: "2.0"),
                PanelRow(id: "c", name: "Gamma", current: "3.0", ignored: true),
            ]))
            store.upToDateExpanded = true
            settlePanel()
            let upToDateOpen = host.windowFrame.height
            assertPinned(host, store: store, anchor: anchor)

            store.upToDateExpanded = false
            settlePanel()
            XCTAssertLessThan(host.windowFrame.height, upToDateOpen - 1)
            assertPinned(host, store: store, anchor: anchor)

            store.ignoredExpanded = true
            settlePanel()
            let ignoredOpen = host.windowFrame.height
            assertPinned(host, store: store, anchor: anchor)
            store.apply(.unignore("c"))
            settlePanel()
            XCTAssertLessThan(host.windowFrame.height, ignoredOpen - 1)
            assertPinned(host, store: store, anchor: anchor)

            host.closePanel()
            host.anchorOverride = nil
            host.visibleOverride = nil
        }
    }

    func testRowBodyPressShowsThePressedPlate() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(phase: .upToDate, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "6.0"),
            ]))
            store.upToDateExpanded = true
            let box = FrameBox()
            let size = CGSize(width: 340, height: 220)
            let root = PanelView(store: store)
                .frame(width: size.width, height: size.height, alignment: .top)
                .backgroundPreferenceValue(PanelFrameKey.self) { anchors in
                    GeometryReader { proxy in
                        Color.clear.preference(key: ResolvedFrameKey.self, value: anchors.mapValues { proxy[$0] })
                    }
                }
                .onPreferenceChange(ResolvedFrameKey.self) { box.rects = $0 }
            GlassWarmup.prepare()
            let controller = NSHostingController(rootView: root)
            let window = NSWindow(contentViewController: controller)
            window.setContentSize(size)
            window.setFrameOrigin(NSPoint(x: 180, y: 320))
            window.isReleasedWhenClosed = false
            window.makeKeyAndOrderFront(nil)
            RunLoop.current.run(until: Date().addingTimeInterval(0.3))
            guard let name = box.rects["name-zoom"], name.width > 1 else {
                window.close()
                XCTFail("missing row")
                return
            }
            let content = window.contentView
            func point(flipped: Bool) -> NSPoint {
                let height = content?.bounds.height ?? size.height
                let y = flipped ? name.midY : height - name.midY
                let local = NSPoint(x: name.midX, y: y)
                return content?.convert(local, to: nil) ?? local
            }
            func down(at point: NSPoint) {
                sendMouse(.leftMouseDown, at: point, window: window)
                sendMouse(.leftMouseDragged, at: NSPoint(x: point.x + 4, y: point.y), window: window)
                RunLoop.current.run(until: Date().addingTimeInterval(0.08))
            }
            down(at: point(flipped: content?.isFlipped ?? true))
            if store.pointer != .press("zoom") {
                down(at: point(flipped: !(content?.isFlipped ?? true)))
            }
            store.pointerMoved(over: "zoom", at: CGPoint(x: name.midX + 6, y: name.midY))
            XCTAssertEqual(store.pointer, .press("zoom"))
            XCTAssertEqual(store.pointer.plate("zoom"), true)
            if let point = content?.convert(NSPoint(x: name.midX, y: name.midY), to: nil) {
                sendMouse(.leftMouseUp, at: point, window: window)
            }
            window.close()
        }
    }

    func testPressedPlateUsesThePressedLevel() {
        onMain {
            let size = CGSize(width: 100, height: 64)
            let plate = HoverPlate(pressed: false).frame(width: 60, height: 24).padding(20)
            let down = HoverPlate(pressed: true).frame(width: 60, height: 24).padding(20)
            guard let hover = render(plate, size: size), let pressed = render(down, size: size) else {
                XCTFail("plate did not render")
                return
            }
            let area = NSRect(x: 40, y: 24, width: 20, height: 16)
            let hoverAlpha = regionMean(hover, area, points: size).3
            let pressedAlpha = regionMean(pressed, area, points: size).3
            XCTAssertGreaterThan(pressedAlpha, hoverAlpha + 0.015)
            XCTAssertEqual(Double(pressedAlpha), Metrics.pressed, accuracy: 0.06)
            let store = PanelStore()
            store.replace(PanelSnapshot(rows: [PanelRow(id: "zoom", name: "Zoom", outcome: .pending)]))
            store.pointerPressed("zoom", down: true)
            XCTAssertEqual(store.pointer.plate("zoom"), true)
            store.pointerPressed("zoom", down: false)
            XCTAssertEqual(store.pointer.plate("zoom"), false)
        }
    }

    func testDarkAndLightContrastOnRealGlass() throws {
        let root = repoRoot()
        let panel = try String(contentsOf: root.appendingPathComponent("ui/Sources/UpdaterUI/PanelView.swift"), encoding: .utf8)
        let settings = try String(contentsOf: root.appendingPathComponent("ui/Sources/UpdaterUI/SettingsView.swift"), encoding: .utf8)
        let build = try String(contentsOf: root.appendingPathComponent("scripts/build-panel.sh"), encoding: .utf8)
        XCTAssertTrue(panel.contains("PanelFit.darkUnderlay"))
        XCTAssertFalse(panel.contains("shape.fill(Color.black.opacity(0.2))"))
        XCTAssertTrue(settings.contains(".focusEffectDisabled()"))
        XCTAssertTrue(build.contains("--show-bin-path"))
        XCTAssertFalse(build.contains("*/release/*"))
        let missingGlass = GlassFlag()
        let worst = WorstContrast()
        onMain {
            let topDown = bitmapIsTopDown()
            var worstDark = 99.0
            for scheme in [ColorScheme.dark, ColorScheme.light] {
                for expanded in [false, true] {
                    let store = fitStore()
                    store.upToDateExpanded = expanded
                    store.ignoredExpanded = expanded
                    let box = FrameBox()
                    let size = CGSize(width: 400, height: 860)
                    guard let rep = render(
                        ContrastProbe(store: store, box: box).environment(\.colorScheme, scheme),
                        size: size
                    ) else {
                        XCTFail("panel did not render")
                        return
                    }
                    if scheme == .dark, !glassDrew(rep, size: size) {
                        missingGlass.value = true
                        continue
                    }
                    var keys = ["header-title": 4.5, "section-uptodate": 4.5, "name-zoom": 4.5, "version-zoom": 4.5, "glyph-check": 3.0]
                    if expanded {
                        keys["name-slack"] = 4.5
                        keys["version-slack"] = 4.5
                    }
                    for (key, minimum) in keys {
                        guard let rect = box.rects[key], rect.width > 1, rect.height > 1 else {
                            XCTFail("missing \(key)")
                            continue
                        }
                        let ratio = inkContrast(rep, rect: rect, topDown: topDown, canvas: size)
                        XCTAssertGreaterThanOrEqual(ratio, minimum, "\(scheme) \(key) expanded \(expanded)")
                        if scheme == .dark, key.hasPrefix("name-") || key == "header-title" || key.hasPrefix("section-") {
                            let ink = whitestInk(rep, rect: rect, topDown: topDown, canvas: size)
                            XCTAssertGreaterThanOrEqual(ink, 250.0 / 255.0, "\(key) expanded \(expanded)")
                            worstDark = min(worstDark, ratio)
                        }
                    }
                    if expanded, let name = box.rects["name-slack"], let version = box.rects["version-slack"], version.minX > name.maxX + 4 {
                        let band = CGRect(
                            x: name.maxX,
                            y: min(name.minY, version.minY),
                            width: version.minX - name.maxX,
                            height: max(name.maxY, version.maxY) - min(name.minY, version.minY)
                        )
                        let glyph = inkContrast(rep, rect: band, topDown: topDown, canvas: size)
                        XCTAssertGreaterThanOrEqual(glyph, 3, "\(scheme) ignored glyph")
                    } else if expanded {
                        XCTFail("missing ignored row anchors")
                    }
                }
            }
            worst.value = worstDark
        }
        if !missingGlass.value {
            let shipped = PanelFit.darkUnderlay
            let curve = underlayCurve()
            PanelFit.darkUnderlay = shipped
            for sample in curve {
                print("underlay \(sample.underlay) text \(sample.text) glyph \(sample.glyph)")
            }
            let texts = curve.map(\.text)
            let spread = (texts.max() ?? 0) - (texts.min() ?? 0)
            print("worst dark contrast \(worst.value) underlay \(shipped) spread \(spread)")
            XCTAssertGreaterThanOrEqual(worst.value, 5.5)
            if spread > 1.5, let lightest = curve.filter({ $0.text >= 5.5 && $0.glyph >= 3 }).map(\.underlay).min(), abs(lightest - shipped) > 0.001 {
                XCTFail("lightest underlay that holds 5.5/3 is \(lightest), shipped \(shipped)")
            }
        }
        try XCTSkipIf(missingGlass.value, "real glass did not draw on this runner")
    }

    func testDarkTextStaysFullPrimary() {
        updaterKeepFullPrimaryInk()
        onMain {
            XCTAssertEqual(valueOpacity(.dark), 1)
            XCTAssertEqual(valueOpacity(.light), Metrics.valueOpacity)
            let canvas = CGSize(width: 120, height: 80)
            for expanded in [false, true] {
                let probe = Text("Hg")
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(primaryInk(.dark))
                    .frame(width: 80, height: 36)
                    .modifier(PanelChrome(listsExpanded: expanded))
                    .environment(\.colorScheme, .dark)
                guard let rep = render(probe, size: canvas) else {
                    XCTFail("text did not render")
                    return
                }
                let ink = whitestInk(rep, rect: CGRect(origin: .zero, size: canvas), topDown: true, canvas: canvas)
                XCTAssertGreaterThanOrEqual(ink, 250.0 / 255.0, "expanded \(expanded)")
            }
        }
    }
}

private final class GlassFlag {
    var value = false
}

private final class WorstContrast {
    var value = 0.0
}

private func settlePanel() {
    RunLoop.current.run(until: Date().addingTimeInterval(0.25))
}

private func assertPinned(_ host: PanelHost, store: PanelStore, anchor: CGRect) {
    let fit = measuredPanelHeight(store)
    XCTAssertEqual(host.windowFrame.height, fit, accuracy: 1, "window \(host.windowFrame.height) fit \(fit)")
    XCTAssertEqual(host.windowFrame.maxY, anchor.minY - PanelFit.screenGap, accuracy: 1)
}

private func measuredPanelHeight(_ store: PanelStore) -> CGFloat {
    let meter = NSHostingView(rootView: PanelBody(store: store).frame(width: Metrics.panelWidth))
    meter.sizingOptions = [.intrinsicContentSize]
    meter.frame = NSRect(x: 0, y: 0, width: Metrics.panelWidth, height: 8)
    meter.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    return meter.intrinsicContentSize.height
}

private func sendMouse(_ type: NSEvent.EventType, at point: NSPoint, window: NSWindow) {
    guard let event = NSEvent.mouseEvent(
        with: type,
        location: point,
        modifierFlags: [],
        timestamp: ProcessInfo.processInfo.systemUptime,
        windowNumber: window.windowNumber,
        context: nil,
        eventNumber: 1,
        clickCount: 1,
        pressure: 1
    ) else { return }
    window.sendEvent(event)
}

private struct ResolvedFrameKey: PreferenceKey {
    static var defaultValue: [String: CGRect] = [:]
    static func reduce(value: inout [String: CGRect], nextValue: () -> [String: CGRect]) {
        value.merge(nextValue(), uniquingKeysWith: { $1 })
    }
}

private final class FrameBox {
    var rects: [String: CGRect] = [:]
    var overflow = false
    var size = CGSize.zero
}

private struct FitProbe: View {
    @ObservedObject var store: PanelStore
    var box: FrameBox
    var body: some View {
        PanelRoot(store: store)
            .onPreferenceChange(PanelSizeKey.self) { box.size = $0 }
            .onPreferenceChange(ListOverflowKey.self) { box.overflow = $0 }
    }
}

private struct ContrastProbe: View {
    @ObservedObject var store: PanelStore
    var box: FrameBox
    var body: some View {
        ZStack(alignment: .top) {
            Color(red: 1, green: 0.93, blue: 0.15)
            PanelView(store: store)
        }
        .backgroundPreferenceValue(PanelFrameKey.self) { anchors in
            GeometryReader { proxy in
                Color.clear.preference(key: ResolvedFrameKey.self, value: anchors.mapValues { proxy[$0] })
            }
        }
        .onPreferenceChange(ResolvedFrameKey.self) { box.rects = $0 }
    }
}

private struct UnderlaySample {
    var underlay: Double
    var text: Double
    var glyph: Double
}

private func underlayCurve() -> [UnderlaySample] {
    let topDown = bitmapIsTopDown()
    let size = CGSize(width: 400, height: 860)
    var samples: [UnderlaySample] = []
    for underlay in [0.20, 0.16, 0.12, 0.08, 0.04, 0.0] {
        PanelFit.darkUnderlay = underlay
        var text = 99.0
        var glyph = 99.0
        for expanded in [false, true] {
            let store = fitStore()
            store.upToDateExpanded = expanded
            store.ignoredExpanded = expanded
            let box = FrameBox()
            guard let rep = render(
                ContrastProbe(store: store, box: box).environment(\.colorScheme, .dark),
                size: size
            ) else { continue }
            let keys = expanded
                ? ["header-title", "section-uptodate", "name-zoom", "name-slack"]
                : ["header-title", "section-uptodate", "name-zoom"]
            for key in keys {
                guard let rect = box.rects[key], rect.width > 1 else { continue }
                text = min(text, inkContrast(rep, rect: rect, topDown: topDown, canvas: size))
            }
            if let rect = box.rects["glyph-check"], rect.width > 1 {
                glyph = min(glyph, inkContrast(rep, rect: rect, topDown: topDown, canvas: size))
            }
            if expanded, let name = box.rects["name-slack"], let version = box.rects["version-slack"], version.minX > name.maxX + 4 {
                let band = CGRect(
                    x: name.maxX,
                    y: min(name.minY, version.minY),
                    width: version.minX - name.maxX,
                    height: max(name.maxY, version.maxY) - min(name.minY, version.minY)
                )
                glyph = min(glyph, inkContrast(rep, rect: band, topDown: topDown, canvas: size))
            }
        }
        samples.append(UnderlaySample(underlay: underlay, text: text, glyph: glyph))
    }
    return samples
}

private func fitStore() -> PanelStore {
    let store = PanelStore()
    store.replace(PanelSnapshot(phase: .updates, rows: [
        PanelRow(id: "zoom", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending),
        PanelRow(id: "code", name: "Visual Studio Code", current: "1.106.2", latest: "1.107.0", outcome: .pending),
        PanelRow(id: "slack", name: "Slack", current: "4.47.65", ignored: true),
    ]))
    return store
}

private func fitRows(_ count: Int) -> [PanelRow] {
    (0..<count).map { index in
        PanelRow(id: "app-\(index)", name: "App \(index)", current: "1.0")
    }
}

@MainActor
private func listOverflow(count: Int) -> Bool {
    let store = PanelStore()
    store.replace(PanelSnapshot(phase: .upToDate, rows: fitRows(count)))
    store.upToDateExpanded = true
    let box = FrameBox()
    _ = render(
        PanelView(store: store, chrome: false)
            .onPreferenceChange(ListOverflowKey.self) { box.overflow = $0 },
        size: CGSize(width: 360, height: 900)
    )
    return box.overflow
}

private func repoRoot() -> URL {
    URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
}

@MainActor
private func bitmapIsTopDown() -> Bool {
    let probe = VStack(spacing: 0) {
        Color.red.frame(height: 10)
        Color.blue.frame(height: 10)
    }
    guard let rep = render(probe, size: CGSize(width: 20, height: 20)) else { return true }
    let top = sample(rep, 10, 4)
    return top.0 > top.2
}

private func glassDrew(_ rep: NSBitmapImageRep, size: CGSize) -> Bool {
    let outside = sample(rep, 2, max(rep.pixelsHigh - 3, 0))
    let scaleX = CGFloat(rep.pixelsWide) / max(size.width, 1)
    let scaleY = CGFloat(rep.pixelsHigh) / max(size.height, 1)
    let inside = sample(rep, Int(200 * scaleX), Int(70 * scaleY))
    return abs(inside.0 - outside.0) > 0.04 || abs(inside.1 - outside.1) > 0.04 || abs(inside.2 - outside.2) > 0.04
}

private func inkContrast(_ rep: NSBitmapImageRep, rect: CGRect, topDown: Bool, canvas: CGSize) -> Double {
    let scaleX = CGFloat(rep.pixelsWide) / max(canvas.width, 1)
    let scaleY = CGFloat(rep.pixelsHigh) / max(canvas.height, 1)
    var pixels: [(CGFloat, CGFloat, CGFloat, CGFloat)] = []
    var y = Int(rect.minY * scaleY)
    let yEnd = max(Int(rect.maxY * scaleY), y + 1)
    let xStart = Int(rect.minX * scaleX)
    let xEnd = max(Int(rect.maxX * scaleX), xStart + 1)
    while y < yEnd {
        let bitmapY = topDown ? y : rep.pixelsHigh - 1 - y
        var x = xStart
        while x < xEnd {
            if x >= 0, bitmapY >= 0, x < rep.pixelsWide, bitmapY < rep.pixelsHigh {
                pixels.append(sample(rep, x, bitmapY))
            }
            x += 1
        }
        y += 1
    }
    guard pixels.count > 4 else { return 0 }
    var darkest = pixels[0]
    var lightest = pixels[0]
    for pixel in pixels {
        if channelLuma(pixel) < channelLuma(darkest) { darkest = pixel }
        if channelLuma(pixel) > channelLuma(lightest) { lightest = pixel }
    }
    return contrast(lightest, darkest)
}

private func whitestInk(_ rep: NSBitmapImageRep, rect: CGRect, topDown: Bool, canvas: CGSize) -> Double {
    let scaleX = CGFloat(rep.pixelsWide) / max(canvas.width, 1)
    let scaleY = CGFloat(rep.pixelsHigh) / max(canvas.height, 1)
    var whitest = 0.0
    var y = Int(rect.minY * scaleY)
    let yEnd = max(Int(rect.maxY * scaleY), y + 1)
    let xStart = Int(rect.minX * scaleX)
    let xEnd = max(Int(rect.maxX * scaleX), xStart + 1)
    while y < yEnd {
        let bitmapY = topDown ? y : rep.pixelsHigh - 1 - y
        var x = xStart
        while x < xEnd {
            if x >= 0, bitmapY >= 0, x < rep.pixelsWide, bitmapY < rep.pixelsHigh {
                let pixel = sample(rep, x, bitmapY)
                whitest = max(whitest, Double(min(pixel.0, pixel.1, pixel.2)))
            }
            x += 1
        }
        y += 1
    }
    return whitest
}

private func channelLuma(_ pixel: (CGFloat, CGFloat, CGFloat, CGFloat)) -> Double {
    0.2126 * Double(pixel.0) + 0.7152 * Double(pixel.1) + 0.0722 * Double(pixel.2)
}
