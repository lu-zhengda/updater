import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelPixelTests: XCTestCase {
    func testHoverPlateIsFlatAndHasNoRim() {
        onMain {
            guard let rep = render(HoverPlate(pressed: false).frame(width: 60, height: 24).padding(20), size: CGSize(width: 100, height: 64)) else {
                XCTFail("hover plate did not render")
                return
            }
            let center = sample(rep, 50, 32)
            let inside = sample(rep, 32, 32)
            let outside = sample(rep, 4, 4)
            XCTAssertGreaterThan(center.3, 0.05)
            XCTAssertLessThan(center.3, 0.12)
            XCTAssertEqual(inside.3, center.3, accuracy: 0.02)
            XCTAssertLessThan(outside.3, 0.02)
        }
    }

    func testCardFillIsFlat() {
        onMain {
            let card = FlatCard { Color.clear.frame(width: 80, height: 24) }
                .frame(width: 100, height: 40)
            guard let rep = render(card, size: CGSize(width: 100, height: 40)) else {
                XCTFail("card did not render")
                return
            }
            let pixel = sample(rep, 50, 20)
            XCTAssertGreaterThan(pixel.3, 0.03)
            XCTAssertLessThan(pixel.3, 0.09)
            XCTAssertEqual(pixel.0, pixel.1, accuracy: 0.04)
            XCTAssertEqual(pixel.1, pixel.2, accuracy: 0.04)
        }
    }

    func testSectionHeaderHasNoFill() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(phase: .updates, rows: [PanelRow(id: "a", name: "Alpha", current: "1")]))
            let header = PanelView(store: store, chrome: false)
                .frame(width: Metrics.panelWidth, height: 80, alignment: .top)
            guard let rep = render(header, size: CGSize(width: 340, height: 80)) else {
                XCTFail("header did not render")
                return
            }
            let gap = sample(rep, 200, 64)
            XCTAssertLessThan(gap.3, 0.04)
        }
    }

    func testSolidAccentMatchesOffGlass() {
        onMain {
            for scheme in [ColorScheme.light, ColorScheme.dark] {
                let swatch = RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(Solid.accent(scheme))
                    .frame(width: 40, height: 40)
                let onGlass = swatch.modifier(PanelChrome(listsExpanded: false))
                guard let plain = render(swatch.environment(\.colorScheme, scheme), size: CGSize(width: 40, height: 40)),
                      let glass = render(onGlass.environment(\.colorScheme, scheme), size: CGSize(width: 80, height: 80)) else {
                    XCTFail("accent did not render")
                    return
                }
                let a = sample(plain, 20, 20)
                let b = sample(glass, 40, 40)
                XCTAssertEqual(a.0, b.0, accuracy: 0.02)
                XCTAssertEqual(a.1, b.1, accuracy: 0.02)
                XCTAssertEqual(a.2, b.2, accuracy: 0.02)
            }
        }
    }

    func testContrastOnGlass() {
        onMain {
            self.assertContrast(scheme: .light, background: Color.white, opacity: valueOpacity(.light))
            self.assertContrast(scheme: .dark, background: Color(white: 0.12), opacity: valueOpacity(.dark))
        }
    }

    func testLabelGap() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "code", name: "Visual Studio Code", current: "1.106.2", latest: "1.107.0", outcome: .pending),
            ]))
            let box = GapBox()
            _ = render(GapProbe(store: store, box: box), size: CGSize(width: 340, height: 220))
            XCTAssertGreaterThanOrEqual(box.value, Metrics.labelGap)
        }
    }

    func testNoShadowOutsideRoundedCorners() {
        onMain {
            let store = PanelStore()
            store.replace(PanelSnapshot(phase: .updates, rows: [
                PanelRow(id: "zoom", name: "Zoom", current: "1", latest: "2", outcome: .pending),
            ]))
            let canvas = ZStack(alignment: .top) {
                Color(white: 0.5)
                PanelView(store: store).padding(.top, 48)
            }
            guard let rep = render(canvas, size: CGSize(width: 500, height: 420)) else {
                XCTFail("panel did not render")
                return
            }
            let corner = sample(rep, 4, 4)
            let backdrop = sample(rep, 490, 410)
            XCTAssertEqual(corner.0, backdrop.0, accuracy: 0.02)
            XCTAssertEqual(corner.1, backdrop.1, accuracy: 0.02)
            XCTAssertEqual(corner.2, backdrop.2, accuracy: 0.02)
        }
    }

    func testRealIconUsesASystemImageOrTheGenericFallback() {
        onMain {
            let fallback = AppIconSource.image(path: "", size: 32)
            XCTAssertGreaterThan(fallback.size.width, 0)
            if let path = AppIconSource.systemAppPath() {
                let icon = AppIconSource.image(path: path, size: 32)
                XCTAssertGreaterThan(icon.size.width, 0)
                XCTAssertFalse(path.contains("/Users") || path.contains("/home"))
            }
        }
    }

    @MainActor
    private func assertContrast(scheme: ColorScheme, background: Color, opacity: Double) {
        let probe = ZStack {
            background
            Text("H")
                .font(.system(size: 72, weight: .semibold))
                .foregroundStyle(Color.primary.opacity(opacity))
        }
        .environment(\.colorScheme, scheme)
        guard let rep = render(probe, size: CGSize(width: 120, height: 120)) else {
            XCTFail("contrast probe did not render")
            return
        }
        let ground = sample(rep, 4, 4)
        var text = ground
        var best = 0.0
        for y in stride(from: 20, to: 100, by: 2) {
            for x in stride(from: 20, to: 100, by: 2) {
                let pixel = sample(rep, x, y)
                let score = abs(pixel.0 - ground.0) + abs(pixel.1 - ground.1) + abs(pixel.2 - ground.2)
                if score > best {
                    best = score
                    text = pixel
                }
            }
        }
        XCTAssertGreaterThan(best, 0.2)
        XCTAssertGreaterThanOrEqual(contrast(text, ground), 4.5)
    }
}

