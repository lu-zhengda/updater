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
    let stop = {
        MainActor.assumeIsolated {
            PanelHost.shared.stop()
        }
    }
    if Thread.isMainThread {
        stop()
    } else {
        DispatchQueue.main.async(execute: stop)
    }
}
