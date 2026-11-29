import AppKit
import SwiftUI

enum Metrics {
    static let hover = 0.08
    static let pressed = 0.12
    static let cardFill = 0.05
    static let panelRadius: CGFloat = 26
    static let cardRadius: CGFloat = 14
    static let plateRadius: CGFloat = 10
    static let panelWidth: CGFloat = 340
    static let valueOpacity = 0.85
    static let labelGap: CGFloat = 6
}

func valueOpacity(_ scheme: ColorScheme) -> Double {
    scheme == .dark ? 1 : Metrics.valueOpacity
}

func panelGlass(scheme: ColorScheme, listsExpanded: Bool) -> Glass {
    if scheme == .dark, listsExpanded {
        return .regular.tint(Color.black.opacity(0.2))
    }
    return .regular
}

func singleLine(_ text: String) -> String {
    text.replacingOccurrences(of: "-", with: "\u{2011}")
}

struct HoverPlate: View {
    var pressed: Bool
    var body: some View {
        RoundedRectangle(cornerRadius: Metrics.plateRadius, style: .continuous)
            .fill(Color.primary.opacity(pressed ? Metrics.pressed : Metrics.hover))
    }
}

struct FlatCard<Content: View>: View {
    @ViewBuilder var content: Content
    var body: some View {
        VStack(spacing: 0) { content }
            .padding(4)
            .background {
                RoundedRectangle(cornerRadius: Metrics.cardRadius, style: .continuous)
                    .fill(Color.primary.opacity(Metrics.cardFill))
            }
    }
}

enum Solid {
    static func color(_ ns: NSColor, _ scheme: ColorScheme) -> Color {
        var out = Color.blue
        let appearance = NSAppearance(named: scheme == .dark ? .darkAqua : .aqua)
        appearance?.performAsCurrentDrawingAppearance {
            let resolved = ns.usingColorSpace(.sRGB) ?? .systemBlue
            out = Color(
                .sRGB,
                red: Double(resolved.redComponent),
                green: Double(resolved.greenComponent),
                blue: Double(resolved.blueComponent),
                opacity: Double(resolved.alphaComponent)
            )
        }
        return out
    }

    static func accent(_ scheme: ColorScheme) -> Color { color(.controlAccentColor, scheme) }
    static func green(_ scheme: ColorScheme) -> Color { color(.systemGreen, scheme) }
}

struct ActionPresenceKey: PreferenceKey {
    static var defaultValue: Set<String> = []
    static func reduce(value: inout Set<String>, nextValue: () -> Set<String>) {
        value.formUnion(nextValue())
    }
}

struct SectionPresenceKey: PreferenceKey {
    static var defaultValue: Set<String> = []
    static func reduce(value: inout Set<String>, nextValue: () -> Set<String>) {
        value.formUnion(nextValue())
    }
}

struct PanelFrameKey: PreferenceKey {
    static var defaultValue: [String: Anchor<CGRect>] = [:]
    static func reduce(value: inout [String: Anchor<CGRect>], nextValue: () -> [String: Anchor<CGRect>]) {
        value.merge(nextValue(), uniquingKeysWith: { $1 })
    }
}
