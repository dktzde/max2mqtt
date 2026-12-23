package main

import (
	"strings"
	"testing"
)

// Without keep_mode_after_boost (default) the bridge sends what version 1.10.0 sent
func TestBoostDefaultAsBefore(t *testing.T) {
	const dev = "0A1B2C"
	status := func(mode byte, setpoint float64) {
		updateDeviceState(dev, decodeThermostatStatus(0x60, []byte{mode, 0, byte(setpoint * 2), 0, 200}, true))
	}
	set := func(p string) { handleMQTTCommand(nil, fakeMessage{topic: "max/" + dev + "/set", payload: p}) }
	mode := func(p string) { handleMQTTModeCommand(nil, fakeMessage{topic: "max/" + dev + "/mode/set", payload: p}) }
	preset := func(p string) {
		handleMQTTPresetCommand(nil, fakeMessage{topic: "max/" + dev + "/preset/set", payload: p})
	}
	for _, c := range []struct {
		name string
		do   func()
		want string // payload bytes (mode bits | temperature*2) of the telegrams
	}{
		{"setpoint in auto", func() { status(0, 14); set("15.5") }, "1f"},
		{"setpoint in manual", func() { status(1, 14); set("15.5") }, "5f"},
		{"setpoint, unknown device", func() { set("15.5") }, "5f"},
		{"setpoint in vacation", func() {
			updateDeviceState(dev, decodeThermostatStatus(0x60, []byte{2, 0, 24, 0x9B, 0x1A, 0x20}, true))
			set("15.5")
		}, "5f"},
		{"boost from auto, setpoint", func() { status(0, 14); status(3, 14); set("15.5") }, "5f"},
		{"boost from manual, setpoint", func() { status(1, 14); status(3, 14); set("15.5") }, "5f"},
		{"first heard in a boost, setpoint", func() { status(3, 14); set("15.5") }, "5f"},
		{"boost from auto, comfort", func() {
			status(0, 14)
			status(3, 14)
			cfg := getDeviceConfig(dev)
			cfg.TempsKnown, cfg.ComfortTemp = true, 21
			preset("comfort")
		}, "6a"},
		{"changed setpoint in auto, boost, none", func() { status(0, 9); status(3, 9); preset("none") }, "00"},
		{"manual, boost, none", func() { status(1, 14); status(3, 14); preset("none") }, "5c"},
		{"first heard in a boost, none", func() { status(3, 14); preset("none") }, "5c"},
		{"boost from Home Assistant, setpoint", func() { status(0, 14); preset("boost"); set("15.5") }, "c0 5f"},
		{"boost from Home Assistant, none", func() { status(0, 9); preset("boost"); preset("none") }, "c0 00"},
		{"boost, auto, setpoint", func() { status(0, 14); status(3, 14); mode("auto"); status(0, 14); set("15.5") }, "00 1f"},
		{"boost, heat, setpoint", func() { status(0, 14); status(3, 14); mode("heat"); set("15.5") }, "5c 5f"},
		{"heat and boost without an Ack, status, none", func() { status(0, 14); mode("heat"); mode("boost"); status(3, 14); preset("none") }, "5c c0 00"},
		{"heat and boost, Ack of the boost, none", func() {
			status(0, 14)
			mode("heat")
			mode("boost")
			ackTracker.BindCounter(dev, 0x40, 7)
			ackTracker.ApplySetpointAck(dev, 7)
			preset("none")
		}, "5c c0 00"},
		{"heat and preset boost without an Ack, none", func() { status(0, 14); mode("heat"); preset("boost"); preset("none") }, "5c c0 00"},
		{"heat and setpoint without an Ack", func() { status(0, 14); mode("heat"); set("15.5") }, "5c 1f"},
	} {
		resetTestState()
		initAckTracker()
		handleMQTTProgrammeImport(nil, fakeMessage{topic: "max/" + dev + "/programme/import", payload: `{"wednesday":[{"temp":14,"until":"24:00"}]}`})
		c.do()
		var got []string
		for _, tx := range drainTX() {
			got = append(got, tx[len(tx)-2:])
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: sent %q, want %q", c.name, s, c.want)
		}
		status(3, 14)
		if _, ok := buildAttributes(dev)["mode_before_boost"]; ok {
			t.Errorf("%s: attribute mode_before_boost without the option", c.name)
		}
	}
	resetTestState()
}
