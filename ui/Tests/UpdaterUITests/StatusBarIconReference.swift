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
                            let v = (Double(py) + (Double(sy) + 0.5) / 4.0) / Double(pixelHigh)
                            cov += legacySealMarkCoverage(u: u, v: v, step: step)
                        }
                    }
                    cov /= 16
                    guard cov > 0 else { continue }
                    let cellW = rect.width / CGFloat(pixelWide)
                    let cellH = rect.height / CGFloat(pixelHigh)
                    let pixel = CGRect(
                        x: rect.minX + CGFloat(px) * cellW,
                        y: rect.maxY - CGFloat(py + 1) * cellH,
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

    /// 0.26.1 menu bar regression: a 22×22px raster mask scaled to 22×22pt (no 18pt cap).
    static func regression261ComparisonImage() -> NSImage {
        let side: CGFloat = 22
        let pixels = legacyPixelSize
        let mask = legacyRasterMask(pixels: pixels)
        let image = NSImage(size: NSSize(width: side, height: side), flipped: false) { rect in
            guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
            let cellW = rect.width / CGFloat(pixels)
            let cellH = rect.height / CGFloat(pixels)
            for py in 0..<pixels {
                for px in 0..<pixels where mask[py * pixels + px] {
                    let pixel = CGRect(
                        x: rect.minX + CGFloat(px) * cellW,
                        y: rect.maxY - CGFloat(py + 1) * cellH,
                        width: cellW,
                        height: cellH
                    )
                    ctx.setFillColor(CGColor(srgbRed: 1, green: 1, blue: 1, alpha: 1))
                    ctx.fill(pixel)
                }
            }
            return true
        }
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

    private static func templateSourceRect(for image: NSImage) -> NSRect {
        if let bitmap = image.representations.compactMap({ $0 as? NSBitmapImageRep }).first,
           image.representations.count == 1,
           abs(image.size.width - CGFloat(bitmap.pixelsWide)) < 0.5,
           abs(image.size.height - CGFloat(bitmap.pixelsHigh)) < 0.5 {
            return NSRect(x: 0, y: 0, width: bitmap.pixelsWide, height: bitmap.pixelsHigh)
        }
        return NSRect(origin: .zero, size: image.size)
    }

    private static func isPixelMatchedLegacyBitmap(_ image: NSImage) -> Bool {
        guard let bitmap = image.representations.compactMap({ $0 as? NSBitmapImageRep }).first,
              image.representations.count == 1 else {
            return false
        }
        return abs(image.size.width - CGFloat(bitmap.pixelsWide)) < 0.5
            && abs(image.size.height - CGFloat(bitmap.pixelsHigh)) < 0.5
    }

    static func drawTemplate(_ image: NSImage, in rect: NSRect, tint: NSColor) {
        let from = templateSourceRect(for: image)
        if isPixelMatchedLegacyBitmap(image) {
            drawPixelMatchedBitmapTemplate(image, from: from, in: rect, tint: tint)
            return
        }
        let mask = NSImage(size: rect.size, flipped: false) { bounds in
            image.draw(in: bounds, from: from, operation: .sourceOver, fraction: 1)
            tint.set()
            bounds.fill(using: .sourceAtop)
            return true
        }
        mask.draw(in: rect, from: NSRect(origin: .zero, size: rect.size), operation: .sourceOver, fraction: 1)
    }

    private static func drawPixelMatchedBitmapTemplate(
        _ image: NSImage,
        from: NSRect,
        in rect: NSRect,
        tint: NSColor
    ) {
        guard let bitmap = image.representations.compactMap({ $0 as? NSBitmapImageRep }).first,
              let stripContext = NSGraphicsContext.current?.cgContext else {
            return
        }
        let transform = stripContext.userSpaceToDeviceSpaceTransform
        let pixelW = max(1, Int(ceil(abs(rect.width * transform.a))))
        let pixelH = max(1, Int(ceil(abs(rect.height * transform.d))))
        guard let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: pixelW,
            pixelsHigh: pixelH,
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        ) else {
            return
        }
        rep.size = rect.size
        let tintBlock = {
            NSColor.clear.set()
            NSRect(x: 0, y: 0, width: rect.width, height: rect.height).fill()
            image.draw(in: NSRect(x: 0, y: 0, width: rect.width, height: rect.height), from: from, operation: .sourceOver, fraction: 1)
            tint.set()
            NSRect(x: 0, y: 0, width: rect.width, height: rect.height).fill(using: .sourceAtop)
        }
        NSGraphicsContext.saveGraphicsState()
        guard let maskContext = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return
        }
        NSGraphicsContext.current = maskContext
        tintBlock()
        NSGraphicsContext.restoreGraphicsState()
        let stamped = NSImage(size: rect.size)
        stamped.addRepresentation(rep)
        NSGraphicsContext.saveGraphicsState()
        let output = NSGraphicsContext(cgContext: stripContext, flipped: false)
        NSGraphicsContext.current = output
        stamped.draw(in: rect)
        NSGraphicsContext.restoreGraphicsState()
    }

    static let stripBarHeightPt: CGFloat = 24
    static let stripGapPt: CGFloat = 8

    struct StripEntry {
        let image: NSImage
        let width: CGFloat
        let height: CGFloat
    }

    static func stripEntries() -> [StripEntry] {
        let wifi = systemMenuBarSymbol("wifi")
        let battery = systemMenuBarSymbol("battery.100")
        let search = systemMenuBarSymbol("magnifyingglass")
        return [
            StripEntry(image: regression261ComparisonImage(), width: 22, height: 22),
            StripEntry(image: StatusBarIcon.image(), width: StatusBarIcon.height, height: StatusBarIcon.height),
            StripEntry(image: wifi, width: wifi.size.width, height: wifi.size.height),
            StripEntry(image: battery, width: battery.size.width, height: battery.size.height),
            StripEntry(image: search, width: search.size.width, height: search.size.height),
        ]
    }

    static func stripLayoutPoints() -> (width: CGFloat, height: CGFloat, frames: [NSRect]) {
        var frames: [NSRect] = []
        var cursorPt = stripGapPt
        for entry in stripEntries() {
            let originY = (stripBarHeightPt - entry.height) / 2
            let frame = NSRect(x: cursorPt, y: originY, width: entry.width, height: entry.height)
            frames.append(frame)
            cursorPt += entry.width + stripGapPt
        }
        return (cursorPt, stripBarHeightPt, frames)
    }

    private static func isStripInk(
        _ pixel: (CGFloat, CGFloat, CGFloat, CGFloat),
        dark: Bool,
        threshold: CGFloat = 0.35
    ) -> Bool {
        guard pixel.3 > threshold else { return false }
        let lum = pixel.0 * 0.2126 + pixel.1 * 0.7152 + pixel.2 * 0.0722
        let barLum = dark ? 0.16 : 0.93
        return abs(lum - barLum) > 0.25
    }

    static func iconInkBoundingBoxes(
        _ rep: NSBitmapImageRep,
        frames: [NSRect],
        scale: CGFloat,
        dark: Bool = false
    ) -> [CGRect] {
        frames.map { frame in
            let minX = max(0, Int(floor(frame.minX * scale)))
            let maxX = min(rep.pixelsWide - 1, Int(ceil((frame.maxX) * scale)) - 1)
            let minY = max(0, Int(floor(frame.minY * scale)))
            let maxY = min(rep.pixelsHigh - 1, Int(ceil(frame.maxY * scale)) - 1)
            var inkMinX = maxX + 1
            var inkMinY = maxY + 1
            var inkMaxX = minX - 1
            var inkMaxY = minY - 1
            var found = false
            for y in minY...maxY {
                for x in minX...maxX {
                    let pixel = sample(rep, x, y)
                    guard isStripInk(pixel, dark: dark) else { continue }
                    found = true
                    inkMinX = min(inkMinX, x)
                    inkMinY = min(inkMinY, y)
                    inkMaxX = max(inkMaxX, x)
                    inkMaxY = max(inkMaxY, y)
                }
            }
            guard found else { return .null }
            return CGRect(x: inkMinX, y: inkMinY, width: inkMaxX - inkMinX + 1, height: inkMaxY - inkMinY + 1)
        }
    }

    static func renderMenuBarStrip(scale: CGFloat, dark: Bool) -> NSBitmapImageRep? {
        let layout = stripLayoutPoints()
        let widthPx = Int(ceil(layout.width * scale))
        let heightPx = Int(ceil(layout.height * scale))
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
        rep.size = NSSize(width: layout.width, height: layout.height)
        let appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let barFill: NSColor = dark ? NSColor(white: 0.16, alpha: 1) : NSColor(white: 0.93, alpha: 1)
        let ink: NSColor = dark ? .white : .black
        let entries = stripEntries()
        let draw = {
            barFill.setFill()
            NSRect(x: 0, y: 0, width: layout.width, height: layout.height).fill()
            for index in entries.indices {
                drawTemplate(entries[index].image, in: layout.frames[index], tint: ink)
            }
        }
        NSGraphicsContext.saveGraphicsState()
        guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return nil
        }
        NSGraphicsContext.current = context
        appearance?.performAsCurrentDrawingAppearance(draw)
        NSGraphicsContext.restoreGraphicsState()
        return rep
    }

    static func inkBoundingBox(_ rep: NSBitmapImageRep, dark: Bool = false, threshold: CGFloat = 0.35) -> CGRect? {
        var minX = rep.pixelsWide
        var minY = rep.pixelsHigh
        var maxX = 0
        var maxY = 0
        var found = false
        for y in 0..<rep.pixelsHigh {
            for x in 0..<rep.pixelsWide {
                let pixel = sample(rep, x, y)
                guard isStripInk(pixel, dark: dark, threshold: threshold) else { continue }
                found = true
                minX = min(minX, x)
                minY = min(minY, y)
                maxX = max(maxX, x)
                maxY = max(maxY, y)
            }
        }
        guard found else { return nil }
        return CGRect(x: minX, y: minY, width: maxX - minX + 1, height: maxY - minY + 1)
    }

    static func countSeparatedIconBlobs(
        _ rep: NSBitmapImageRep,
        minColumnGap: Int,
        dark: Bool = false,
        threshold: CGFloat = 0.35
    ) -> Int {
        let wide = rep.pixelsWide
        let high = rep.pixelsHigh
        var inkColumn = [Bool](repeating: false, count: wide)
        for x in 0..<wide {
            for y in 0..<high {
                let pixel = sample(rep, x, y)
                guard isStripInk(pixel, dark: dark, threshold: threshold) else { continue }
                inkColumn[x] = true
                break
            }
        }
        var blobs = 0
        var gap = 0
        var inBlob = false
        for hasInk in inkColumn {
            if hasInk {
                gap = 0
                if !inBlob {
                    blobs += 1
                    inBlob = true
                }
            } else if inBlob {
                gap += 1
                if gap >= minColumnGap {
                    inBlob = false
                    gap = 0
                }
            }
        }
        return blobs
    }

    static func knockoutLowestRowFromTop(_ image: NSImage, pixels: Int, threshold: CGFloat = 0.35) -> Int? {
        guard let rep = rasterize(image, pixels: pixels, appearance: nil),
              let ink = inkBoundingBox(rep, threshold: threshold) else {
            return nil
        }
        let high = rep.pixelsHigh
        var lowestFromTop = -1
        for y in 0..<high {
            for x in Int(ink.minX)..<Int(ink.maxX) + 1 {
                let pixel = sample(rep, x, y)
                guard pixel.3 < 0.15 else { continue }
                guard neighborInk(rep, x: x, y: y, threshold: threshold) else { continue }
                let fromTop = high - 1 - y
                lowestFromTop = max(lowestFromTop, fromTop)
            }
        }
        guard lowestFromTop >= 0 else { return nil }
        return lowestFromTop
    }

    private static func neighborInk(_ rep: NSBitmapImageRep, x: Int, y: Int, threshold: CGFloat) -> Bool {
        for dy in -2...2 {
            for dx in -2...2 where dx != 0 || dy != 0 {
                let pixel = sample(rep, x + dx, y + dy)
                let lum = pixel.0 * 0.2126 + pixel.1 * 0.7152 + pixel.2 * 0.0722
                if pixel.3 > threshold && lum < 0.85 {
                    return true
                }
            }
        }
        return false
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