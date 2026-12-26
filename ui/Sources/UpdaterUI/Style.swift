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

func primaryInk(_ scheme: ColorScheme) -> Color {
    scheme == .dark ? Color.white : Color.primary
}

func secondaryInk(_ scheme: ColorScheme) -> Color {
    scheme == .dark ? Color.white : Color.primary.opacity(Metrics.valueOpacity)
}

func listCardFill(_ scheme: ColorScheme) -> Color {
    scheme == .dark ? Color.black.opacity(PanelFit.cardUnderlay) : Color.primary.opacity(Metrics.cardFill)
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

struct FixedToOffer: Layout {
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = proposal.width ?? Metrics.panelWidth
        let child = subviews.first?.sizeThatFits(ProposedViewSize(width: width, height: proposal.height))
        return CGSize(width: width, height: child?.height ?? 0)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let width = proposal.width ?? bounds.width
        subviews.first?.place(
            at: CGPoint(x: bounds.minX, y: bounds.minY),
            proposal: ProposedViewSize(width: width, height: bounds.height)
        )
    }
}

struct FlatCard<Content: View>: View {
    var anchorID: String = ""
    @Environment(\.colorScheme) private var scheme
    @Environment(\.panelDidScroll) private var panelDidScroll
    @ViewBuilder var content: Content
    @State private var contentHeight: CGFloat = 0

    var body: some View {
        FixedToOffer {
            laidOut
        }
        .transformAnchorPreference(key: PanelFrameKey.self, value: .bounds) { slots, anchor in
            if !anchorID.isEmpty {
                slots[anchorID] = anchor
            }
        }
    }

    @ViewBuilder
    private var laidOut: some View {
        let cap = PanelFit.visibleListHeight
        let height = contentHeight > 1 ? min(contentHeight, cap) : cap
        ScrollView {
            VStack(spacing: 0) { content }
                .frame(maxWidth: .infinity, alignment: .leading)
                .background {
                    GeometryReader { proxy in
                        Color.clear.preference(key: CardContentHeightKey.self, value: proxy.size.height)
                    }
                }
        }
        .scrollIndicators(.hidden)
        .scrollBounceBehavior(.basedOnSize)
        .onPreferenceChange(CardContentHeightKey.self) { next in
            if next > 1, abs(next - contentHeight) > 0.5 {
                contentHeight = next
            }
        }
        .onScrollGeometryChange(for: CGFloat.self, of: { $0.contentOffset.y }, action: { old, new in
            panelDidScroll(old, new)
        })
        .frame(idealHeight: height, maxHeight: height)
        .padding(4)
        .background {
            RoundedRectangle(cornerRadius: Metrics.cardRadius, style: .continuous)
                .fill(listCardFill(scheme))
        }
        .preference(key: ListOverflowKey.self, value: contentHeight > cap + 1)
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

    static let updateBlue = Color(.sRGB, red: 0, green: 0.38, blue: 0.80, opacity: 1)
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

private struct PanelDidScrollKey: EnvironmentKey {
    static let defaultValue: (CGFloat, CGFloat) -> Void = { _, _ in }
}

private struct PanelPressKey: EnvironmentKey {
    static let defaultValue: (String, Bool) -> Void = { _, _ in }
}

private struct PressTargetKey: EnvironmentKey {
    static let defaultValue = ""
}

extension EnvironmentValues {
    var panelDidScroll: (CGFloat, CGFloat) -> Void {
        get { self[PanelDidScrollKey.self] }
        set { self[PanelDidScrollKey.self] = newValue }
    }

    var panelPress: (String, Bool) -> Void {
        get { self[PanelPressKey.self] }
        set { self[PanelPressKey.self] = newValue }
    }

    var pressTarget: String {
        get { self[PressTargetKey.self] }
        set { self[PressTargetKey.self] = newValue }
    }
}