final class GapBox {
    var value: CGFloat = -1
}

struct GapProbe: View {
    @ObservedObject var store: PanelStore
    var box: GapBox
    var body: some View {
        PanelView(store: store, chrome: false)
            .overlayPreferenceValue(PanelFrameKey.self) { anchors in
                GeometryReader { proxy in
                    Color.clear.onAppear {
                        guard let name = anchors["name-code"], let trail = anchors["trail-code"] else { return }
                        box.value = proxy[trail].minX - proxy[name].maxX
                    }
                }
            }
    }
}

final class SchemeBox {
    var scheme: ColorScheme = .light
}

struct SchemeReader: View {
    var box: SchemeBox
    @Environment(\.colorScheme) private var scheme
    var body: some View {
        Color.clear.onAppear { box.scheme = scheme }
    }
}

@MainActor
func render<V: View>(_ view: V, size: CGSize) -> NSBitmapImageRep? {
    let box = SchemeBox()
    let host = NSHostingView(rootView: view.frame(width: size.width, height: size.height).background(SchemeReader(box: box)))
    host.frame = NSRect(origin: .zero, size: size)
    let window = NSWindow(
        contentRect: NSRect(origin: .zero, size: size),
        styleMask: [.borderless],
        backing: .buffered,
        defer: false
    )
    window.isOpaque = false
    window.backgroundColor = .clear
    window.isReleasedWhenClosed = false
    window.contentView = host
    host.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    if box.scheme == .dark {
        window.appearance = NSAppearance(named: .darkAqua)
        host.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    }
    guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return nil }
    host.cacheDisplay(in: host.bounds, to: rep)
    window.close()
    return rep
}

func sample(_ rep: NSBitmapImageRep, _ x: Int, _ y: Int) -> (CGFloat, CGFloat, CGFloat, CGFloat) {
    let point = NSPoint(x: x, y: y)
    guard let color = rep.colorAt(x: Int(point.x), y: Int(point.y))?.usingColorSpace(.sRGB) else {
        return (0, 0, 0, 0)
    }
    return (color.redComponent, color.greenComponent, color.blueComponent, color.alphaComponent)
}

func contrast(_ a: (CGFloat, CGFloat, CGFloat, CGFloat), _ b: (CGFloat, CGFloat, CGFloat, CGFloat)) -> Double {
    func channel(_ value: CGFloat) -> Double {
        let v = Double(value)
        return v <= 0.04045 ? v / 12.92 : pow((v + 0.055) / 1.055, 2.4)
    }
    func luminance(_ pixel: (CGFloat, CGFloat, CGFloat, CGFloat)) -> Double {
        0.2126 * channel(pixel.0) + 0.7152 * channel(pixel.1) + 0.0722 * channel(pixel.2)
    }
    let hi = max(luminance(a), luminance(b))
    let lo = min(luminance(a), luminance(b))
    return (hi + 0.05) / (lo + 0.05)
}
