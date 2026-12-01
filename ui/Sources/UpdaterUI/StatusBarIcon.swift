import AppKit

enum StatusBarIcon {
    static let height: CGFloat = 18
    private static let backingScale: CGFloat = 2
    private static let unitCenter = 0.5
    private static let unitBaseR = 0.40
    private static let unitAmp = 0.05
    private static let scallops = 12

    static func image() -> NSImage {
        let points = height
        let pixels = Int((points * backingScale).rounded())
        guard let rep = coverageBitmap(pixels: pixels, pointSize: points) else {
            return NSImage()
        }
        let image = NSImage(size: NSSize(width: points, height: points))
        image.addRepresentation(rep)
        image.isTemplate = true
        return image
    }

    static func coverageMask(pixels: Int) -> [Bool] {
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

    private static func coverageBitmap(pixels: Int, pointSize: CGFloat) -> NSBitmapImageRep? {
        let step = 1.0 / (4.0 * Double(pixels))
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
        rep.size = NSSize(width: pointSize, height: pointSize)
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
                if cov > 0 {
                    rep.setColor(
                        NSColor(srgbRed: 0, green: 0, blue: 0, alpha: cov),
                        atX: px,
                        y: py
                    )
                }
            }
        }
        return rep
    }

    private static func sealMarkCoverage(u: Double, v: Double, step: Double) -> Double {
        let dx = u - unitCenter
        let dy = v - unitCenter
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
}