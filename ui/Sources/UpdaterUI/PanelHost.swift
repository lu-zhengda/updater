import AppKit
import SwiftUI

final class KeyPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

final class ActionBridge: @unchecked Sendable {
    var handler: (@convention(c) (UnsafeMutablePointer<CChar>?, UnsafeMutablePointer<CChar>?) -> Void)?

    func send(_ kind: String, _ arg: String) {
        guard let handler else { return }
        kind.withCString { kindPointer in
            arg.withCString { argPointer in
                handler(UnsafeMutablePointer(mutating: kindPointer), UnsafeMutablePointer(mutating: argPointer))
            }
        }
    }
}

@MainActor
final class PanelHost: NSObject {
    static let shared = PanelHost()

    let store = PanelStore()
    let bridge = ActionBridge()
    let settings = SettingsWindowPresenter()
    var anchorOverride: CGRect?
    var visibleOverride: CGRect?
    var anchorButton: NSButton?
    var statusItem: NSStatusItem?
    private var panel: KeyPanel?
    private var keyMonitor: Any?
    private var localClickMonitor: Any?
    private var globalClickMonitor: Any?
    private var terminateBridge: PanelTerminateBridge?

    func installTerminateDelegate() {
        let bridge = PanelTerminateBridge()
        terminateBridge = bridge
        NSApplication.shared.delegate = bridge
    }

    func start() {
        let app = NSApplication.shared
        installTerminateDelegate()
        app.setActivationPolicy(.accessory)
        installStatusItem()
        installMonitors()
        store.onCommand = { [weak self] command in
            self?.perform(command)
        }
        store.onSnapshot = { [weak self] snapshot in
            self?.applyBadge(snapshot)
        }
        app.run()
    }

    func apply(json: String) {
        guard let data = json.data(using: .utf8),
              let snapshot = try? JSONDecoder().decode(PanelSnapshot.self, from: data) else { return }
        store.replace(snapshot)
    }

    func statusItemImage() -> NSImage {
        statusItem?.button?.image ?? StatusBarIcon.image()
    }

    private func applyStatusItemImage() {
        statusItem?.button?.image = StatusBarIcon.image()
    }

    func showPanel() {
        store.clearHover()
        ensurePanel()
        refreshLimit()
        store.focusFirst()
        panel?.contentView?.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
        reposition()
        panel?.orderFrontRegardless()
        panel?.makeKey()
    }

    func resize(to size: CGSize) {
        guard let panel, size.width > 1, size.height > 1 else { return }
        refreshLimit()
        let next = NSSize(width: ceil(size.width), height: ceil(min(size.height, store.panelLimit)))
        let current = panel.frame.size
        guard abs(current.width - next.width) > 1 || abs(current.height - next.height) > 1 else { return }
        panel.setContentSize(next)
        reposition()
    }

    var windowFrame: CGRect { panel?.frame ?? .zero }

    func reposition() {
        guard let panel, let placed = placedFrame(content: panel.frame.size) else { return }
        panel.setFrame(placed, display: true)
    }

    private func placedFrame(content: CGSize) -> CGRect? {
        guard let anchor = currentAnchor() else { return nil }
        let visible = currentVisible()
        return PanelPlacement.frame(content: content, anchor: anchor, visible: visible)
    }

    private func currentAnchor() -> CGRect? {
        if let anchorOverride { return anchorOverride }
        flushAnchorButton()
        guard let button = anchorButton ?? statusItem?.button, let buttonWindow = button.window else { return nil }
        return buttonWindow.convertToScreen(button.convert(button.bounds, to: nil))
    }

    private func flushAnchorButton() {
        guard anchorOverride == nil else { return }
        let button = anchorButton ?? statusItem?.button
        button?.invalidateIntrinsicContentSize()
        button?.layoutSubtreeIfNeeded()
        button?.window?.layoutIfNeeded()
    }

    private func currentVisible() -> CGRect {
        if let visibleOverride { return visibleOverride }
        if let buttonWindow = statusItem?.button?.window {
            return (buttonWindow.screen ?? NSScreen.main)?.visibleFrame ?? CGRect(x: 0, y: 0, width: 1440, height: 800)
        }
        return NSScreen.main?.visibleFrame ?? CGRect(x: 0, y: 0, width: 1440, height: 800)
    }

    private func refreshLimit() {
        let next = currentLimit()
        if abs(next - store.panelLimit) > 1 {
            store.panelLimit = next
        }
    }

    private func currentLimit() -> CGFloat {
        guard let anchor = currentAnchor() else {
            return max(1, currentVisible().height - PanelFit.screenMargin * 2)
        }
        return PanelPlacement.maxHeight(anchor: anchor, visible: currentVisible())
    }

    func perform(_ command: PanelCommand) {
        switch command {
        case .close:
            closePanel()
        case .settings:
            closePanel()
            settings.show { SettingsView(store: store) }
        case .quit:
            bridge.send("quit", "")
        case .check:
            bridge.send("check", "")
        case .update(let id):
            bridge.send("update", id)
        case .updateAll:
            bridge.send("updateAll", "")
        case .pin(let id):
            bridge.send("pin", id)
        case .unpin(let id):
            bridge.send("unpin", id)
        case .ignore(let id):
            bridge.send("ignore", id)
        case .unignore(let id):
            bridge.send("unignore", id)
        case .auto(let on):
            bridge.send("auto", on ? "1" : "0")
        case .interval(let hours):
            bridge.send("interval", String(hours))
        case .login(let on):
            bridge.send("login", on ? "1" : "0")
        }
    }

