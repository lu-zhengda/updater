//go:build darwin

package main

/*
#cgo LDFLAGS: -L${SRCDIR}/panelib -lUpdaterUI -Wl,-rpath,@executable_path/../Frameworks -Wl,-rpath,@executable_path
#include <stdlib.h>
typedef void (*updater_action_fn)(char *kind, char *arg);
extern void updaterGoAction(char *kind, char *arg);
void updater_ui_start(updater_action_fn handler);
void updater_ui_set_state(const char *json);
void updater_ui_set_icon(const void *bytes, int length);
void updater_ui_show(void);
void updater_ui_stop(void);
static void updater_ui_start_panel(void) {
	updater_ui_start(updaterGoAction);
}
*/
import "C"

import (
	"runtime"
	"unsafe"
)

func useCgoPanel() {
	runtime.LockOSThread()
	panelUI = cgoPanel{}
}

type cgoPanel struct{}

func (cgoPanel) publish(snap panelSnapshot) {
	data, err := marshalPanel(snap)
	if err != nil {
		return
	}
	text := C.CString(string(data))
	defer C.free(unsafe.Pointer(text))
	C.updater_ui_set_state(text)
}

func (cgoPanel) setIcon(png []byte) error {
	if len(png) == 0 {
		C.updater_ui_set_icon(nil, 0)
		return nil
	}
	C.updater_ui_set_icon(unsafe.Pointer(&png[0]), C.int(len(png)))
	return nil
}

func (cgoPanel) start() error {
	C.updater_ui_start_panel()
	return nil
}

func (cgoPanel) stop() { C.updater_ui_stop() }

func (cgoPanel) show() { C.updater_ui_show() }

//export updaterGoAction
func updaterGoAction(kind, arg *C.char) {
	k := ""
	a := ""
	if kind != nil {
		k = C.GoString(kind)
	}
	if arg != nil {
		a = C.GoString(arg)
	}
	enqueuePanelAction(k, a)
}
