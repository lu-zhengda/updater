import AppKit

enum StatusBarIcon {
    static let height: CGFloat = 18
    private static let symbolPointSize: CGFloat = 15.5
    private static let symbolName = "checkmark.seal.fill"

    static func image() -> NSImage {
        let config = NSImage.SymbolConfiguration(pointSize: symbolPointSize, weight: .medium)
        guard let base = NSImage(systemSymbolName: symbolName, accessibilityDescription: "Updater"),
              let symbol = base.withSymbolConfiguration(config) else {
            return sealVectorImage()
        }
        symbol.isTemplate = true
        if symbol.size.height > height {
            return sealVectorImage()
        }
        return symbol
    }

    static func referenceSymbolImage() -> NSImage {
        let config = NSImage.SymbolConfiguration(pointSize: symbolPointSize, weight: .medium)
        guard let base = NSImage(systemSymbolName: symbolName, accessibilityDescription: nil),
              let symbol = base.withSymbolConfiguration(config) else {
            return sealVectorImage()
        }
        symbol.isTemplate = true
        return symbol
    }

    private static func sealVectorImage() -> NSImage {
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

    private static func sealPath(in rect: NSRect) -> NSBezierPath {
        let points = 12
        let cx = rect.midX
        let cy = rect.midY
        let scale = min(rect.width, rect.height)
        let baseR = scale * 0.40
        let amp = scale * 0.05
        let seal = NSBezierPath()
        for index in 0..<(points * 6) {
            let t = Double(index) / Double(points * 6) * 2 * Double.pi
            let r = baseR + amp * cos(Double(points) * t)
            let x = cx + r * cos(t)
            let y = cy + r * sin(t)
            if index == 0 {
                seal.move(to: NSPoint(x: x, y: y))
            } else {
                seal.line(to: NSPoint(x: x, y: y))
            }
        }
        seal.close()
        let half = scale * 0.065
        let check = capsulePath(
            from: NSPoint(x: cx - scale * 0.15, y: cy - scale * 0.03),
            to: NSPoint(x: cx - scale * 0.04, y: cy + scale * 0.08),
            halfWidth: half
        )
        check.append(capsulePath(
            from: NSPoint(x: cx - scale * 0.04, y: cy + scale * 0.08),
            to: NSPoint(x: cx + scale * 0.17, y: cy - scale * 0.16),
            halfWidth: half
        ))
        seal.append(check)
        seal.windingRule = .evenOdd
        return seal
    }

    private static func capsulePath(from start: NSPoint, to end: NSPoint, halfWidth: CGFloat) -> NSBezierPath {
        let dx = end.x - start.x
        let dy = end.y - start.y
        let length = hypot(dx, dy)
        guard length > 0 else { return NSBezierPath() }
        let ux = dx / length
        let uy = dy / length
        let px = -uy * halfWidth
        let py = ux * halfWidth
        let path = NSBezierPath()
        path.move(to: NSPoint(x: start.x + px, y: start.y + py))
        path.line(to: NSPoint(x: end.x + px, y: end.y + py))
        path.line(to: NSPoint(x: end.x - px, y: end.y - py))
        path.line(to: NSPoint(x: start.x - px, y: start.y - py))
        path.close()
        return path
    }
}