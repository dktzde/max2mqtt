package main

import (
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
// the values from before the first one. The caller holds stateMutex.
func rememberBeforeBoost(d *MaxDeviceData) {
	if d.Mode == "boost" {
		return
	}
	d.ModeBeforeBoost, d.SetpointBeforeBoost, d.BoostSince = d.Mode, d.Temperature, timeNow().Unix()
}

// setpointModeBits returns the mode a new setpoint is sent with: auto and manual stay, a boost
// returns to the mode from before it (not known: auto), vacation becomes manual. A command the
// device has not acknowledged yet counts as done, so "heat" and a setpoint sent right after it
// stay manual.
func setpointModeBits(deviceID string) byte {
	mode, before := "", ""
	stateMutex.RLock()
	if d, ok := stateCache[deviceID]; ok {
		mode, before = d.Mode, d.ModeBeforeBoost
	}
	stateMutex.RUnlock()
	if pending := ackTracker.PendingMode(deviceID); pending != "" {
		if pending == "boost" && mode != "boost" {
			before = mode
		}
		mode = pending
	}
	if mode == "boost" {
		if before == "manual" {
			return 0x01
		}
		return 0x00
	}
	if mode == "auto" {
		return 0x00
	}
	return 0x01
}

// programmeSlotAt returns the index and temperature of the week profile slot at a time
func programmeSlotAt(deviceID string, t time.Time) (int, float64, bool) {
	programmeMu.Lock()
	defer programmeMu.Unlock()
	hm := t.Format("15:04")
	for i, s := range programmes[deviceID][strings.ToLower(t.Weekday().String())] {
		if s.Until > hm {
			return i, s.Temp, true
		}
	}
	return 0, 0, false
}

// overrideBeforeBoost returns the setpoint that was set in auto mode before the boost and would
// still apply without the boost: it differs from the week profile and no switch point has passed
// since the boost started. Without a known week profile there is nothing to restore.
func overrideBeforeBoost(deviceID string) (float64, bool) {
	stateMutex.RLock()
	d, ok := stateCache[deviceID]
	if !ok || d.ModeBeforeBoost != "auto" || d.BoostSince == 0 || d.SetpointBeforeBoost == 0 {
		stateMutex.RUnlock()
		return 0, false
	}
	temp, since := d.SetpointBeforeBoost, time.Unix(d.BoostSince, 0).In(timeNow().Location())
	stateMutex.RUnlock()

	now := timeNow()
	slotThen, _, okThen := programmeSlotAt(deviceID, since)
	slotNow, programmeTemp, okNow := programmeSlotAt(deviceID, now)
	if !okThen || !okNow || since.Format(time.DateOnly) != now.Format(time.DateOnly) || slotThen != slotNow || temp == programmeTemp {
		return 0, false
	}
	cfg := getDeviceConfig(deviceID)
	configMutex.RLock()
	windowOpen := cfg.TempsKnown && temp == cfg.WindowOpenTemp
	configMutex.RUnlock()
	// The window open temperature comes from the window, not from the user
	if windowOpen {
		return 0, false
	}
	return temp, true
}
