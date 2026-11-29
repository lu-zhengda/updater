import AppKit
import SwiftUI
import XCTest
@testable import UpdaterUI

final class PanelActionTests: XCTestCase {
    func testActionsAppearOnlyOnTheHoveredOrFocusedRow() {
        onMain {
            let store = actionStore()
            store.upToDateExpanded = true
            store.pointer = .hover("zoom")
            let hovered = readPanel(store)
            XCTAssertTrue(hovered.actions.contains("zoom|Pin"))
            XCTAssertTrue(hovered.actions.contains("zoom|Ignore"))
            XCTAssertFalse(hovered.actions.contains("ray|Unpin"))
            XCTAssertTrue(hovered.actions.contains("ray|pin-glyph"))
            XCTAssertTrue(PanelView(store: store, chrome: false).showsRowActions(actionRow(store, "zoom")))
            XCTAssertFalse(PanelView(store: store, chrome: false).showsRowActions(actionRow(store, "ray")))
            store.pointer = .none
            store.focusID = "ray"
            let focused = readPanel(store)
            XCTAssertTrue(focused.actions.contains("ray|Unpin"))
            XCTAssertTrue(focused.actions.contains("ray|Ignore"))
            XCTAssertFalse(focused.actions.contains("zoom|Pin"))
            XCTAssertFalse(focused.actions.contains("ray|pin-glyph"))
        }
    }

    func testPinnedGlyphSortsFirstAndIgnoredSectionDimsTheIcon() {
        onMain {
            let store = actionStore()
            XCTAssertEqual(store.snapshot.upToDateRows.map(\.id), ["ray", "chrome"])
            store.upToDateExpanded = true
            store.ignoredExpanded = true
            let read = readPanel(store)
            XCTAssertTrue(read.actions.contains("ray|pin-glyph"))
            XCTAssertFalse(read.actions.contains("chrome|pin-glyph"))
            XCTAssertTrue(read.sections.contains("IGNORED"))
            XCTAssertTrue(read.actions.contains("slack|dimmed-icon"))
            XCTAssertTrue(read.actions.contains("slack|ignored-glyph"))
            XCTAssertFalse(read.actions.contains("slack|Pin"))
            XCTAssertFalse(read.actions.contains("slack|Unignore"))
            let name = contrastOf(text: "Slack", size: 13, scheme: .dark, background: Color(white: 0.16), opacity: 1)
            XCTAssertGreaterThanOrEqual(name, 4.5)
            let dimmed = iconAlpha(dimmed: true)
            let full = iconAlpha(dimmed: false)
            XCTAssertLessThan(dimmed, full)
        }
    }

    func testDarkExpandedGlassKeepsContrast() throws {
        var drew = false
        var expanded = 1.0
        var collapsed = 0.0
        onMain {
            XCTAssertEqual(valueOpacity(.dark), 1)
            XCTAssertEqual(valueOpacity(.light), Metrics.valueOpacity)
            let text = contrastOf(text: "1.104.1", size: 11, scheme: .dark, background: Color(white: 0.2), opacity: valueOpacity(.dark))
            let glyph = contrastOf(text: "H", size: 13, scheme: .dark, background: Color(white: 0.2), opacity: valueOpacity(.dark))
            XCTAssertGreaterThanOrEqual(text, 4.5)
            XCTAssertGreaterThanOrEqual(glyph, 3)
            let light = contrastOf(text: "1.104.1", size: 11, scheme: .light, background: .white, opacity: valueOpacity(.light))
            XCTAssertGreaterThanOrEqual(light, 4.5)
            let open = glassSample(listsExpanded: true)
            let shut = glassSample(listsExpanded: false)
            drew = open.drew && shut.drew
            expanded = open.luminance
            collapsed = shut.luminance
        }
        try XCTSkipIf(!drew, "glass did not draw")
        XCTAssertLessThan(expanded, collapsed)
    }

    func testHoverClearsWhenTheListChangesAndFocusCanRemain() {
        onMain {
            let store = actionStore()
            store.focusID = "code"
            store.pointer = .hover("zoom")
            store.apply(.pin("zoom"))
            XCTAssertEqual(store.pointer, .none)
            XCTAssertEqual(store.focusID, "code")
            XCTAssertTrue(store.revealsActions(for: "code"))
            XCTAssertFalse(store.revealsActions(for: "zoom"))
            XCTAssertEqual(store.snapshot.upToDateRows.prefix(2).map(\.id), ["ray", "zoom"])
            store.pointer = .hover("code")
            store.toggleUpToDate()
            XCTAssertEqual(store.pointer, .none)
            store.pointer = .hover("code")
            store.toggleUpToDate()
            XCTAssertEqual(store.pointer, .none)
            store.pointer = .hover("slack")
            store.ignoredExpanded = true
            store.pointer = .hover("slack")
            var next = store.snapshot
            next.rows.removeAll { $0.id == "slack" }
            store.replace(next)
            XCTAssertEqual(store.pointer, .none)
            XCTAssertFalse(store.revealsActions(for: "slack"))
            let read = readPanel(store)
            XCTAssertTrue(read.actions.contains("code|Pin"))
            XCTAssertFalse(read.actions.contains("zoom|Pin"))
            XCTAssertFalse(read.actions.contains("zoom|Unpin"))
            XCTAssertFalse(read.actions.contains { $0.hasPrefix("slack|") })
        }
    }

