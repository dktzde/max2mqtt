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

// timeNow is replaced in tests
var timeNow = time.Now

// rememberBeforeBoost stores what applies after the boost that starts now; a renewed boost keeps
// the values from before the first one. beforeMode and beforeTemp come from a command that was sent
// before the boost and not acknowledged yet (see trackPending), "" without one. The caller holds
// stateMutex.
func rememberBeforeBoost(deviceID string, d *MaxDeviceData, beforeMode string, beforeTemp float64) {
	if beforeMode == "" {
		if d.Mode == "boost" {
			return
		}
		beforeMode, beforeTemp = d.Mode, d.Temperature
	}
	d.ModeBeforeBoost, d.SetpointBeforeBoost, d.OverrideUntil = beforeMode, beforeTemp, 0
	if beforeMode == "auto" && beforeTemp > 0 {
		d.OverrideUntil = overrideEnd(deviceID, beforeTemp, timeNow())
	}
}

// setpointModeBits returns the mode a new setpoint is sent with: auto and manual stay, a boost
// returns to the mode from before it (not known: auto), vacation becomes manual. A command the
// device has not acknowledged yet counts as done, so "heat" and a setpoint sent right after it
// stay manual.
func setpointModeBits(deviceID string) byte {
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
			if pending.BeforeMode != "" {
				before = pending.BeforeMode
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
	if !ok || d.ModeBeforeBoost != "auto" || timeNow().Unix() >= d.OverrideUntil {
		return 0
	}
	return d.SetpointBeforeBoost
}

// forgetOverride is called when the week profile changes: its switch points no longer tell how long
// a setpoint from before the boost applies
func forgetOverride(deviceID string) {
	stateMutex.Lock()
	if d, ok := stateCache[deviceID]; ok {
		d.OverrideUntil = 0
	}
	stateMutex.Unlock()
}
