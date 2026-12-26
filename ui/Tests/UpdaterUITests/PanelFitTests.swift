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

    func testExpandedFailuresShareShortPanelWithUpdatesAndSections() {
        onMain {
            let store = PanelStore()
            store.panelLimit = 480
            var snapshot = PanelSnapshot(phase: .updates, rows: fitRows(30))
            for index in 0..<12 {
                snapshot.rows[index].outcome = .pending
                snapshot.rows[index].latest = "2"
            }
            for index in 24..<30 { snapshot.rows[index].ignored = true }
            snapshot.checkFailed = true
            snapshot.uncheckedApps = 12
            snapshot.failures = (12..<24).map { CheckFailure(name: "App \($0)", source: "sparkle", reason: "Timed out") }
            store.replace(snapshot)
            store.failuresExpanded = true
            store.upToDateExpanded = true
            store.ignoredExpanded = true
            let box = FrameBox()
            _ = render(WidthProbe(store: store, box: box), size: CGSize(width: 400, height: 900))
            for id in ["card-failures", "card-updates", "card-uptodate", "section-ignored", "card-ignored", "panel-stack"] {
                guard let rect = box.rects[id] else { return XCTFail("Missing \(id)") }
                XCTAssertLessThanOrEqual(rect.maxY, store.panelLimit + 1, id)
                if id.hasPrefix("card-") { XCTAssertGreaterThan(rect.height, 40, id) }
            }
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
            let host = NSHostingView(rootView: root)
            let window = NSWindow(
                contentRect: NSRect(x: 220, y: 360, width: size.width, height: size.height),
                styleMask: [.borderless],
                backing: .buffered,
                defer: false
            )
            window.contentView = host
            window.isReleasedWhenClosed = false
            window.orderFrontRegardless()
            window.makeKey()
            RunLoop.current.run(until: Date().addingTimeInterval(0.4))
            guard let name = box.rects["name-zoom"], name.width > 1 else {
                window.close()
                XCTFail("missing row")
                return
            }
            func deliver(_ viewY: CGFloat) {
                let windowPoint = host.convert(NSPoint(x: name.midX, y: viewY), to: nil)
                guard let down = mouse(type: .leftMouseDown, at: windowPoint, window: window),
                      let drag = mouse(type: .leftMouseDragged, at: NSPoint(x: windowPoint.x + 3, y: windowPoint.y), window: window) else { return }
                host.mouseDown(with: down)
                window.sendEvent(down)
                host.mouseDragged(with: drag)
                window.sendEvent(drag)
                RunLoop.current.run(until: Date().addingTimeInterval(0.05))
            }
            deliver(name.midY)
            if store.pointer != .press("zoom") {
                deliver(host.bounds.height - name.midY)
            }
            let hit = host.hitTest(NSPoint(x: name.midX, y: name.midY))
            store.pointerMoved(over: "zoom", at: CGPoint(x: name.midX + 6, y: name.midY))
            XCTAssertEqual(
                store.pointer,
                .press("zoom"),
                "flipped \(host.isFlipped) recognizers \(host.gestureRecognizers.count) hit \(String(describing: hit.map { type(of: $0) }))"
            )
            XCTAssertEqual(store.pointer.plate("zoom"), true)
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
                        if scheme == .dark, key.hasPrefix("name-") || key.hasPrefix("version-") || key == "header-title" || key.hasPrefix("section-") {
                            let ink = whitestInk(rep, rect: rect, topDown: topDown, canvas: size)
                            XCTAssertGreaterThanOrEqual(ink, 250.0 / 255.0, "\(key) expanded \(expanded)")
                        }
                        if scheme == .dark, key.hasPrefix("name-") || key == "header-title" || key.hasPrefix("section-") {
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
            print("worst dark contrast \(worst.value) underlay \(PanelFit.darkUnderlay)")
            XCTAssertGreaterThanOrEqual(worst.value, 5.5)
        }
        try XCTSkipIf(missingGlass.value, "real glass did not draw on this runner")
    }

    func testBrightBackdropRowAndUpdateAllContrast() throws {
        let missingGlass = GlassFlag()
        onMain {
            let topDown = bitmapIsTopDown()
            let size = CGSize(width: 400, height: 900)
            let dark = PanelStore()
            dark.replace(PanelSnapshot(phase: .upToDate, rows: [
                PanelRow(id: "mail", name: "Mail", current: "1.2"),
                PanelRow(id: "notes", name: "Notes", current: "2.4"),
                PanelRow(id: "slack", name: "Slack", current: "4.47", ignored: true),
            ]))
            dark.upToDateExpanded = true
            dark.ignoredExpanded = true
            dark.pointer = .hover("notes")
            let darkBox = FrameBox()
            guard let darkRep = render(
                ContrastProbe(store: dark, box: darkBox).environment(\.colorScheme, .dark),
                size: size
            ) else {
                XCTFail("dark panel did not render")
                return
            }
            if glassDrew(darkRep, size: size) {
                let keys: [(String, Double)] = [
                    ("name-mail", 4.5), ("version-mail", 4.5),
                    ("name-notes", 4.5), ("version-notes", 4.5),
                    ("name-slack", 4.5), ("version-slack", 4.5),
                    ("header-title", 4.8), ("section-uptodate", 4.8), ("section-ignored", 4.8),
                    ("count-uptodate", 4.8), ("count-ignored", 4.8),
                ]
                var lowest = 99.0
                var labelWorst = 99.0
                for (key, floor) in keys {
                    guard let rect = darkBox.rects[key], rect.width > 1, rect.height > 1 else {
                        XCTFail("missing \(key)")
                        continue
                    }
                    let ratio = floor >= 4.8
                        ? worstPixelContrast(darkRep, rect: rect, topDown: topDown, canvas: size)
                        : inkContrast(darkRep, rect: rect, topDown: topDown, canvas: size)
                    let ink = whitestInk(darkRep, rect: rect, topDown: topDown, canvas: size)
                    print("bright \(key) \(ratio)")
                    XCTAssertGreaterThanOrEqual(ratio, floor, key)
                    XCTAssertGreaterThanOrEqual(ink, 250.0 / 255.0, key)
                    lowest = min(lowest, ratio)
                    if floor >= 4.8 { labelWorst = min(labelWorst, ratio) }
                }
                guard let stack = darkBox.rects["panel-stack"], stack.width > 1 else {
                    XCTFail("missing panel-stack")
                    return
                }
                let besideTitle = bareGlassRect(beside: darkBox.rects["header-title"], stack: stack)
                let glass = meanRelativeLuma(darkRep, rect: besideTitle, topDown: topDown, canvas: size)
                print("bright glass luma \(glass) underlay \(PanelFit.darkUnderlay)")
                for key in ["header-title", "section-uptodate", "section-ignored"] {
                    guard let text = darkBox.rects[key] else {
                        XCTFail("missing \(key)")
                        continue
                    }
                    let gap = glyphGapLuma(darkRep, rect: text, topDown: topDown, canvas: size)
                    let beside = meanRelativeLuma(
                        darkRep,
                        rect: bareGlassRect(beside: text, stack: stack),
                        topDown: topDown,
                        canvas: size
                    )
                    print("bright gap \(key) \(gap) beside \(beside)")
                    XCTAssertEqual(gap, beside, accuracy: 0.01, "\(key) plate")
                }
                print("bright dark worst \(lowest) label worst \(labelWorst) cardUnderlay \(PanelFit.cardUnderlay)")
            } else {
                missingGlass.value = true
            }
            let light = PanelStore()
            light.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending),
            ]))
            let lightBox = FrameBox()
            guard let lightRep = render(
                ContrastProbe(store: light, box: lightBox).environment(\.colorScheme, .light),
                size: size
            ) else {
                XCTFail("light panel did not render")
                return
            }
            guard let label = lightBox.rects["update-all"], label.width > 1 else {
                XCTFail("missing update-all")
                return
            }
            let labelRatio = inkContrast(lightRep, rect: label, topDown: topDown, canvas: size)
            print("bright update-all \(labelRatio)")
            XCTAssertGreaterThanOrEqual(labelRatio, 4.5, "update-all")
        }
        try XCTSkipIf(missingGlass.value, "real glass did not draw on this runner")
    }

    func testHoverKeepsLongNamesInsideTheCard() {
        onMain {
            let resting = hoverFrames(nil)
            for (id, name) in [("zed", "@zed-industries/codex-acp"), ("long", String(repeating: "m", count: 60))] {
                let hovered = hoverFrames(id)
                for key in ["panel-stack", "card-uptodate", "update-all-frame"] {
                    guard let before = resting[key], let during = hovered[key] else {
                        XCTFail("missing \(key) for \(name)")
                        continue
                    }
                    XCTAssertEqual(before.minX, during.minX, accuracy: 1, "\(key) minX \(name)")
                    XCTAssertEqual(before.minY, during.minY, accuracy: 1, "\(key) minY \(name)")
                    XCTAssertEqual(before.width, during.width, accuracy: 1, "\(key) width \(name)")
                    XCTAssertEqual(before.height, during.height, accuracy: 1, "\(key) height \(name)")
                    XCTAssertGreaterThanOrEqual(during.minX, -1, key)
                    XCTAssertLessThanOrEqual(during.maxX, Metrics.panelWidth + 1, key)
                    print("hover \(name) \(key) \(during.minX),\(during.width)")
                }
                guard let beforeName = resting["name-\(id)"], let duringName = hovered["name-\(id)"] else {
                    XCTFail("missing name \(name)")
                    continue
                }
                XCTAssertLessThan(beforeName.height, 22, "\(name) wrapped")
                XCTAssertLessThan(duringName.height, 22, "\(name) wrapped while hovered")
                XCTAssertLessThan(duringName.width, beforeName.width - 16, "\(name) did not truncate")
                if let card = hovered["card-uptodate"] {
                    XCTAssertLessThanOrEqual(duringName.maxX, card.maxX + 1, name)
                }
            }
        }
    }

    func testFirstOpenCentersOnTheNewStatusItemFrame() {
        onMain {
            let host = PanelHost.shared
            let previousAnchor = host.anchorOverride
            let previousVisible = host.visibleOverride
            let previousButton = host.anchorButton
            let window = NSWindow(
                contentRect: NSRect(x: 400, y: 700, width: 500, height: 40),
                styleMask: [.borderless],
                backing: .buffered,
                defer: false
            )
            defer {
                host.closePanel()
                host.anchorOverride = previousAnchor
                host.visibleOverride = previousVisible
                host.anchorButton = previousButton
                window.orderOut(nil)
            }
            host.anchorOverride = nil
            host.visibleOverride = CGRect(x: 0, y: 0, width: 1600, height: 1000)
            let content = NSView(frame: NSRect(x: 0, y: 0, width: 500, height: 40))
            window.contentView = content
            let button = NSButton(title: "", target: nil, action: nil)
            button.isBordered = false
            button.imagePosition = .imageLeading
            button.image = NSImage(systemSymbolName: "circle", accessibilityDescription: nil)
            button.translatesAutoresizingMaskIntoConstraints = false
            content.addSubview(button)
            NSLayoutConstraint.activate([
                button.centerYAnchor.constraint(equalTo: content.centerYAnchor),
                button.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -8),
            ])
            window.orderFrontRegardless()
            window.layoutIfNeeded()
            let narrow = button.frame.width
            button.title = "1"
            host.anchorButton = button
            host.showPanel()
            window.layoutIfNeeded()
            let anchor = window.convertToScreen(button.convert(button.bounds, to: nil))
            print("status width \(narrow) -> \(button.frame.width) panel \(host.windowFrame.midX) button \(anchor.midX)")
            XCTAssertGreaterThan(button.frame.width, narrow + 4, "status item width did not change")
            XCTAssertEqual(host.windowFrame.midX, anchor.midX, accuracy: 1)
        }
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

