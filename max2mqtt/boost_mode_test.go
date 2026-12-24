package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests in this file run with keep_mode_after_boost, see boost_default_test.go for the default

const boostDev = "0A1B2C"

// boostStatus is a status telegram (0x60): mode 0 auto, 1 manual, 3 boost; setpoint in °C
func boostStatus(mode byte, setpoint float64) *MaxDeviceData {
	return decodeThermostatStatus(0x60, []byte{mode, 0, byte(setpoint * 2), 0, 200}, true)
}

// setClock fixes the time to a Wednesday
func setClock(t *testing.T, hm string) {
	t.Helper()
	c, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-23 "+hm, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	timeNow = func() time.Time { return c }
	t.Cleanup(func() { timeNow = time.Now })
}

// expectTX checks the payload bytes (mode bits | temperature*2) of the telegrams sent
func expectTX(t *testing.T, what string, want ...string) {
	t.Helper()
	got := drainTX()
	if len(got) != len(want) {
		t.Fatalf("%s: got telegrams %v, want payloads %v", what, got, want)
	}
	for i := range want {
		if !strings.HasSuffix(got[i], want[i]) {
			t.Fatalf("%s: got %v, want payloads %v", what, got, want)
		}
	}
}

func send(topic, payload string) {
	m := fakeMessage{topic: "max/" + boostDev + "/" + topic, payload: payload}
	switch topic {
	case "set":
		handleMQTTCommand(nil, m)
	case "mode/set":
		handleMQTTModeCommand(nil, m)
	case "preset/set":
		handleMQTTPresetCommand(nil, m)
	}
}

// setup: Wednesday, 20 °C until 07:00, 14 °C until 17:30, 19.5 °C until 24:00
func boostSetup(t *testing.T, mode byte, setpoint float64) {
	resetTestState()
	config.KeepModeAfterBoost = true
	setProgramme(boostDev, map[int][]ProgrammeSlot{4: {{20, "07:00"}, {14, "17:30"}, {19.5, "24:00"}}}, false)
	updateDeviceState(boostDev, boostStatus(mode, setpoint))
	drainTX()
}

func TestSetpointInBoostKeepsMode(t *testing.T) {
	for _, c := range []struct {
		name   string
		before byte
		want   string
	}{
		{"auto", 0, "1f"},   // 15.5 °C auto
		{"manual", 1, "5f"}, // 15.5 °C manual
	} {
		boostSetup(t, c.before, 14)
		updateDeviceState(boostDev, boostStatus(3, 14))
		updateDeviceState(boostDev, boostStatus(3, 14)) // renewed: keeps the mode from before the first
		send("set", "15.5")
		expectTX(t, c.name, c.want)
	}
}

func TestSetpointInBoostFromHomeAssistant(t *testing.T) {
	boostSetup(t, 0, 14)
	send("preset/set", "boost")
	send("preset/set", "boost")
	send("set", "15.5")
	expectTX(t, "auto, boost twice, setpoint", "c0", "c0", "1f")
}

func TestExplicitModeInBoost(t *testing.T) {
	boostSetup(t, 0, 14)
	updateDeviceState(boostDev, boostStatus(3, 14))
	send("mode/set", "heat")
	expectTX(t, "heat", "5c") // manual 14 °C
	updateDeviceState(boostDev, boostStatus(1, 14))
	send("set", "15.5")
	expectTX(t, "setpoint after heat", "5f")

	boostSetup(t, 1, 14)
	updateDeviceState(boostDev, boostStatus(3, 14))
	send("mode/set", "auto")
	expectTX(t, "auto", "00")
	updateDeviceState(boostDev, boostStatus(0, 14))
	send("set", "15.5")
	expectTX(t, "setpoint after auto", "1f")
}

// "heat" and the setpoint right after it, before the device acknowledged anything
func TestHeatThenSetpointWithoutWaiting(t *testing.T) {
	boostSetup(t, 0, 14)
	initAckTracker()
	defer func() { ackTracker = nil }()
	updateDeviceState(boostDev, boostStatus(3, 14))
	send("mode/set", "heat")
	send("set", "19.5")
	expectTX(t, "heat, setpoint", "5c", "67")
}

