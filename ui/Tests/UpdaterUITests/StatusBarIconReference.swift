import AppKit
import Foundation
@testable import UpdaterUI

enum StatusBarIconReference {
    private static let legacyPixelSize = 22
    private static let unitCenter = 0.5
    private static let unitBaseR = 0.40
    private static let unitAmp = 0.05
    private static let scallops = 12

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
                        cov += sealMarkCoverage(u: u, v: v, step: step)
                    }
                }
                cov /= 16
                mask[py * pixels + px] = cov > 0.5
            }
        }
        return mask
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
        guard let rep = rasterize(image, pixels: pixels, appearance: appearance) else {
            return []
        }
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

    private static func sealMarkCoverage(u: Double, v: Double, step: Double) -> Double {
        let cx = unitCenter
        let cy = unitCenter
        let dx = u - cx
        let dy = v - cy
        let dist = hypot(dx, dy)
        let theta = atan2(dy, dx)
        let sealR = unitBaseR + unitAmp * cos(Double(scallops) * theta)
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
        let points = max(image.size.width, image.size.height)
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
        rep.size = NSSize(width: points, height: points)
        let draw = {
            NSColor.clear.set()
            NSRect(x: 0, y: 0, width: points, height: points).fill()
            image.draw(in: NSRect(x: 0, y: 0, width: points, height: points), from: .zero, operation: .sourceOver, fraction: 1)
        }
        NSGraphicsContext.saveGraphicsState()
        guard let context = NSGraphicsContext(bitmapImageRep: rep) else {
            NSGraphicsContext.restoreGraphicsState()
            return nil
        }
        NSGraphicsContext.current = context
        if let appearance {
            appearance.performAsCurrentDrawingAppearance(draw)
        } else {
            draw()
        }
        NSGraphicsContext.restoreGraphicsState()
        return rep
    }

    static func renderMenuBarStrip(scale: CGFloat, dark: Bool) -> NSBitmapImageRep? {
        let barHeight: CGFloat = 22 * scale
        let gap: CGFloat = 6 * scale
        let icons: [NSImage] = [
            regression261Image(),
            StatusBarIcon.image(),
            systemMenuBarSymbol("wifi"),
            systemMenuBarSymbol("battery.100"),
            systemMenuBarSymbol("magnifyingglass"),
        ]
        var x = gap
        for icon in icons {
            x += max(icon.size.width, icon.size.height) + gap
        }
        let width = Int(ceil(x))
        let height = Int(ceil(barHeight))
        guard let rep = NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: width,
            pixelsHigh: height,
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
        rep.size = NSSize(width: width, height: height)
        let appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let fill: NSColor = dark ? NSColor(white: 0.16, alpha: 1) : NSColor(white: 0.93, alpha: 1)
        let draw = {
            fill.setFill()
            NSRect(x: 0, y: 0, width: width, height: height).fill()
            var cursor = gap
            for icon in icons {
                let side = max(icon.size.width, icon.size.height)
                let originY = (CGFloat(height) - side) / 2
                icon.draw(
                    in: NSRect(x: cursor, y: originY, width: icon.size.width, height: icon.size.height),
                    from: .zero,
                    operation: .sourceOver,
                    fraction: 1
                )
                cursor += side + gap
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

    static func writePNG(_ rep: NSBitmapImageRep, name: String) {
        guard let dir = ProcessInfo.processInfo.environment["STATUS_BAR_PREVIEW_DIR"], !dir.isEmpty else {
            return
        }
        let root = URL(fileURLWithPath: dir, isDirectory: true)
        try? FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        let url = root.appendingPathComponent("\(name).png")
        guard let data = rep.representation(using: .png, properties: [:]) else {
            return
        }
        try? data.write(to: url)
    }
}