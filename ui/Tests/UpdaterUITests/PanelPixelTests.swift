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
            let plate = CGSize(width: 100, height: 64)
            let center = regionMean(rep, NSRect(x: 40, y: 24, width: 20, height: 16), points: plate)
            let inside = regionMean(rep, NSRect(x: 24, y: 24, width: 16, height: 16), points: plate)
            let outside = regionMean(rep, NSRect(x: 0, y: 0, width: 10, height: 10), points: plate)
            XCTAssertGreaterThan(center.3, 0.04)
            XCTAssertLessThan(center.3, 0.2)
            XCTAssertEqual(inside.3, center.3, accuracy: 0.06)
            XCTAssertLessThan(outside.3, max(center.3 * 0.5, 0.03))
        }
    }

    func testCardFillIsFlat() {
        onMain {
            let card = FlatCard { Color.clear.frame(width: 80, height: 24) }
                .frame(width: 100, height: 40)
                .environment(\.colorScheme, .light)
            guard let rep = render(card, size: CGSize(width: 100, height: 40)) else {
                XCTFail("card did not render")
                return
            }
            let pixel = regionMean(rep, NSRect(x: 40, y: 12, width: 20, height: 16), points: CGSize(width: 100, height: 40))
            XCTAssertGreaterThan(pixel.3, 0.02)
            XCTAssertLessThan(pixel.3, 0.16)
            XCTAssertEqual(pixel.0, pixel.1, accuracy: 0.12)
            XCTAssertEqual(pixel.1, pixel.2, accuracy: 0.12)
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
            let gap = regionMean(rep, NSRect(x: 160, y: 52, width: 40, height: 16), points: CGSize(width: 340, height: 80))
            XCTAssertLessThan(gap.3, 0.08)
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
                let a = regionMean(plain, NSRect(x: 12, y: 12, width: 16, height: 16), points: CGSize(width: 40, height: 40))
                let b = regionMean(glass, NSRect(x: 32, y: 32, width: 16, height: 16), points: CGSize(width: 80, height: 80))
                XCTAssertEqual(a.0, b.0, accuracy: 0.08)
                XCTAssertEqual(a.1, b.1, accuracy: 0.08)
                XCTAssertEqual(a.2, b.2, accuracy: 0.08)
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
            let points = CGSize(width: 500, height: 420)
            let corner = regionMean(rep, NSRect(x: 0, y: 0, width: 28, height: 28), points: points)
            let backdrop = regionMean(rep, NSRect(x: 460, y: 380, width: 28, height: 28), points: points)
            XCTAssertEqual(corner.0, backdrop.0, accuracy: 0.12)
            XCTAssertEqual(corner.1, backdrop.1, accuracy: 0.12)
            XCTAssertEqual(corner.2, backdrop.2, accuracy: 0.12)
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

    func testStatusBarIconIsMenuBarSizedCrispTemplate() {
        onMain {
            let image = StatusBarIcon.image()
            XCTAssertEqual(image.size.height, StatusBarIcon.height, accuracy: 0.01)
            XCTAssertLessThanOrEqual(image.size.width, StatusBarIcon.height)
            XCTAssertTrue(image.isTemplate)
            XCTAssertFalse(image.representations.contains { $0 is NSBitmapImageRep })
            XCTAssertTrue(image.representations.contains { $0 is NSCustomImageRep })
            let scale: CGFloat = 2
            let pixels = Int(StatusBarIcon.height * scale)
            let midShare = statusBarIconMidAlphaShare(image, scale: scale, appearance: nil)
            let legacyImage = StatusBarIconReference.legacyCoverageImage(points: StatusBarIcon.height)
            legacyImage.isTemplate = true
            let legacyShare = statusBarIconMidAlphaShare(legacyImage, scale: scale, appearance: nil)
            XCTAssertLessThan(abs(midShare - legacyShare), 0.12)
            let legacy22 = StatusBarIconReference.legacyRasterMask(pixels: 22)
            let legacy = StatusBarIconReference.upscaleMask(legacy22, from: 22, to: pixels)
            let current = StatusBarIconReference.maskFromImage(image, pixels: pixels, appearance: nil)
            let iou = StatusBarIconReference.intersectionOverUnion(current, legacy)
            XCTAssertGreaterThan(iou, 0.82)
            let knockoutRow = StatusBarIconReference.knockoutLowestRowFromTop(image, pixels: pixels)
            XCTAssertGreaterThan(knockoutRow ?? 0, pixels / 2)
            let layout = StatusBarIconReference.stripLayoutPoints()
            XCTAssertEqual(layout.height, StatusBarIconReference.stripBarHeightPt)
            let blobGap = max(1, Int(StatusBarIconReference.stripGapPt * scale * 0.75))
            if let light = StatusBarIconReference.renderMenuBarStrip(scale: scale, dark: false) {
                XCTAssertEqual(light.pixelsHigh, Int(StatusBarIconReference.stripBarHeightPt * scale))
                XCTAssertEqual(light.pixelsWide, Int(ceil(layout.width * scale)))
                XCTAssertEqual(StatusBarIconReference.countSeparatedIconBlobs(light, minColumnGap: blobGap, dark: false), 5)
                let iconBoxes = StatusBarIconReference.iconInkBoundingBoxes(
                    light,
                    frames: layout.frames,
                    scale: scale,
                    dark: false
                )
                XCTAssertEqual(iconBoxes.count, 5)
                for (index, box) in iconBoxes.enumerated() {
                    XCTAssertFalse(box.isNull, "icon \(index) missing ink")
                    XCTAssertGreaterThanOrEqual(box.minX, 1)
                    XCTAssertGreaterThanOrEqual(box.minY, 1)
                    XCTAssertLessThanOrEqual(box.maxX, CGFloat(light.pixelsWide - 2))
                    XCTAssertLessThanOrEqual(box.maxY, CGFloat(light.pixelsHigh - 2))
                    let frame = layout.frames[index]
                    let framePx = CGRect(
                        x: floor(frame.minX * scale),
                        y: floor(frame.minY * scale),
                        width: ceil(frame.width * scale),
                        height: ceil(frame.height * scale)
                    )
                    XCTAssertTrue(framePx.contains(box))
                }
                if let ink = StatusBarIconReference.inkBoundingBox(light, dark: false) {
                    XCTAssertGreaterThanOrEqual(ink.minX, 1)
                    XCTAssertGreaterThanOrEqual(ink.minY, 1)
                    XCTAssertLessThanOrEqual(ink.maxX, CGFloat(light.pixelsWide - 2))
                    XCTAssertLessThanOrEqual(ink.maxY, CGFloat(light.pixelsHigh - 2))
                } else {
                    XCTFail("strip had no ink")
                }
                let attachment = XCTAttachment(image: NSImage(cgImage: light.cgImage!, size: light.size))
                attachment.name = "menubar-strip-light-2x"
                attachment.lifetime = .keepAlways
                self.add(attachment)
                StatusBarIconReference.writePNG(light, name: "menubar-strip-light-2x")
            } else {
                XCTFail("light menu bar strip did not render")
            }
            if let dark = StatusBarIconReference.renderMenuBarStrip(scale: scale, dark: true) {
                XCTAssertEqual(dark.pixelsHigh, 48)
                XCTAssertEqual(StatusBarIconReference.countSeparatedIconBlobs(dark, minColumnGap: blobGap, dark: true), 5)
                let attachment = XCTAttachment(image: NSImage(cgImage: dark.cgImage!, size: dark.size))
                attachment.name = "menubar-strip-dark-2x"
                attachment.lifetime = .keepAlways
                self.add(attachment)
                StatusBarIconReference.writePNG(dark, name: "menubar-strip-dark-2x")
            } else {
                XCTFail("dark menu bar strip did not render")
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
        let ground = sample(rep, 2, 2)
        let found = farthestPixel(rep, from: ground)
        XCTAssertGreaterThan(found.score, 0.15)
        XCTAssertGreaterThanOrEqual(contrast(found.pixel, ground), 4.5)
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

enum GlassWarmup {
    @MainActor private static var window: NSWindow?

    @MainActor static func prepare() {
        if window != nil { return }
        let window = NSWindow(contentViewController: NSHostingController(rootView: Color.clear.frame(width: 20, height: 20)))
        window.isReleasedWhenClosed = false
        window.setIsVisible(false)
        self.window = window
    }
}

@MainActor
func render<V: View>(_ view: V, size: CGSize) -> NSBitmapImageRep? {
    GlassWarmup.prepare()
    let box = SchemeBox()
    let root = view.frame(width: size.width, height: size.height).background(SchemeReader(box: box))
    let controller = NSHostingController(rootView: root)
    let window = NSWindow(contentViewController: controller)
    window.setContentSize(size)
    window.isReleasedWhenClosed = false
    window.isOpaque = false
    window.backgroundColor = .clear
    window.hasShadow = false
    window.setIsVisible(false)
    let host = controller.view
    host.frame = NSRect(origin: .zero, size: size)
    host.layoutSubtreeIfNeeded()
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    if box.scheme == .dark {
        window.appearance = NSAppearance(named: .darkAqua)
        host.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    }
    guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else {
        window.close()
        return nil
    }
    host.cacheDisplay(in: host.bounds, to: rep)
    window.close()
    return downsampled(rep, size: size)
}

func downsampled(_ rep: NSBitmapImageRep, size: CGSize) -> NSBitmapImageRep {
    let wide = Int(size.width.rounded())
    let high = Int(size.height.rounded())
    guard wide > 0, high > 0, rep.pixelsWide > wide || rep.pixelsHigh > high else { return rep }
    let sx = max(rep.pixelsWide / wide, 1)
    let sy = max(rep.pixelsHigh / high, 1)
    guard let one = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: wide,
        pixelsHigh: high,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else { return rep }
    for y in 0..<high {
        for x in 0..<wide {
            var red = 0.0
            var green = 0.0
            var blue = 0.0
            var alpha = 0.0
            var count = 0.0
            for py in 0..<sy {
                for px in 0..<sx {
                    let pixel = sample(rep, x * sx + px, y * sy + py)
                    red += Double(pixel.0)
                    green += Double(pixel.1)
                    blue += Double(pixel.2)
                    alpha += Double(pixel.3)
                    count += 1
                }
            }
            let scale = max(count, 1)
            one.setColor(
                NSColor(srgbRed: red / scale, green: green / scale, blue: blue / scale, alpha: alpha / scale),
                atX: x,
                y: y
            )
        }
    }
    return one
}

func regionMean(_ rep: NSBitmapImageRep, _ rect: NSRect, points: CGSize) -> (CGFloat, CGFloat, CGFloat, CGFloat) {
    let scaleX = CGFloat(rep.pixelsWide) / max(points.width, 1)
    let scaleY = CGFloat(rep.pixelsHigh) / max(points.height, 1)
    let scaled = NSRect(
        x: rect.minX * scaleX,
        y: rect.minY * scaleY,
        width: max(rect.width * scaleX, 1),
        height: max(rect.height * scaleY, 1)
    )
    var red: CGFloat = 0
    var green: CGFloat = 0
    var blue: CGFloat = 0
    var alpha: CGFloat = 0
    var count = 0
    let maxX = min(Int(scaled.maxX), rep.pixelsWide)
    let maxY = min(Int(scaled.maxY), rep.pixelsHigh)
    let step = max(1, Int(max(scaleX, scaleY)))
    var y = max(Int(scaled.minY), 0)
    while y < maxY {
        var x = max(Int(scaled.minX), 0)
        while x < maxX {
            let pixel = sample(rep, x, y)
            red += pixel.0
            green += pixel.1
            blue += pixel.2
            alpha += pixel.3
            count += 1
            x += step
        }
        y += step
    }
    let scale = CGFloat(max(count, 1))
    return (red / scale, green / scale, blue / scale, alpha / scale)
}

func farthestPixel(_ rep: NSBitmapImageRep, from ground: (CGFloat, CGFloat, CGFloat, CGFloat)) -> (pixel: (CGFloat, CGFloat, CGFloat, CGFloat), score: Double) {
    var best = ground
    var score = 0.0
    let step = max(1, rep.pixelsWide / 80)
    var y = step
    while y < rep.pixelsHigh - step {
        var x = step
        while x < rep.pixelsWide - step {
            let pixel = sample(rep, x, y)
            let delta = abs(pixel.0 - ground.0) + abs(pixel.1 - ground.1) + abs(pixel.2 - ground.2)
            if delta > score {
                score = delta
                best = pixel
            }
            x += step
        }
        y += step
    }
    return (best, score)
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

func statusBarIconMidAlphaShare(_ image: NSImage, scale: CGFloat, appearance: NSAppearance?) -> Double {
    let points = max(image.size.width, image.size.height)
    let pixels = Int((points * scale).rounded())
    guard let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: pixels,
        pixelsHigh: pixels,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else {
        return 1
    }
    rep.size = NSSize(width: points, height: points)
    NSGraphicsContext.saveGraphicsState()
    let draw = {
        NSColor.clear.set()
        NSRect(x: 0, y: 0, width: points, height: points).fill()
        image.draw(
            in: NSRect(x: 0, y: 0, width: points, height: points),
            from: .zero,
            operation: .sourceOver,
            fraction: 1
        )
    }
    guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
        NSGraphicsContext.restoreGraphicsState()
        return 1
    }
    NSGraphicsContext.current = context
    if let appearance {
        appearance.performAsCurrentDrawingAppearance(draw)
    } else {
        draw()
    }
    NSGraphicsContext.restoreGraphicsState()
    var mid = 0
    var ink = 0
    for y in 0..<pixels {
        for x in 0..<pixels {
            let pixel = sample(rep, x, y)
            if pixel.3 < 0.05 {
                continue
            }
            ink += 1
            if pixel.3 > 0.15 && pixel.3 < 0.85 {
                mid += 1
            }
        }
    }
    guard ink > 0 else {
        return 1
    }
    return Double(mid) / Double(ink)
}
