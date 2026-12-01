import AppKit
import Foundation
@testable import UpdaterUI

enum StatusBarIconReference {
    private static let legacyPixelSize = 22

    static func legacyRasterMask(pixels: Int) -> [Bool] {
        let step = 1.0 / (4.0 * Double(pixels))
        var mask = [Bool](repeating: false, count: pixels * pixels)
        for py in 0..<pixels {
            for px in 0..<pixels {
                var cov = 0.0
                for sy in 0..<4 {
                    for sx in 0..<4 {
                        let u = (Double(px) + (Double(sx) + 0.5) / 4.0) / Double(pixels)
                        let v = (Double(py) + (Double(sy) + 0.5) / 4.0) / Double(pixels)
                        cov += legacySealMarkCoverage(u: u, v: v, step: step)
                    }
                }
                cov /= 16
                mask[py * pixels + px] = cov > 0.5
            }
        }
        return mask
    }

    static func legacyCoverageImage(points: CGFloat) -> NSImage {
        NSImage(size: NSSize(width: points, height: points), flipped: false) { rect in
            guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
            let transform = ctx.userSpaceToDeviceSpaceTransform
            let pixelWide = max(1, Int(abs(rect.width * transform.a)))
            let pixelHigh = max(1, Int(abs(rect.height * transform.d)))
            let samples = max(pixelWide, pixelHigh)
            let step = 1.0 / (4.0 * Double(samples))
            ctx.saveGState()
            ctx.clip(to: rect)
            for py in 0..<pixelHigh {
                for px in 0..<pixelWide {
                    var cov = 0.0
                    for sy in 0..<4 {
                        for sx in 0..<4 {
                            let u = (Double(px) + (Double(sx) + 0.5) / 4.0) / Double(pixelWide)
                            let row = pixelHigh - 1 - py
                            let v = (Double(row) + (Double(sy) + 0.5) / 4.0) / Double(pixelHigh)
                            cov += legacySealMarkCoverage(u: u, v: v, step: step)
                        }
                    }
                    cov /= 16
                    guard cov > 0 else { continue }
                    let cellW = rect.width / CGFloat(pixelWide)
                    let cellH = rect.height / CGFloat(pixelHigh)
                    let pixel = CGRect(
                        x: rect.minX + CGFloat(px) * cellW,
                        y: rect.minY + CGFloat(py) * cellH,
                        width: cellW,
                        height: cellH
                    )
                    ctx.setFillColor(CGColor(srgbRed: 0, green: 0, blue: 0, alpha: cov))
                    ctx.fill(pixel)
                }
            }
            ctx.restoreGState()
            return true
        }
    }

