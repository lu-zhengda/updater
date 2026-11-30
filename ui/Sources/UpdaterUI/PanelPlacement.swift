import CoreGraphics
import SwiftUI

enum PanelFit {
    static let visibleRows = 8
    static let listRowHeight: CGFloat = 34
    static let visibleListHeight = listRowHeight * CGFloat(visibleRows)
    static let darkUnderlay = 0.20
    static let cardUnderlay = 0.40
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

struct HugVertical: Layout {
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        guard let child = subviews.first else { return .zero }
        let width = proposal.width ?? Metrics.panelWidth
        let fit = child.sizeThatFits(ProposedViewSize(width: width, height: nil))
        return CGSize(width: width, height: max(fit.height, 1))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        guard let child = subviews.first else { return }
        let fit = child.sizeThatFits(ProposedViewSize(width: bounds.width, height: nil))
        child.place(
            at: CGPoint(x: bounds.minX, y: bounds.minY),
            anchor: .topLeading,
            proposal: ProposedViewSize(width: bounds.width, height: fit.height)
        )
    }
}

struct PanelBody: View {
    @ObservedObject var store: PanelStore

    var body: some View {
        HugVertical {
            PanelView(store: store)
                .background(PanelCorners())
        }
        .frame(maxHeight: max(store.panelLimit, 1), alignment: .top)
        .fixedSize(horizontal: false, vertical: true)
    }
}