func TestBoostPendingThenSetpoint(t *testing.T) {
	for before, want := range map[byte]string{0: "1f", 1: "5f"} {
		boostSetup(t, before, 14)
		initAckTracker()
		send("mode/set", "boost") // does not change the cache before the Ack
		send("set", "15.5")
		expectTX(t, "boost not acknowledged yet", "c0", want)
		ackTracker = nil
	}
}

func TestSetpointWithoutKnownModeBeforeBoost(t *testing.T) {
	resetTestState()
	config.KeepModeAfterBoost = true
	updateDeviceState(boostDev, boostStatus(3, 14)) // first heard in a boost
	send("set", "15.5")
	expectTX(t, "unknown", "1f")
	if _, ok := buildAttributes(boostDev)["mode_before_boost"]; ok {
		t.Fatal("unknown mode must not be shown")
	}
}

func TestSetpointInVacationStaysManual(t *testing.T) {
	boostSetup(t, 0, 14)
	updateDeviceState(boostDev, decodeThermostatStatus(0x60, []byte{2, 0, 24, 0x9B, 0x1A, 0x20}, true))
	send("set", "15.5")
	expectTX(t, "vacation", "5f")
}

func TestTemperaturePresetInBoostKeepsMode(t *testing.T) {
	for before, want := range map[byte]string{0: "2a", 1: "6a"} {
		boostSetup(t, before, 14)
		cfg := getDeviceConfig(boostDev)
		cfg.TempsKnown, cfg.ComfortTemp = true, 21
		updateDeviceState(boostDev, boostStatus(3, 14))
		send("preset/set", "comfort")
		expectTX(t, "comfort", want)
	}
}

func TestModeBeforeBoostSurvivesRestart(t *testing.T) {
	old := deviceDataFile
	deviceDataFile = filepath.Join(t.TempDir(), "devices.json")
	defer func() { deviceDataFile, lastSaved = old, nil }()
	boostSetup(t, 1, 14)
	updateDeviceState(boostDev, boostStatus(3, 14))
	if err := saveDeviceDataErr(); err != nil {
		t.Fatal(err)
	}
	resetTestState()
	config.KeepModeAfterBoost = true
	loadDeviceData()
	updateDeviceState(boostDev, boostStatus(3, 14))
	send("set", "15.5")
	expectTX(t, "manual before the restart", "5f")
}

func TestModeBeforeBoostAttribute(t *testing.T) {
	for before, want := range map[byte]string{0: "auto", 1: "heat"} {
		boostSetup(t, before, 14)
		if _, ok := buildAttributes(boostDev)["mode_before_boost"]; ok {
			t.Fatal("shown without a boost")
		}
		updateDeviceState(boostDev, boostStatus(3, 14))
		if got := buildAttributes(boostDev)["mode_before_boost"]; got != want {
			t.Fatalf("got %v, want %s", got, want)
		}
		updateDeviceState(boostDev, boostStatus(before, 14))
		if _, ok := buildAttributes(boostDev)["mode_before_boost"]; ok {
			t.Fatal("still shown after the boost")
		}
	}
}

// Preset none ends the boost: the setpoint from before it applies again until the next switch point
func TestPresetNoneRestoresOverride(t *testing.T) {
	for _, c := range []struct {
		name       string
		setpoint   float64
		start, end string
		want       string
	}{
		{"override", 9, "16:00", "16:20", "12"},
		{"week profile", 14, "16:00", "16:20", "00"},
		{"switch point during the boost", 9, "17:20", "17:40", "00"},
	} {
		boostSetup(t, 0, c.setpoint)
		setClock(t, c.start)
		updateDeviceState(boostDev, boostStatus(3, c.setpoint))
		setClock(t, c.end)
		send("preset/set", "none")
		expectTX(t, c.name, c.want)
	}
}

