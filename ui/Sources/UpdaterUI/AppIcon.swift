import AppKit
import SwiftUI

enum AppIconSource {
    static func image(path: String, size: CGFloat) -> NSImage {
        let source: NSImage
        if !path.isEmpty, FileManager.default.fileExists(atPath: path) {
            source = NSWorkspace.shared.icon(forFile: path)
        } else {
            source = NSImage(named: NSImage.applicationIconName) ?? NSImage()
        }
        let side = max(1, size)
        let copy = NSImage(size: NSSize(width: side, height: side))
        copy.lockFocus()
        source.draw(in: NSRect(x: 0, y: 0, width: side, height: side))
        copy.unlockFocus()
        return copy
    }

    static func systemAppPath() -> String? {
        for root in ["/System/Applications", "/System/Applications/Utilities", "/System/Library/CoreServices"] {
            guard let names = try? FileManager.default.contentsOfDirectory(atPath: root) else { continue }
            if let name = names.first(where: { $0.hasSuffix(".app") }) {
                return root + "/" + name
            }
        }
        return nil
    }
}

struct AppIcon: View {
    var path: String
    var size: CGFloat = 30
    var dimmed = false
    var body: some View {
        Image(nsImage: AppIconSource.image(path: path, size: size))
            .resizable()
            .interpolation(.high)
            .frame(width: size, height: size)
            .opacity(dimmed ? 0.45 : 1)
            .accessibilityHidden(true)
    }
}
