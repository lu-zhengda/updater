import AppKit

enum StatusBarIcon {
    static let height: CGFloat = 18
    private static let unitCenter = 0.5
    private static let unitBaseR = 0.40
    private static let unitAmp = 0.05
    private static let scallops = 12

    static func image() -> NSImage {
        let side = height
        let image = NSImage(size: NSSize(width: side, height: side), flipped: false) { rect in
            guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
            drawSeal(in: rect, context: ctx)
            return true
        }
        image.isTemplate = true
        return image
    }

    static func drawSeal(in rect: NSRect, context: CGContext) {
        let transform = context.userSpaceToDeviceSpaceTransform
        let pixelWide = max(1, Int(abs(rect.width * transform.a)))
        let pixelHigh = max(1, Int(abs(rect.height * transform.d)))
        let samples = max(pixelWide, pixelHigh)
        let step = 1.0 / (4.0 * Double(samples))
        context.saveGState()
        context.clip(to: rect)
        for py in 0..<pixelHigh {
            for px in 0..<pixelWide {
                var cov = 0.0
                for sy in 0..<4 {
                    for sx in 0..<4 {
                        let u = (Double(px) + (Double(sx) + 0.5) / 4.0) / Double(pixelWide)
                        let row = pixelHigh - 1 - py
                        let v = (Double(row) + (Double(sy) + 0.5) / 4.0) / Double(pixelHigh)
                        cov += sealMarkCoverage(u: u, v: v, step: step)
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
                context.setFillColor(CGColor(srgbRed: 0, green: 0, blue: 0, alpha: cov))
                context.fill(pixel)
            }
        }
        context.restoreGState()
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