private func mouse(type: NSEvent.EventType, at point: NSPoint, window: NSWindow) -> NSEvent? {
    NSEvent.mouseEvent(
        with: type,
        location: point,
        modifierFlags: [],
        timestamp: ProcessInfo.processInfo.systemUptime,
        windowNumber: window.windowNumber,
        context: nil,
        eventNumber: 1,
        clickCount: 1,
        pressure: 1
    )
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

@MainActor
private func hoverFrames(_ hover: String?) -> [String: CGRect] {
    let store = PanelStore()
    store.replace(PanelSnapshot(phase: .updates, rows: [
        PanelRow(id: "zoom", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending),
        PanelRow(id: "zed", name: "@zed-industries/codex-acp", current: "0.16.0"),
        PanelRow(id: "long", name: String(repeating: "m", count: 60), current: "1.0"),
    ]))
    store.upToDateExpanded = true
    if let hover {
        store.pointer = .hover(hover)
    }
    let box = FrameBox()
    _ = render(
        WidthProbe(store: store, box: box),
        size: CGSize(width: Metrics.panelWidth, height: 720)
    )
    return box.rects
}

private struct WidthProbe: View {
    @ObservedObject var store: PanelStore
    var box: FrameBox
    var body: some View {
        PanelView(store: store)
            .backgroundPreferenceValue(PanelFrameKey.self) { anchors in
                GeometryReader { proxy in
                    Color.clear.preference(key: ResolvedFrameKey.self, value: anchors.mapValues { proxy[$0] })
                }
            }
            .onPreferenceChange(ResolvedFrameKey.self) { box.rects = $0 }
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

private func relativeLuminance(_ pixel: (CGFloat, CGFloat, CGFloat, CGFloat)) -> Double {
    func channel(_ value: CGFloat) -> Double {
        let v = Double(value)
        return v <= 0.04045 ? v / 12.92 : pow((v + 0.055) / 1.055, 2.4)
    }
    return 0.2126 * channel(pixel.0) + 0.7152 * channel(pixel.1) + 0.0722 * channel(pixel.2)
}

private func pixels(in rect: CGRect, rep: NSBitmapImageRep, topDown: Bool, canvas: CGSize) -> [(CGFloat, CGFloat, CGFloat, CGFloat)] {
    let scaleX = CGFloat(rep.pixelsWide) / max(canvas.width, 1)
    let scaleY = CGFloat(rep.pixelsHigh) / max(canvas.height, 1)
    var found: [(CGFloat, CGFloat, CGFloat, CGFloat)] = []
    var y = Int(rect.minY * scaleY)
    let yEnd = max(Int(rect.maxY * scaleY), y + 1)
    let xStart = Int(rect.minX * scaleX)
    let xEnd = max(Int(rect.maxX * scaleX), xStart + 1)
    while y < yEnd {
        let bitmapY = topDown ? y : rep.pixelsHigh - 1 - y
        var x = xStart
        while x < xEnd {
            if x >= 0, bitmapY >= 0, x < rep.pixelsWide, bitmapY < rep.pixelsHigh {
                found.append(sample(rep, x, bitmapY))
            }
            x += 1
        }
        y += 1
    }
    return found
}

private func bareGlassRect(beside text: CGRect?, stack: CGRect) -> CGRect {
    let midY = text?.midY ?? stack.minY + 16
    return CGRect(x: stack.minX + 8, y: midY - 2, width: 3, height: 4)
}

private func meanRelativeLuma(_ rep: NSBitmapImageRep, rect: CGRect, topDown: Bool, canvas: CGSize) -> Double {
    let found = pixels(in: rect, rep: rep, topDown: topDown, canvas: canvas)
    guard !found.isEmpty else { return 0 }
    return found.reduce(0.0) { $0 + relativeLuminance($1) } / Double(found.count)
}

/// Median relative luminance of the dark cluster behind the glyphs, the pixels
/// that are the row background rather than the ink or its fringe.
private func glyphGapLuma(_ rep: NSBitmapImageRep, rect: CGRect, topDown: Bool, canvas: CGSize) -> Double {
    let values = backgroundCluster(pixels(in: rect, rep: rep, topDown: topDown, canvas: canvas)).map(relativeLuminance).sorted()
    guard !values.isEmpty else { return 0 }
    return values[values.count / 2]
}

/// Contrast of the ink against the brightest background pixel in the glyph box.
private func worstPixelContrast(_ rep: NSBitmapImageRep, rect: CGRect, topDown: Bool, canvas: CGSize) -> Double {
    let found = pixels(in: rect, rep: rep, topDown: topDown, canvas: canvas)
    guard let ink = found.max(by: { relativeLuminance($0) < relativeLuminance($1) }) else { return 0 }
    let cluster = backgroundCluster(found)
    guard let worst = cluster.max(by: { relativeLuminance($0) < relativeLuminance($1) }) else {
        return inkContrast(rep, rect: rect, topDown: topDown, canvas: canvas)
    }
    return contrast(ink, worst)
}

private func backgroundCluster(_ found: [(CGFloat, CGFloat, CGFloat, CGFloat)]) -> [(CGFloat, CGFloat, CGFloat, CGFloat)] {
    let dark = found.filter { relativeLuminance($0) < 0.55 }
    guard let floor = dark.map(relativeLuminance).min() else { return [] }
    return dark.filter { relativeLuminance($0) <= floor + 0.08 }
}
