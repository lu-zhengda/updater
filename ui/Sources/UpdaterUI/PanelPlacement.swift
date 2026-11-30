import CoreGraphics
import SwiftUI

enum PanelFit {
    static let visibleRows = 8
    static let listRowHeight: CGFloat = 34
    static let visibleListHeight = listRowHeight * CGFloat(visibleRows)
    static let darkUnderlay = 0.72
    static let openListBoost = 0.08
    static let screenMargin: CGFloat = 8
    static let screenGap: CGFloat = 4
}

enum PanelPlacement {
    static func maxHeight(anchor: CGRect, visible: CGRect) -> CGFloat {
        let below = anchor.minY - visible.minY - PanelFit.screenGap - PanelFit.screenMargin
        let room = visible.height - PanelFit.screenMargin * 2
        return max(1, min(below, room))
    }

    static func frame(content: CGSize, anchor: CGRect, visible: CGRect) -> CGRect {
        let height = min(max(content.height, 1), maxHeight(anchor: anchor, visible: visible))
        var width = max(content.width, 1)
        if width > visible.width {
            width = visible.width
        }
        var x = anchor.midX - width / 2
        let minX = visible.minX + PanelFit.screenMargin
        let maxX = visible.maxX - PanelFit.screenMargin - width
        if maxX >= minX {
            x = min(max(x, minX), maxX)
        } else {
            x = visible.midX - width / 2
        }
        var y = anchor.minY - PanelFit.screenGap - height
        let minY = visible.minY + PanelFit.screenMargin
        if y < minY {
            y = minY
        }
        let top = visible.maxY - PanelFit.screenMargin - height
        if top >= minY, y > top {
            y = top
        }
        if y + height > visible.maxY {
            y = visible.maxY - height
        }
        if y < visible.minY {
            y = visible.minY
        }
        return CGRect(x: x, y: y, width: width, height: height)
    }
}

struct PanelContentHeightKey: PreferenceKey {
    static var defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        value = max(value, nextValue())
    }
}

struct CardContentHeightKey: PreferenceKey {
    static var defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        value = max(value, nextValue())
    }
}

struct ListOverflowKey: PreferenceKey {
    static var defaultValue = false
    static func reduce(value: inout Bool, nextValue: () -> Bool) {
        value = value || nextValue()
    }
}

struct FittingScroll<Content: View>: View {
    var maxHeight: CGFloat
    @ViewBuilder var content: () -> Content
    @Environment(\.panelDidScroll) private var panelDidScroll
    @State private var contentHeight: CGFloat = 0

    var body: some View {
        let cap = max(maxHeight, 1)
        ScrollView {
            content()
                .fixedSize(horizontal: false, vertical: true)
                .background {
                    GeometryReader { proxy in
                        Color.clear.preference(key: PanelContentHeightKey.self, value: proxy.size.height)
                    }
                }
        }
        .scrollIndicators(.hidden)
        .scrollBounceBehavior(.basedOnSize)
        .onPreferenceChange(PanelContentHeightKey.self) { next in
            if next > 1, abs(next - contentHeight) > 0.5 {
                contentHeight = next
            }
        }
        .onScrollGeometryChange(for: CGFloat.self, of: { $0.contentOffset.y }, action: { old, new in
            panelDidScroll(old, new)
        })
        .frame(height: contentHeight > 1 ? min(contentHeight, cap) : nil)
        .frame(maxHeight: cap)
    }
}