func TestPresetNoneWithoutWeekProfile(t *testing.T) {
	resetTestState()
	config.KeepModeAfterBoost = true
	updateDeviceState(boostDev, boostStatus(0, 9))
	updateDeviceState(boostDev, boostStatus(3, 9))
	send("preset/set", "none")
	expectTX(t, "no week profile", "00")
}

// The window open temperature comes from the window, not from the user
func TestPresetNoneIgnoresWindowOpenTemperature(t *testing.T) {
	boostSetup(t, 0, 12)
	cfg := getDeviceConfig(boostDev)
	cfg.TempsKnown, cfg.WindowOpenTemp = true, 12
	setClock(t, "16:00")
	updateDeviceState(boostDev, boostStatus(3, 12))
	send("preset/set", "none")
	expectTX(t, "window open temperature", "00")
}

// "heat", boost and a setpoint before the device acknowledged anything: manual stays
func TestPendingHeatThenBoostThenSetpoint(t *testing.T) {
	for _, topic := range []string{"mode/set", "preset/set"} {
		boostSetup(t, 0, 14)
		initAckTracker()
		send("mode/set", "heat")
		send(topic, "boost")
		send(topic, "boost")
		send("set", "15.5")
		expectTX(t, topic, "5c", "c0", "c0", "5f")
		ackTracker = nil
	}
}

// the same with the Ack of the boost before the setpoint
func TestPendingHeatThenBoostAcked(t *testing.T) {
	for _, topic := range []string{"mode/set", "preset/set"} {
		boostSetup(t, 0, 14)
		initAckTracker()
		send("mode/set", "heat")
		send(topic, "boost")
		ackTracker.BindCounter(boostDev, 0x40, 7)
		if !ackTracker.ApplySetpointAck(boostDev, 7) {
			t.Fatal("Ack not applied")
		}
		drainTX()
		send("set", "15.5")
		expectTX(t, topic, "5f")
		ackTracker = nil
	}
}

// the device reports another setpoint between the boost command and its Ack
func TestBoostAckKeepsReportedSetpoint(t *testing.T) {
	boostSetup(t, 1, 14)
	initAckTracker()
	defer func() { ackTracker = nil }()
	send("mode/set", "boost")
	ackTracker.BindCounter(boostDev, 0x40, 7)
	updateDeviceState(boostDev, boostStatus(1, 18))
	ackTracker.ApplySetpointAck(boostDev, 7)
	drainTX()
	send("preset/set", "none")
	expectTX(t, "manual 18 °C", "64")
}

// A week profile changed during the boost says nothing about the switch points until now
func TestWeekProfileChangedDuringBoost(t *testing.T) {
	for _, c := range []struct {
		name  string
		until string
		want  string
	}{{"changed", "18:00", "00"}, {"unchanged", "17:30", "12"}} {
		boostSetup(t, 0, 9)
		setClock(t, "16:00")
		updateDeviceState(boostDev, boostStatus(3, 9))
		setProgramme(boostDev, map[int][]ProgrammeSlot{4: {{20, "07:00"}, {14, c.until}, {19.5, "24:00"}}}, false)
		send("preset/set", "none")
		expectTX(t, c.name, c.want)
	}
}

func TestOverrideEnd(t *testing.T) {
	boostSetup(t, 0, 9)
	setClock(t, "16:00")
	if got := time.Unix(overrideEnd(boostDev, 9, timeNow()), 0).Format("02 15:04"); got != "23 17:30" {
		t.Fatalf("next switch point: %s", got)
	}
	setClock(t, "23:00")
	if got := time.Unix(overrideEnd(boostDev, 9, timeNow()), 0).Format("02 15:04"); got != "24 00:00" {
		t.Fatalf("end of the day: %s", got)
	}
	setProgrammeStatus(boostDev, []int{4}, "pending", nil)
	defer func() {
		programmeStatusMu.Lock()
		delete(programmeStatus, boostDev)
		programmeStatusMu.Unlock()
	}()
	if got := overrideEnd(boostDev, 9, timeNow()); got != 0 {
		t.Fatalf("profile not acknowledged yet: %d", got)
	}
}