    static func legacyMenuBarImage() -> NSImage {
        let pixels = legacyPixelSize
        let mask = legacyRasterMask(pixels: pixels)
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
            return NSImage()
        }
        rep.size = NSSize(width: pixels, height: pixels)
        for py in 0..<pixels {
            for px in 0..<pixels where mask[py * pixels + px] {
                rep.setColor(NSColor.black, atX: px, y: py)
            }
        }
        let image = NSImage(size: NSSize(width: pixels, height: pixels))
        image.addRepresentation(rep)
        image.isTemplate = true
        return image
    }

    static func regression261Image() -> NSImage {
        let image = legacyMenuBarImage()
        image.size = NSSize(width: 22, height: 22)
        image.isTemplate = true
        return image
    }

    static func upscaleMask(_ mask: [Bool], from: Int, to: Int) -> [Bool] {
        var out = [Bool](repeating: false, count: to * to)
        for y in 0..<to {
            for x in 0..<to {
                let sx = x * from / to
                let sy = y * from / to
                out[y * to + x] = mask[sy * from + sx]
            }
        }
        return out
    }

    static func maskFromImage(_ image: NSImage, pixels: Int, appearance: NSAppearance?) -> [Bool] {
        let side = max(image.size.width, image.size.height)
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
            return []
        }
        rep.size = NSSize(width: side, height: side)
        let draw = {
            NSColor.clear.set()
            NSRect(x: 0, y: 0, width: side, height: side).fill()
            drawTemplate(image, in: NSRect(x: 0, y: 0, width: side, height: side), tint: .black)
        }
        NSGraphicsContext.saveGraphicsState()
        guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return []
        }
        NSGraphicsContext.current = context
        if let appearance {
            appearance.performAsCurrentDrawingAppearance(draw)
        } else {
            draw()
        }
        NSGraphicsContext.restoreGraphicsState()
        var mask = [Bool](repeating: false, count: pixels * pixels)
        for y in 0..<pixels {
            for x in 0..<pixels {
                let pixel = sample(rep, x, y)
                mask[y * pixels + x] = pixel.3 > 0.5
            }
        }
        return mask
    }

    static func intersectionOverUnion(_ a: [Bool], _ b: [Bool]) -> Double {
        guard a.count == b.count, !a.isEmpty else { return 0 }
        var hit = 0
        var union = 0
        for index in a.indices {
            if a[index] {
                hit += b[index] ? 1 : 0
            }
            if a[index] || b[index] {
                union += 1
            }
        }
        guard union > 0 else { return 0 }
        return Double(hit) / Double(union)
    }

    private static func legacySealMarkCoverage(u: Double, v: Double, step: Double) -> Double {
        let cx = 0.5
        let cy = 0.5
        let dx = u - cx
        let dy = v - cy
        let dist = hypot(dx, dy)
        let theta = atan2(dy, dx)
        let sealR = 0.40 + 0.05 * cos(12 * theta)
        let seal = aa(sealR - dist, step: step)
        if seal <= 0 {
            return 0
        }
        let check = max(
            aa(capsuleCoverage(u: u, v: v, x1: 0.35, y1: 0.52, x2: 0.46, y2: 0.63, halfW: 0.065), step: step),
            aa(capsuleCoverage(u: u, v: v, x1: 0.46, y1: 0.63, x2: 0.67, y2: 0.39, halfW: 0.065), step: step)
        )
        return seal * (1 - check)
    }

    private static func aa(_ distance: Double, step: Double) -> Double {
        max(0, min(1, distance / step + 0.5))
    }

    private static func capsuleCoverage(u: Double, v: Double, x1: Double, y1: Double, x2: Double, y2: Double, halfW: Double) -> Double {
        let ddx = x2 - x1
        let ddy = y2 - y1
        let l2 = ddx * ddx + ddy * ddy
        let t = max(0, min(1, ((u - x1) * ddx + (v - y1) * ddy) / l2))
        return halfW - hypot(u - (x1 + t * ddx), v - (y1 + t * ddy))
    }

    static func systemMenuBarSymbol(_ name: String) -> NSImage {
        let config = NSImage.SymbolConfiguration(pointSize: 14, weight: .regular)
        guard let base = NSImage(systemSymbolName: name, accessibilityDescription: nil),
              let symbol = base.withSymbolConfiguration(config) else {
            return NSImage()
        }
        symbol.isTemplate = true
        return symbol
    }

    static func rasterize(_ image: NSImage, pixels: Int, appearance: NSAppearance?) -> NSBitmapImageRep? {
        let pointsW = image.size.width
        let pointsH = image.size.height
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
            return nil
        }
        rep.size = NSSize(width: pointsW, height: pointsH)
        let draw = {
            NSColor.clear.set()
            NSRect(x: 0, y: 0, width: pointsW, height: pointsH).fill()
            image.draw(in: NSRect(x: 0, y: 0, width: pointsW, height: pointsH), from: .zero, operation: .sourceOver, fraction: 1)
        }
        NSGraphicsContext.saveGraphicsState()
        guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return nil
        }
        context.cgContext.interpolationQuality = .high
        NSGraphicsContext.current = context
        if let appearance {
            appearance.performAsCurrentDrawingAppearance(draw)
        } else {
            draw()
        }
        NSGraphicsContext.restoreGraphicsState()
        return rep
    }

    static func drawTemplate(_ image: NSImage, in rect: NSRect, tint: NSColor) {
        guard let ctx = NSGraphicsContext.current?.cgContext else { return }
        ctx.saveGState()
        let mask = NSImage(size: image.size, flipped: false) { bounds in
            image.draw(in: bounds, from: .zero, operation: .sourceOver, fraction: 1)
            tint.setFill()
            bounds.fill(using: .sourceAtop)
            return true
        }
        mask.draw(in: rect, from: .zero, operation: .sourceOver, fraction: 1)
        ctx.restoreGState()
    }

    static func renderMenuBarStrip(scale: CGFloat, dark: Bool) -> NSBitmapImageRep? {
        let barHeightPt: CGFloat = 22
        let gapPt: CGFloat = 6
        let entries: [(NSImage, CGFloat)] = [
            (regression261Image(), 22),
            (StatusBarIcon.image(), StatusBarIcon.height),
            (systemMenuBarSymbol("wifi"), 14),
            (systemMenuBarSymbol("battery.100"), 14),
            (systemMenuBarSymbol("magnifyingglass"), 14),
        ]
        var widthPt = gapPt
        for entry in entries {
            widthPt += entry.1 + gapPt
        }
        let widthPx = Int(ceil(widthPt * scale))
        let heightPx = Int(ceil(barHeightPt * scale))
        guard let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: widthPx,
            pixelsHigh: heightPx,
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        ) else {
            return nil
        }
        rep.size = NSSize(width: widthPt, height: barHeightPt)
        let appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let barFill: NSColor = dark ? NSColor(white: 0.16, alpha: 1) : NSColor(white: 0.93, alpha: 1)
        let ink: NSColor = dark ? .white : .black
        let draw = {
            barFill.setFill()
            NSRect(x: 0, y: 0, width: widthPt, height: barHeightPt).fill()
            var cursorPt = gapPt
            for entry in entries {
                let sidePt = entry.1
                let originY = (barHeightPt - sidePt) / 2
                let frame = NSRect(x: cursorPt, y: originY, width: sidePt, height: sidePt)
                drawTemplate(entry.0, in: frame, tint: ink)
                cursorPt += sidePt + gapPt
            }
        }
        NSGraphicsContext.saveGraphicsState()
        guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return nil
        }
        context.cgContext.scaleBy(x: scale, y: scale)
        NSGraphicsContext.current = context
        appearance?.performAsCurrentDrawingAppearance(draw)
        NSGraphicsContext.restoreGraphicsState()
        return rep
    }

    static func previewRoot() -> URL {
        let fallback = FileManager.default.currentDirectoryPath + "/ui/.build/menubar-previews"
        let raw = ProcessInfo.processInfo.environment["STATUS_BAR_PREVIEW_DIR"] ?? fallback
        if raw.hasPrefix("/") {
            return URL(fileURLWithPath: raw, isDirectory: true)
        }
        return URL(fileURLWithPath: FileManager.default.currentDirectoryPath, isDirectory: true)
            .appendingPathComponent(raw, isDirectory: true)
    }

    static func writePNG(_ rep: NSBitmapImageRep, name: String) {
        let root = previewRoot()
        try? FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        let url = root.appendingPathComponent("\(name).png")
        guard let data = rep.representation(using: .png, properties: [:]) else {
            return
        }
        try? data.write(to: url)
    }
}