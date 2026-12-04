package main

import (
	"slices"
	"testing"
	"time"
)

func TestMenubarTakeoverStuckClockDoesNotSpin(t *testing.T) {
	clk := &stuckMenubarClock{now: time.Unix(1_700_000_000, 0)}
	script := &takeoverScript{
		clk:   clk,
		peers: map[int]*takeoverPeer{7: {aliveAtStart: true, gracefulLife: -1, afterForceLife: -1}},
	}
	startMenubarAfterTakeover([]int{7}, menubarTerminateTimeout, script.control(), clk, func() {
		script.started = true
	})
	if !slices.Equal(script.terms, []bool{false, true}) {
		t.Fatalf("terminate force flags = %v, want [false true]", script.terms)
	}
	if !clk.Now().Equal(time.Unix(1_700_000_000, 0)) {
		t.Fatal("stuck clock advanced")
	}
}

type stuckMenubarClock struct {
	now time.Time
}

func (c *stuckMenubarClock) Now() time.Time { return c.now }

func (c *stuckMenubarClock) Sleep(time.Duration) {}

func TestMenubarTakeoverSecondPeerStillWaits(t *testing.T) {
	const (
		gone = 1
		hung = 2
	)
	timeout := menubarTerminateTimeout
	clk := &manualMenubarClock{now: time.Unix(1_700_000_000, 0)}
	script := &takeoverScript{
		clk: clk,
		peers: map[int]*takeoverPeer{
			gone: {aliveAtStart: false},
			hung: {aliveAtStart: true, gracefulLife: -1, afterForceLife: -1},
		},
	}
	started := 0
	startMenubarAfterTakeover([]int{gone, hung}, timeout, script.control(), clk, func() {
		started++
		if !script.alive(hung) {
			t.Fatal("hung peer was already gone at start")
		}
		script.started = true
	})
	if started != 1 {
		t.Fatalf("start calls = %d, want 1", started)
	}
	if !slices.Equal(script.terms, []bool{false, true}) {
		t.Fatalf("terminate force flags = %v, want [false true]", script.terms)
	}
	elapsed := clk.Now().Sub(time.Unix(1_700_000_000, 0))
	if elapsed != 2*timeout {
		t.Fatalf("elapsed = %s, want %s", elapsed, 2*timeout)
	}
}

func TestMenubarTakeoverSequence(t *testing.T) {
	const pid = 4242
	timeout := menubarTerminateTimeout
	cases := []struct {
		name             string
		aliveAtStart     bool
		gracefulLife     time.Duration
		afterForceLife   time.Duration
		wantTerms        []bool
		wantAliveAtStart bool
		wantElapsed      time.Duration
	}{
		{
			name:             "graceful_quit_before_timeout",
			aliveAtStart:     true,
			gracefulLife:     100 * time.Millisecond,
			afterForceLife:   -1,
			wantTerms:        []bool{false},
			wantAliveAtStart: false,
			wantElapsed:      100 * time.Millisecond,
		},
		{
			name:             "hung_until_timeout_then_force",
			aliveAtStart:     true,
			gracefulLife:     -1,
			afterForceLife:   200 * time.Millisecond,
			wantTerms:        []bool{false, true},
			wantAliveAtStart: false,
			wantElapsed:      timeout + 200*time.Millisecond,
		},
		{
			name:             "already_gone",
			aliveAtStart:     false,
			gracefulLife:     -1,
			afterForceLife:   -1,
			wantTerms:        nil,
			wantAliveAtStart: false,
			wantElapsed:      0,
		},
		{
			name:             "force_still_alive_until_trailing_wait",
			aliveAtStart:     true,
			gracefulLife:     -1,
			afterForceLife:   -1,
			wantTerms:        []bool{false, true},
			wantAliveAtStart: true,
			wantElapsed:      2 * timeout,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			clk := &manualMenubarClock{now: time.Unix(1_700_000_000, 0)}
			script := &takeoverScript{
				clk: clk,
				peers: map[int]*takeoverPeer{
					pid: {
						aliveAtStart:   tt.aliveAtStart,
						gracefulLife:   tt.gracefulLife,
						afterForceLife: tt.afterForceLife,
					},
				},
			}
			started := 0
			var aliveAtStart bool
			startMenubarAfterTakeover([]int{pid}, timeout, script.control(), clk, func() {
				started++
				aliveAtStart = script.control().Alive(pid)
				script.started = true
			})
			if started != 1 {
				t.Fatalf("start calls = %d, want 1", started)
			}
			if aliveAtStart != tt.wantAliveAtStart {
				t.Fatalf("alive at start = %v, want %v", aliveAtStart, tt.wantAliveAtStart)
			}
			if !tt.wantAliveAtStart && script.control().Alive(pid) {
				t.Fatal("start ran while the peer was still alive")
			}
			if script.termAfterStart {
				t.Fatal("terminate ran after start")
			}
			if !slices.Equal(script.terms, tt.wantTerms) {
				t.Fatalf("terminate force flags = %v, want %v", script.terms, tt.wantTerms)
			}
			elapsed := clk.Now().Sub(time.Unix(1_700_000_000, 0))
			if elapsed != tt.wantElapsed {
				t.Fatalf("elapsed = %s, want %s", elapsed, tt.wantElapsed)
			}
			if tt.wantAliveAtStart && elapsed < timeout {
				t.Fatalf("give-up elapsed = %s, shorter than one wait %s", elapsed, timeout)
			}
		})
	}
}

type manualMenubarClock struct {
	now time.Time
}

func (c *manualMenubarClock) Now() time.Time { return c.now }

func (c *manualMenubarClock) Sleep(d time.Duration) { c.now = c.now.Add(d) }

type takeoverPeer struct {
	aliveAtStart   bool
	gracefulLife   time.Duration
	afterForceLife time.Duration
	sawGraceful    bool
	sawForce       bool
	gracefulAt     time.Time
	forcedAt       time.Time
}

type takeoverScript struct {
	clk            menubarClock
	peers          map[int]*takeoverPeer
	terms          []bool
	started        bool
	termAfterStart bool
}

func (s *takeoverScript) control() menubarPeerControl {
	return menubarPeerControl{Alive: s.alive, Terminate: s.terminate}
}

func (s *takeoverScript) alive(pid int) bool {
	peer := s.peers[pid]
	if peer == nil || !peer.aliveAtStart {
		return false
	}
	now := s.clk.Now()
	if peer.sawForce {
		if peer.afterForceLife < 0 {
			return true
		}
		return now.Before(peer.forcedAt.Add(peer.afterForceLife))
	}
	if !peer.sawGraceful || peer.gracefulLife < 0 {
		return true
	}
	return now.Before(peer.gracefulAt.Add(peer.gracefulLife))
}

func (s *takeoverScript) terminate(pid int, force bool) {
	if s.started {
		s.termAfterStart = true
	}
	peer := s.peers[pid]
	if peer == nil {
		s.terms = append(s.terms, force)
		return
	}
	if force {
		peer.sawForce = true
		peer.forcedAt = s.clk.Now()
	} else {
		peer.sawGraceful = true
		peer.gracefulAt = s.clk.Now()
	}
	s.terms = append(s.terms, force)
}
