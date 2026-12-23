package main

import (
	"fmt"
	"strings"
	"time"
)

// Mode and setpoint around a boost. Every SetTemperature telegram (0x40) carries mode and
// temperature, so a setpoint sent during a boost needs a mode: the one from before the boost
// (auto: until the next switch point, manual: for good). The device takes "auto + setpoint"
// directly out of a boost. A boost that runs out on the device keeps a setpoint set in auto mode
// before it by itself; only a boost ended by a command needs it sent again (overrideBeforeBoost).
//
// All this only applies with the option keep_mode_after_boost. Without it (default) everything
// works as up to 1.10.0: a setpoint sent during a boost switches to manual mode, preset none
// returns from auto mode to the week program.

// timeNow is replaced in tests
var timeNow = time.Now

// beforeBoost is what applied before a boost
type beforeBoost struct {
	// Mode, Temp (0 = week program) and Until (see overrideEnd) come from a command that was sent
	// before the boost and not acknowledged yet; the state cache does not hold that. Mode "" without one.
	Mode  string
	Temp  float64
	Until int64
	// At is when the boost was sent; zero when the week profile changed since then
	At time.Time
}

// rememberBeforeBoost stores what applies after the boost that starts now; a renewed boost keeps
// the values from before the first one. Without keep_mode_after_boost only the state cache counts,
// not a pending command. The caller holds stateMutex.
func rememberBeforeBoost(deviceID string, d *MaxDeviceData, b beforeBoost) {
	if b.Mode == "" || !config.KeepModeAfterBoost {
		if d.Mode == "boost" {
			return
		}
		b.Mode, b.Temp = d.Mode, d.Temperature
		b.Until = overrideUntil(deviceID, b.Mode, b.Temp, b.At)
	}
	d.ModeBeforeBoost, d.SetpointBeforeBoost, d.OverrideUntil = b.Mode, b.Temp, b.Until
}

// overrideUntil is overrideEnd for a mode and setpoint; 0 also when the time is not known
func overrideUntil(deviceID, mode string, temp float64, at time.Time) int64 {
	if mode != "auto" || temp <= 0 || at.IsZero() {
		return 0
	}
	return overrideEnd(deviceID, temp, at)
}

// setpointModeBits returns the mode a new setpoint is sent with: auto and manual stay, a boost
// returns to the mode from before it (not known: auto), vacation becomes manual. A command the
// device has not acknowledged yet counts as done, so "heat" and a setpoint sent right after it
// stay manual. Without keep_mode_after_boost a boost becomes manual like vacation, and only the
// state cache counts.
func setpointModeBits(deviceID string) byte {
	if !config.KeepModeAfterBoost {
		stateMutex.RLock()
		defer stateMutex.RUnlock()
		if d, ok := stateCache[deviceID]; ok && modeStringToBits(d.Mode) == 0x00 {
			return 0x00
		}
		return 0x01
	}
	// Hold both locks (same order as in ApplySetpointAck), so an Ack cannot move the mode from the
	// pending command to the cache between the two lookups
	var pending *PendingSetpoint
	if ackTracker != nil {
		ackTracker.mutex.Lock()
		defer ackTracker.mutex.Unlock()
		pending = ackTracker.pendingSetTemp[deviceID]
	}
	mode, before := "", ""
	stateMutex.RLock()
	if d, ok := stateCache[deviceID]; ok {
		mode, before = d.Mode, d.ModeBeforeBoost
	}
	stateMutex.RUnlock()
	if pending != nil {
		if pending.Mode == "boost" {
			if pending.Before.Mode != "" {
				before = pending.Before.Mode
			} else if mode != "boost" {
				before = mode
			}
		}
		mode = pending.Mode
	}
	switch {
	case mode == "auto", mode == "boost" && before != "manual":
		return 0x00
	}
	return 0x01
}

// overrideEnd returns when a setpoint set in auto mode ends: the next switch point of the week
// profile (Unix time). 0 when there is nothing to keep: the setpoint is the one of the profile or
// the window open temperature (that comes from the window, not from the user), or the profile is
// not known for sure (none, or a change the device has not acknowledged).
func overrideEnd(deviceID string, temp float64, now time.Time) int64 {
	cfg := getDeviceConfig(deviceID)
	configMutex.RLock()
	windowOpen := cfg.TempsKnown && temp == cfg.WindowOpenTemp
	configMutex.RUnlock()
	day := strings.ToLower(now.Weekday().String())
	if st, sent := programmeStatusOf(deviceID)[day]; windowOpen || sent && st.State != "acknowledged" {
		return 0
	}
	programmeMu.Lock()
	defer programmeMu.Unlock()
	if programmeUnsure[deviceID][day] {
		return 0
	}
	hm := now.Format("15:04")
	for _, s := range programmes[deviceID][day] {
		if s.Until <= hm {
			continue
		}
		var h, m int
		if _, err := fmt.Sscanf(s.Until, "%d:%d", &h, &m); err != nil || s.Temp == temp {
			return 0
		}
		return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location()).Unix()
	}
	return 0
}

// overrideBeforeBoost returns the setpoint that was set in auto mode before the boost while it
// would still apply without the boost, otherwise 0 (week program)
func overrideBeforeBoost(deviceID string) float64 {
	stateMutex.RLock()
	defer stateMutex.RUnlock()
	d, ok := stateCache[deviceID]
	if !ok || !config.KeepModeAfterBoost || d.ModeBeforeBoost != "auto" || timeNow().Unix() >= d.OverrideUntil {
		return 0
	}
	return d.SetpointBeforeBoost
}

// forgetOverride is called when the week profile changes (see AckTracker.forgetOverride)
func forgetOverride(deviceID string) {
	ackTracker.forgetOverride(deviceID)
	stateMutex.Lock()
	if d, ok := stateCache[deviceID]; ok {
		d.OverrideUntil = 0
	}
	stateMutex.Unlock()
}
