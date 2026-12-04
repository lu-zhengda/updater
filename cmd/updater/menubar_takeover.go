package main

import "time"

const menubarTerminatePoll = 50 * time.Millisecond

type menubarClock interface {
	Now() time.Time
	Sleep(time.Duration)
}

type realMenubarClock struct{}

func (realMenubarClock) Now() time.Time { return time.Now() }

func (realMenubarClock) Sleep(d time.Duration) { time.Sleep(d) }

type menubarPeerControl struct {
	Alive     func(pid int) bool
	Terminate func(pid int, force bool)
}

func takeoverMenubarInstances(pids []int, timeout time.Duration, peers menubarPeerControl, clk menubarClock) {
	if clk == nil {
		clk = realMenubarClock{}
	}
	for _, pid := range pids {
		terminateOneMenubarPeer(pid, timeout, peers, clk)
	}
}

func terminateOneMenubarPeer(pid int, timeout time.Duration, peers menubarPeerControl, clk menubarClock) {
	if pid <= 0 || !menubarPeerAliveNow(peers, pid) {
		return
	}
	menubarPeerTerminateNow(peers, pid, false)
	if waitMenubarPeerGone(pid, timeout, peers, clk) {
		return
	}
	if menubarPeerAliveNow(peers, pid) {
		menubarPeerTerminateNow(peers, pid, true)
	}
	waitMenubarPeerGone(pid, timeout, peers, clk)
}

func waitMenubarPeerGone(pid int, timeout time.Duration, peers menubarPeerControl, clk menubarClock) bool {
	deadline := clk.Now().Add(timeout)
	for clk.Now().Before(deadline) {
		if !menubarPeerAliveNow(peers, pid) {
			return true
		}
		before := clk.Now()
		clk.Sleep(menubarTerminatePoll)
		if !clk.Now().After(before) {
			break
		}
	}
	return !menubarPeerAliveNow(peers, pid)
}

func startMenubarAfterTakeover(pids []int, timeout time.Duration, peers menubarPeerControl, clk menubarClock, start func()) {
	takeoverMenubarInstances(pids, timeout, peers, clk)
	if start != nil {
		start()
	}
}

func menubarPeerAliveNow(peers menubarPeerControl, pid int) bool {
	if peers.Alive == nil {
		return false
	}
	return peers.Alive(pid)
}

func menubarPeerTerminateNow(peers menubarPeerControl, pid int, force bool) {
	if peers.Terminate == nil {
		return
	}
	peers.Terminate(pid, force)
}