// A command that is not acknowledged must not bring back a setpoint the changed week profile ended
func TestRollbackKeepsOverrideForgotten(t *testing.T) {
	boostSetup(t, 0, 9)
	initAckTracker()
	setClock(t, "16:00")
	updateDeviceState(boostDev, boostStatus(3, 9))
	cfg := getDeviceConfig(boostDev)
	cfg.TempsKnown, cfg.ComfortTemp = true, 21
	send("preset/set", "comfort")
	ackTracker.BindCounter(boostDev, 0x40, 7)
	setProgramme(boostDev, map[int][]ProgrammeSlot{4: {{20, "07:00"}, {14, "18:00"}, {19.5, "24:00"}}}, false)
	if !ackTracker.SetpointUnacked(boostDev, 7) {
		t.Fatal("not rolled back")
	}
	drainTX()
	send("preset/set", "none")
	expectTX(t, "week profile changed", "00")
}

// "heat" and boost for a device not heard yet, then the short Ack of the boost: manual stays
func TestBoostAckForUnknownDevice(t *testing.T) {
	resetTestState()
	config.KeepModeAfterBoost = true
	initAckTracker()
	send("mode/set", "heat")
	send("mode/set", "boost")
	ackTracker.BindCounter(boostDev, 0x40, 7)
	if !ackTracker.ApplySetpointAck(boostDev, 7) {
		t.Fatal("Ack not applied")
	}
	drainTX()
	send("set", "15.5")
	expectTX(t, "manual", "5f")
}

// The Ack of the boost arrives after a switch point: the setpoint from before the boost has ended
func TestBoostAckAfterSwitchPoint(t *testing.T) {
	for _, topic := range []string{"mode/set", "preset/set"} {
		for _, pending := range []bool{true, false} {
			for _, status := range []bool{true, false} {
				boostSetup(t, 0, 9)
				initAckTracker()
				setClock(t, "17:29")
				if pending {
					send("set", "9")
				}
				send(topic, "boost")
				ackTracker.BindCounter(boostDev, 0x40, 7)
				setClock(t, "17:31")
				if status {
					updateDeviceState(boostDev, boostStatus(3, 9))
				}
				ackTracker.ApplySetpointAck(boostDev, 7)
				drainTX()
				send("preset/set", "none")
				expectTX(t, topic, "00")
			}
		}
	}
}

// A week profile that was not acknowledged before a restart says nothing about the switch points,
// and setting it again sends it again
func TestUnacknowledgedWeekProfileAfterRestart(t *testing.T) {
	old := deviceDataFile
	deviceDataFile = filepath.Join(t.TempDir(), "devices.json")
	forgetStatus := func() {
		programmeStatusMu.Lock()
		delete(programmeStatus, boostDev)
		programmeStatusMu.Unlock()
	}
	defer func() { deviceDataFile, lastSaved = old, nil; forgetStatus() }()
	boostSetup(t, 0, 9)
	setProgrammeStatus(boostDev, []int{4}, statusPending, nil)
	for range 2 { // the second restart must not forget it either
		if err := saveDeviceDataErr(); err != nil {
			t.Fatal(err)
		}
		resetTestState()
		config.KeepModeAfterBoost = true
		forgetStatus()
		loadDeviceData()
	}
	setClock(t, "16:00")
	updateDeviceState(boostDev, boostStatus(0, 9))
	updateDeviceState(boostDev, boostStatus(3, 9))
	send("preset/set", "none")
	expectTX(t, "not acknowledged before the restart", "00")

	day := map[int][]ProgrammeSlot{4: {{20, "07:00"}, {14, "17:30"}, {19.5, "24:00"}}}
	setProgramme(boostDev, day, true)
	if len(drainTX()) == 0 {
		t.Fatal("unacknowledged day not sent again")
	}
	setProgramme(boostDev, day, true)
	if tx := drainTX(); len(tx) != 0 {
		t.Fatalf("sent twice: %v", tx)
	}
}
