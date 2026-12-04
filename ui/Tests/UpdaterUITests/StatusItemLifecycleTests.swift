import AppKit
import Darwin
import ObjectiveC
import XCTest
@testable import UpdaterUI

final class StatusItemLifecycleTests: XCTestCase {
    func testStatusItemRemovedByStopAndTerminateDelegate() {
        let exercise = {
            MainActor.assumeIsolated {
                self.exerciseStatusItemRemoval()
            }
        }
        if Thread.isMainThread {
            exercise()
        } else {
            DispatchQueue.main.sync(execute: exercise)
        }
    }

    private func exerciseStatusItemRemoval() {
        let app = NSApplication.shared
        let host = PanelHost.shared
        let previousDelegate = app.delegate
        guard StatusBarRemovalSpy.begin() else { return }
        defer {
            StatusBarRemovalSpy.end()
            host.removeStatusItem()
            app.delegate = previousDelegate
        }

        host.installStatusItem()
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
        guard let installed = host.statusItem else {
            XCTFail("status item was not installed")
            return
        }
        let button = installed.button
        XCTAssertNotNil(button)
        let hadWindow = button?.window != nil

        guard callUpdaterUIStop() else { return }
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
        XCTAssertNil(host.statusItem)
        guard StatusBarRemovalSpy.items.count == 1 else {
            XCTFail("updater_ui_stop removed \(StatusBarRemovalSpy.items.count) items")
            return
        }
        XCTAssertTrue(StatusBarRemovalSpy.items[0] === installed)
        if hadWindow {
            XCTAssertNil(button?.window)
        }

        updaterUIStop()
        XCTAssertNil(host.statusItem)
        XCTAssertEqual(StatusBarRemovalSpy.items.count, 1)

        host.installStatusItem()
        guard let reinstalled = host.statusItem else {
            XCTFail("status item was not reinstalled")
            return
        }
        XCTAssertFalse(reinstalled === installed)
        XCTAssertNotNil(reinstalled.button)

        host.installTerminateDelegate()
        guard let bridge = app.delegate as? PanelTerminateBridge else {
            XCTFail("terminate delegate was not installed")
            return
        }
        XCTAssertEqual(bridge.applicationShouldTerminate(app), .terminateNow)
        XCTAssertNil(host.statusItem)
        guard StatusBarRemovalSpy.items.count == 2 else {
            XCTFail("terminate removed \(StatusBarRemovalSpy.items.count) items")
            return
        }
        XCTAssertTrue(StatusBarRemovalSpy.items[1] === reinstalled)

        bridge.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification))
        XCTAssertEqual(bridge.applicationShouldTerminate(app), .terminateNow)
        guard callUpdaterUIStop() else { return }
        XCTAssertNil(host.statusItem)
        XCTAssertEqual(StatusBarRemovalSpy.items.count, 2)
    }
}

private func callUpdaterUIStop() -> Bool {
    guard let raw = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "updater_ui_stop") else {
        XCTFail("updater_ui_stop was not exported")
        return false
    }
    let stop = unsafeBitCast(raw, to: (@convention(c) () -> Void).self)
    stop()
    return true
}

private enum StatusBarRemovalSpy {
    nonisolated(unsafe) static var items: [NSStatusItem] = []
    private nonisolated(unsafe) static var original: IMP?
    private nonisolated(unsafe) static var patched: IMP?

    nonisolated static func begin() -> Bool {
        guard original == nil else { return true }
        let selector = #selector(NSStatusBar.removeStatusItem(_:))
        guard let method = class_getInstanceMethod(NSStatusBar.self, selector) else {
            XCTFail("NSStatusBar.removeStatusItem could not be observed")
            return false
        }
        let current = method_getImplementation(method)
        items.removeAll()
        let block: @convention(block) (NSStatusBar, NSStatusItem) -> Void = { bar, item in
            items.append(item)
            let remove = unsafeBitCast(current, to: (@convention(c) (AnyObject, Selector, NSStatusItem) -> Void).self)
            remove(bar, selector, item)
        }
        let imp = imp_implementationWithBlock(block as Any)
        method_setImplementation(method, imp)
        original = current
        patched = imp
        return true
    }

    nonisolated static func end() {
        if let original, let method = class_getInstanceMethod(NSStatusBar.self, #selector(NSStatusBar.removeStatusItem(_:))) {
            method_setImplementation(method, original)
        }
        if let patched {
            imp_removeBlock(patched)
        }
        original = nil
        patched = nil
        items.removeAll()
    }
}