    func stop() {
        removeStatusItem()
        NSApp.stop(nil)
        NSApp.postEvent(
            NSEvent.otherEvent(
                with: .applicationDefined,
                location: .zero,
                modifierFlags: [],
                timestamp: 0,
                windowNumber: 0,
                context: nil,
                subtype: 0,
                data1: 0,
                data2: 0
            )!,
            atStart: true
        )
    }

    func removeStatusItem() {
        closePanel()
        guard let item = statusItem else { return }
        NSStatusBar.system.removeStatusItem(item)
        statusItem = nil
    }

    func installStatusItem() {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        item.button?.imagePosition = .imageLeading
        item.button?.setAccessibilityLabel("Updater")
        item.button?.target = self
        item.button?.action = #selector(togglePanel)
        item.button?.sendAction(on: [.leftMouseUp, .rightMouseUp])
        statusItem = item
        applyStatusItemImage()
    }

    private func installMonitors() {
        keyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            guard let self, self.panel?.isKeyWindow == true else { return event }
            guard let key = self.key(from: event) else { return event }
            return self.store.handle(key) ? nil : event
        }
        localClickMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] event in
            guard let self, let panel = self.panel, panel.isVisible else { return event }
            if event.window === panel || event.window === self.statusItem?.button?.window { return event }
            self.closePanel()
            return event
        }
        globalClickMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] _ in
            self?.closePanel()
        }
    }

    private func ensurePanel() {
        if panel != nil { return }
        let host = NSHostingView(rootView: PanelRoot(store: store))
        let window = KeyPanel(
            contentRect: NSRect(x: 0, y: 0, width: Metrics.panelWidth, height: 120),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        window.isOpaque = false
        window.backgroundColor = .clear
        window.hasShadow = false
        window.level = .popUpMenu
        window.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .transient]
        window.isReleasedWhenClosed = false
        window.hidesOnDeactivate = false
        window.contentView = host
        panel = window
    }

    @objc private func togglePanel() {
        if panel?.isVisible == true {
            closePanel()
        } else {
            showPanel()
        }
    }

    func closePanel() {
        guard panel?.isVisible == true else { return }
        store.clearHover()
        panel?.orderOut(nil)
    }

    private func applyBadge(_ snapshot: PanelSnapshot) {
        statusItem?.button?.title = snapshot.badgeCount > 0 ? "\(snapshot.badgeCount)" : ""
        flushAnchorButton()
        if panel?.isVisible == true {
            reposition()
        }
    }

    private func key(from event: NSEvent) -> PanelKey? {
        panelKey(
            characters: event.charactersIgnoringModifiers ?? "",
            flags: event.modifierFlags,
            keyCode: event.keyCode
        )
    }
}

final class PanelTerminateBridge: NSObject, NSApplicationDelegate {
    func applicationShouldTerminate(_: NSApplication) -> NSApplication.TerminateReply {
        removeStatusItemOnMain()
        return .terminateNow
    }

    func applicationWillTerminate(_: Notification) {
        removeStatusItemOnMain()
    }
}

private func removeStatusItemOnMain() {
    let remove = {
        MainActor.assumeIsolated {
            PanelHost.shared.removeStatusItem()
        }
    }
    if Thread.isMainThread {
        remove()
    } else {
        DispatchQueue.main.sync(execute: remove)
    }
}

func panelKey(characters: String, flags: NSEvent.ModifierFlags, keyCode: UInt16) -> PanelKey? {
    let deviceFlags = flags.intersection(.deviceIndependentFlagsMask)
    let chars = characters.lowercased()
    if deviceFlags.contains(.command) {
        switch chars {
        case "r": return .check
        case "u": return .updateAll
        case ",": return .settings
        case "q": return .quit
        default: return nil
        }
    }
    if !deviceFlags.intersection([.command, .control, .option]).isEmpty { return nil }
    switch chars {
    case "p": return .pin
    case "i": return .ignore
    default: break
    }
    switch keyCode {
    case 126: return .up
    case 125: return .down
    case 123: return .left
    case 124: return .right
    case 36, 49: return .activate
    case 53: return .escape
    default: return nil
    }
}

struct PanelSizeKey: PreferenceKey {
    static var defaultValue: CGSize = .zero
    static func reduce(value: inout CGSize, nextValue: () -> CGSize) {
        let next = nextValue()
        if next != .zero { value = next }
    }
}

struct PanelRoot: View {
    @ObservedObject var store: PanelStore
    var body: some View {
        PanelBody(store: store)
            .background {
                GeometryReader { proxy in
                    Color.clear.preference(key: PanelSizeKey.self, value: proxy.size)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
            .environment(\.panelDidScroll) { old, new in
                store.noteScrolled(from: old, to: new)
            }
            .environment(\.panelPress) { id, down in
                store.pointerPressed(id, down: down)
            }
            .onPreferenceChange(PanelSizeKey.self) { size in
                PanelHost.shared.resize(to: size)
            }
    }
}
