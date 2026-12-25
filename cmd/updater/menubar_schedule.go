package main

import (
	"context"
	"time"
)

var menubarNow = time.Now

var checkRetryDelays = []time.Duration{2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour}

type checkKind int

const (
	fullCheck checkKind = iota
	retryCheck
)

type checkSchedule struct {
	lastFull    time.Time
	lastAttempt time.Time
	failures    int
}

func elapsed(since, now time.Time) time.Duration {
	since, now = since.Round(0), now.Round(0)
	if now.Before(since) {
		return time.Duration(1<<63 - 1)
	}
	return now.Sub(since)
}

func (s checkSchedule) next(now time.Time, interval time.Duration) (checkKind, bool) {
	if elapsed(s.lastFull, now) >= interval {
		return fullCheck, true
	}
	if s.failures == 0 {
		return fullCheck, false
	}
	delay := checkRetryDelays[min(s.failures, len(checkRetryDelays))-1]
	return retryCheck, elapsed(s.lastAttempt, now) >= delay
}

func (s *checkSchedule) record(kind checkKind, now time.Time, retry bool) {
	s.lastAttempt = now
	if kind == fullCheck || !retry {
		s.lastFull = now
	}
	if retry {
		s.failures++
	} else {
		s.failures = 0
	}
}

func (m *menubarApp) runSchedule(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		m.mu.Lock()
		schedule := m.schedule
		m.mu.Unlock()
		if schedule.lastAttempt.IsZero() {
			continue
		}
		if kind, due := schedule.next(menubarNow(), menubarCheckInterval()); due {
			m.refreshAs(kind)
		}
	}
}