    func testPinAndIgnoreKeys() {
        onMain {
            XCTAssertEqual(panelKey(characters: "p", flags: [], keyCode: 35), .pin)
            XCTAssertEqual(panelKey(characters: "i", flags: [], keyCode: 34), .ignore)
            XCTAssertNil(panelKey(characters: "p", flags: .command, keyCode: 35))
            let store = actionStore()
            store.focusID = "zoom"
            XCTAssertTrue(store.handle(.pin))
            XCTAssertEqual(store.snapshot.rows.first { $0.id == "zoom" }?.pinned, true)
            XCTAssertEqual(store.pointer, .none)
            store.focusID = "slack"
            store.ignoredExpanded = true
            XCTAssertTrue(store.handle(.ignore))
            XCTAssertEqual(store.snapshot.rows.first { $0.id == "slack" }?.ignored, false)
        }
    }
}

private struct Presence {
    var actions: Set<String> = []
    var sections: Set<String> = []
}

@MainActor
private func actionStore() -> PanelStore {
    let store = PanelStore()
    store.replace(PanelSnapshot(phase: .updates, rows: [
        PanelRow(id: "zoom", name: "Zoom", current: "6.0", latest: "6.1", outcome: .pending),
        PanelRow(id: "code", name: "Visual Studio Code", current: "1.106.2", latest: "1.107.0", outcome: .pending),
        PanelRow(id: "ray", name: "Raycast", current: "1.104.1", pinned: true),
        PanelRow(id: "chrome", name: "Google Chrome", current: "143.0.7499.40"),
        PanelRow(id: "slack", name: "Slack", current: "4.47.65", ignored: true),
    ]))
    return store
}

@MainActor
private func actionRow(_ store: PanelStore, _ id: String) -> PanelRow {
    store.snapshot.rows.first { $0.id == id }!
}

@MainActor
private func readPanel(_ store: PanelStore) -> Presence {
    let box = PresenceBox()
    _ = render(PresenceProbe(store: store, box: box), size: CGSize(width: 340, height: 900))
    return Presence(actions: box.actions, sections: box.sections)
}

private final class PresenceBox {
    var actions: Set<String> = []
    var sections: Set<String> = []
}

private struct PresenceProbe: View {
    @ObservedObject var store: PanelStore
    var box: PresenceBox
    var body: some View {
        PanelView(store: store, chrome: false)
            .onPreferenceChange(ActionPresenceKey.self) { box.actions = $0 }
            .onPreferenceChange(SectionPresenceKey.self) { box.sections = $0 }
    }
}

@MainActor
private func iconAlpha(dimmed: Bool) -> Double {
    guard let rep = render(AppIcon(path: "", size: 32, dimmed: dimmed), size: CGSize(width: 32, height: 32)) else { return 0 }
    return Double(sample(rep, 16, 16).3)
}

@MainActor
private func contrastOf(text: String, size: CGFloat, scheme: ColorScheme, background: Color, opacity: Double) -> Double {
    let probe = ZStack {
        background
        Text(text)
            .font(.system(size: size, weight: .semibold))
            .foregroundStyle(Color.primary.opacity(opacity))
    }
    .environment(\.colorScheme, scheme)
    guard let rep = render(probe, size: CGSize(width: 180, height: 48)) else { return 0 }
    let ground = sample(rep, 2, 2)
    var ink = ground
    var best = 0.0
    for y in stride(from: 4, to: 44, by: 1) {
        for x in stride(from: 4, to: 170, by: 1) {
            let pixel = sample(rep, x, y)
            let score = abs(pixel.0 - ground.0) + abs(pixel.1 - ground.1) + abs(pixel.2 - ground.2)
            if score > best {
                best = score
                ink = pixel
            }
        }
    }
    return contrast(ink, ground)
}

private struct GlassSample {
    var drew: Bool
    var luminance: Double
}

@MainActor
private func glassSample(listsExpanded: Bool) -> GlassSample {
    let swatch = Color.clear.frame(width: 80, height: 80)
        .modifier(PanelChrome(listsExpanded: listsExpanded))
        .environment(\.colorScheme, .dark)
    let canvas = ZStack {
        Color.white
        swatch
    }
    guard let rep = render(canvas, size: CGSize(width: 120, height: 120)) else {
        return GlassSample(drew: false, luminance: 1)
    }
    let outside = sample(rep, 2, 2)
    let inside = sample(rep, 60, 60)
    let drew = abs(inside.0 - outside.0) > 0.02 || abs(inside.1 - outside.1) > 0.02 || abs(inside.2 - outside.2) > 0.02
    let lum = 0.2126 * Double(inside.0) + 0.7152 * Double(inside.1) + 0.0722 * Double(inside.2)
    return GlassSample(drew: drew, luminance: lum)
}
