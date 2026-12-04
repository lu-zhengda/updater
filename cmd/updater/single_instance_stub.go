//go:build !darwin

package main

// listOtherUpdaterInstances is unavailable off macOS.
func listOtherUpdaterInstances(selfPID int) []otherMenubarInstance {
	_ = selfPID
	return nil
}

func activateRunningApplication(pid int) {
	_ = pid
}

func menubarPeers() menubarPeerControl {
	return menubarPeerControl{
		Alive:     func(int) bool { return false },
		Terminate: func(int, bool) {},
	}
}
