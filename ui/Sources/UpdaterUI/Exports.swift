import AppKit
import Foundation

@_cdecl("updater_ui_start")
public func updaterUIStart(_ handler: @convention(c) (UnsafeMutablePointer<CChar>?, UnsafeMutablePointer<CChar>?) -> Void) {
    let start = {
        MainActor.assumeIsolated {
            PanelHost.shared.bridge.handler = handler
            PanelHost.shared.start()
        }
    }
    if Thread.isMainThread {
        start()
    } else {
        DispatchQueue.main.sync(execute: start)
    }
}

@_cdecl("updater_ui_set_state")
public func updaterUISetState(_ json: UnsafePointer<CChar>?) {
    let text = json.map { String(cString: $0) } ?? ""
    DispatchQueue.main.async {
        MainActor.assumeIsolated {
            PanelHost.shared.apply(json: text)
        }
    }
}

@_cdecl("updater_ui_set_icon")
public func updaterUISetIcon(_ bytes: UnsafePointer<UInt8>?, _ length: Int) {
    let data: Data
    if let bytes, length > 0 {
        data = Data(bytes: bytes, count: length)
    } else {
        data = Data()
    }
    DispatchQueue.main.async {
        MainActor.assumeIsolated {
            PanelHost.shared.setIcon(data)
        }
    }
}

@_cdecl("updater_ui_show")
public func updaterUIShow() {
    DispatchQueue.main.async {
        MainActor.assumeIsolated {
            PanelHost.shared.showPanel()
        }
    }
}

@_cdecl("updater_ui_stop")
public func updaterUIStop() {
    DispatchQueue.main.async {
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
}
