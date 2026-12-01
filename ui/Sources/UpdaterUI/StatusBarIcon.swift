import AppKit

enum StatusBarIcon {
    static let height: CGFloat = 18
    private static let scallops = 12
    private static let unitCenter: CGFloat = 0.5
    private static let unitBaseR: CGFloat = 0.40
    private static let unitAmp: CGFloat = 0.05
    private static let checkHalfW: CGFloat = 0.065
    private static let checkLegA = (x1: CGFloat(0.35), y1: CGFloat(0.52), x2: CGFloat(0.46), y2: CGFloat(0.63))
    private static let checkLegB = (x1: CGFloat(0.46), y1: CGFloat(0.63), x2: CGFloat(0.67), y2: CGFloat(0.39))

    static func image() -> NSImage {
        let side = height
        let image = NSImage(size: NSSize(width: side, height: side), flipped: false) { rect in
            let path = sealPath(in: rect)
            NSColor.black.setFill()
            path.fill()
            return true
        }
        image.isTemplate = true
        return image
    }

    static func sealPath(in rect: NSRect) -> NSBezierPath {
        let seal = NSBezierPath()
        let samples = scallops * 24
        for index in 0..<samples {
            let theta = CGFloat(index) / CGFloat(samples) * 2 * .pi
            let radius = unitBaseR + unitAmp * cos(CGFloat(scallops) * theta)
            let u = unitCenter + radius * cos(theta)
            let v = unitCenter + radius * sin(theta)
            let point = mapUnit(u, v, in: rect)
            if index == 0 {
                seal.move(to: point)
            } else {
                seal.line(to: point)
            }
        }
        seal.close()
        let check = NSBezierPath()
        check.append(capsulePath(checkLegA, in: rect))
        check.append(capsulePath(checkLegB, in: rect))
        seal.append(check)
        seal.windingRule = .evenOdd
        return seal
    }

    private static func mapUnit(_ u: CGFloat, _ v: CGFloat, in rect: NSRect) -> NSPoint {
        NSPoint(x: rect.minX + u * rect.width, y: rect.minY + v * rect.height)
    }

    private static func capsulePath(_ leg: (x1: CGFloat, y1: CGFloat, x2: CGFloat, y2: CGFloat), in rect: NSRect) -> NSBezierPath {
        let start = mapUnit(leg.x1, leg.y1, in: rect)
        let end = mapUnit(leg.x2, leg.y2, in: rect)
        let half = checkHalfW * min(rect.width, rect.height)
        let dx = end.x - start.x
        let dy = end.y - start.y
        let length = hypot(dx, dy)
        guard length > 0 else { return NSBezierPath() }
        let ux = dx / length
        let uy = dy / length
        let px = -uy * half
        let py = ux * half
        let path = NSBezierPath()
        path.move(to: NSPoint(x: start.x + px, y: start.y + py))
        path.line(to: NSPoint(x: end.x + px, y: end.y + py))
        path.line(to: NSPoint(x: end.x - px, y: end.y - py))
        path.line(to: NSPoint(x: start.x - px, y: start.y - py))
        path.close()
        return path
    }
}