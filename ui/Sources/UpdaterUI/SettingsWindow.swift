import AppKit
import SwiftUI

enum AppActivation: Equatable {
    case regular
    case accessory

    var policy: NSApplication.ActivationPolicy {
        switch self {
        case .regular: .regular
        case .accessory: .accessory
        }
    }
}

struct SettingsFronting: Equatable {
    var created: Bool
    var activationPolicy: AppActivation
    var activatesIgnoringOtherApps: Bool
    var makeKeyAndOrderFront: Bool
    var orderFrontRegardless: Bool

    static func present(hasWindow: Bool) -> SettingsFronting {
        SettingsFronting(
            created: !hasWindow,
            activationPolicy: .regular,
            activatesIgnoringOtherApps: true,
            makeKeyAndOrderFront: true,
            orderFrontRegardless: true
        )
    }

    static let activationAfterClose = AppActivation.accessory
}

struct SettingsSession {
    private(set) var windowToken: Int?
    private(set) var policy: AppActivation = .accessory

    mutating func open() -> SettingsFronting {
        let fronting = SettingsFronting.present(hasWindow: windowToken != nil)
        if windowToken == nil { windowToken = 1 }
        policy = fronting.activationPolicy
        return fronting
    }

    mutating func close() {
        policy = SettingsFronting.activationAfterClose
    }
}

@MainActor
final class SettingsWindowPresenter: NSObject, NSWindowDelegate {
    private(set) var window: NSWindow?
    private var session = SettingsSession()

    func show<Content: View>(@ViewBuilder root: () -> Content) {
        let fronting = session.open()
        let window = self.window ?? makeWindow(root: root())
        self.window = window
        apply(fronting, to: window)
    }

    func makeWindow<Content: View>(@ViewBuilder root: () -> Content) -> NSWindow {
        let host = NSHostingView(rootView: root())
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 720, height: 660),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered,
            defer: false
        )
        window.title = "Updater"
        window.titleVisibility = .visible
        window.titlebarAppearsTransparent = false
        window.isReleasedWhenClosed = false
        window.collectionBehavior = [.moveToActiveSpace]
        window.contentView = host
        window.delegate = self
        window.center()
        return window
    }

    func noteClosed() {
        session.close()
    }

    nonisolated func windowWillClose(_ notification: Notification) {
        MainActor.assumeIsolated {
            noteClosed()
            NSApp.setActivationPolicy(session.policy.policy)
        }
    }

    private func apply(_ fronting: SettingsFronting, to window: NSWindow) {
        NSApp.setActivationPolicy(fronting.activationPolicy.policy)
        if fronting.activatesIgnoringOtherApps {
            NSApp.activate(ignoringOtherApps: true)
        }
        if fronting.makeKeyAndOrderFront {
            window.makeKeyAndOrderFront(nil)
        }
        if fronting.orderFrontRegardless {
            window.orderFrontRegardless()
        }
    }
}
