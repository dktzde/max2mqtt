package main

import (
	"encoding/json"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// retainFakeMQTT records the retained flag of each topic's last message
type retainFakeMQTT struct {
	*fakeMQTT
	retained map[string]bool
	count    map[string]int
}

func (f *retainFakeMQTT) Publish(topic string, qos byte, retained bool, payload interface{}) mqtt.Token {
	f.mu.Lock()
	f.retained[topic] = retained
	f.count[topic]++
	f.mu.Unlock()
	return f.fakeMQTT.Publish(topic, qos, retained, payload)
}

func setupPushButtonTest(t *testing.T) *retainFakeMQTT {
	t.Helper()
	setupAckCounterTest(t)
	resetKnownDevices(t)
	fc := &retainFakeMQTT{fakeMQTT: mqttClient.(*fakeMQTT), retained: map[string]bool{}, count: map[string]int{}}
	mqttClient = fc
	pushButtonMu.Lock()
	oldDisc, oldCnt, oldTime := pushButtonDiscovered, pushButtonLastCnt, pushButtonLastTime
	pushButtonDiscovered, pushButtonLastCnt, pushButtonLastTime = map[string]bool{}, map[string]int{}, map[string]time.Time{}
	pushButtonMu.Unlock()
	t.Cleanup(func() {
		pushButtonMu.Lock()
		pushButtonDiscovered, pushButtonLastCnt, pushButtonLastTime = oldDisc, oldCnt, oldTime
		pushButtonMu.Unlock()
	})
	return fc
}

// pushButtonState builds a PushButtonState (0x50) line: status byte, then 1 comfort / 0 eco
func pushButtonState(cnt, src, dst, status, button string) string {
	return "Z0C" + cnt + "0250" + src + dst + "00" + status + button
}

func TestDecodePushButton(t *testing.T) {
	cases := []struct {
		payload []byte
		button  string
		battery string
		rf      bool
	}{
		{[]byte{0x00, 0x01}, "comfort", "ok", false},
		{[]byte{0x00, 0x00}, "eco", "ok", false},
		{[]byte{0x10, 0x00}, "eco", "ok", false},
		{[]byte{0x80, 0x01}, "comfort", "low", false},
		{[]byte{0x40, 0x00}, "eco", "ok", true},
	}
	for _, c := range cases {
		d := decodePushButton(c.payload)
		if d == nil || d.Button != c.button || d.Battery != c.battery || d.RFError != c.rf {
			t.Errorf("% X: got %+v, want button=%s battery=%s rf=%v", c.payload, d, c.button, c.battery, c.rf)
		}
	}
	if decodePushButton([]byte{0x00}) != nil {
		t.Error("1-byte payload should return nil")
	}
}

func TestPushButtonRepeat(t *testing.T) {
	setupPushButtonTest(t)
	now := time.Now()
	if isPushButtonRepeat("AAAAAA", 5, now) {
		t.Error("first message is no repeat")
	}
	if !isPushButtonRepeat("AAAAAA", 5, now.Add(time.Second)) {
		t.Error("same counter within window is a repeat")
	}
	if isPushButtonRepeat("AAAAAA", 6, now.Add(2*time.Second)) {
		t.Error("new counter is no repeat")
	}
	if isPushButtonRepeat("AAAAAA", 6, now.Add(time.Minute)) {
		t.Error("same counter after the window is no repeat")
	}
}

func TestPushButtonPressPublishesEvent(t *testing.T) {
	fc := setupPushButtonTest(t)
	eventTopic := "max/" + ackTestDevice + "/event"
	stateTopic := "max/" + ackTestDevice + "/state"

	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))

	var ev map[string]string
	if err := json.Unmarshal([]byte(fc.get(eventTopic)), &ev); err != nil || ev["event_type"] != "eco" {
		t.Fatalf("event = %q, want event_type eco", fc.get(eventTopic))
	}
	if fc.retained[eventTopic] {
		t.Error("event must not be retained (Home Assistant would fire it again on reconnect)")
	}
	var st PushButtonData
	if err := json.Unmarshal([]byte(fc.get(stateTopic)), &st); err != nil || st.Button != "eco" || st.Battery != "ok" || st.RFError {
		t.Fatalf("state = %q", fc.get(stateTopic))
	}
	if !fc.retained[stateTopic] {
		t.Error("state must be retained")
	}

	// discovery: event entity with both event types, battery and RF error, no climate
	var disc map[string]interface{}
	if err := json.Unmarshal([]byte(fc.get("homeassistant/event/max_"+ackTestDevice+"_button/config")), &disc); err != nil {
		t.Fatal("no event discovery")
	}
	if disc["state_topic"] != eventTopic || len(disc["event_types"].([]interface{})) != 2 {
		t.Errorf("event discovery = %v", disc)
	}
	if disc["device"].(map[string]interface{})["model"] != "MAX! Eco Switch" {
		t.Errorf("model = %v", disc["device"])
	}
	for _, s := range []string{"battery", "rf_error"} {
		if fc.get("homeassistant/binary_sensor/max_"+ackTestDevice+"_"+s+"/config") == "" {
			t.Errorf("no %s discovery", s)
		}
	}
	if fc.get("homeassistant/climate/max_"+ackTestDevice+"/config") != "" || known(ackTestDevice) {
		t.Error("push button must not get a climate entity")
	}

	// a repeat (same counter) is not a second press; the other button is
	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))
	if fc.count[eventTopic] != 1 {
		t.Fatalf("repeat published an event, events = %d", fc.count[eventTopic])
	}
	handleSerialMessage(pushButtonState("02", ackTestDevice, ackTestGateway, "10", "01"))
	if fc.count[eventTopic] != 2 || fc.get(eventTopic) != `{"event_type":"comfort"}` {
		t.Fatalf("second press: events = %d, last = %q", fc.count[eventTopic], fc.get(eventTopic))
	}
}

// A press never sends anything to the thermostats
func TestPushButtonSendsNothing(t *testing.T) {
	setupPushButtonTest(t)
	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))
	select {
	case cmd := <-serialWrite:
		t.Fatalf("push button press sent %q", cmd)
	default:
	}
}

// Before pairing the button sends to the broadcast address: ignored like other unknown devices
func TestUnpairedPushButtonIgnored(t *testing.T) {
	fc := setupPushButtonTest(t)
	handleSerialMessage(pushButtonState("01", ackTestDevice, "000000", "00", "01"))
	if fc.get("max/"+ackTestDevice+"/event") != "" || isKnownDevice(ackTestDevice) {
		t.Fatal("unpaired push button created")
	}
	markPaired(ackTestDevice)
	handleSerialMessage(pushButtonState("02", ackTestDevice, "000000", "00", "01"))
	if fc.get("max/"+ackTestDevice+"/event") == "" {
		t.Fatal("paired push button not handled")
	}
}

// After a restart the device type is known from devices.json, so it keeps its model
func TestPushButtonTypeIsStored(t *testing.T) {
	setupPushButtonTest(t)
	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))
	cfg := getDeviceConfig(ackTestDevice)
	configMutex.RLock()
	defer configMutex.RUnlock()
	if !cfg.IsPushButton || cfg.IsRadiator || cfg.IsWall || cfg.IsShutter {
		t.Fatalf("device type = %+v", cfg)
	}
}

func TestForgetPushButton(t *testing.T) {
	setupPushButtonTest(t)
	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))
	forgetDeviceCaches(ackTestDevice)
	pushButtonMu.Lock()
	_, disc := pushButtonDiscovered[ackTestDevice]
	_, cnt := pushButtonLastCnt[ackTestDevice]
	pushButtonMu.Unlock()
	if disc || cnt || isKnownDevice(ackTestDevice) {
		t.Fatal("push button still known after forget")
	}
}

// A too short packet must not hide a valid one with the same counter
func TestShortPushButtonPacketDoesNotHideValidOne(t *testing.T) {
	fc := setupPushButtonTest(t)
	handleSerialMessage("Z0B010250" + ackTestDevice + ackTestGateway + "00" + "00")
	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "01"))
	if fc.get("max/"+ackTestDevice+"/event") != `{"event_type":"comfort"}` {
		t.Fatalf("valid packet after a short one was dropped, event = %q", fc.get("max/"+ackTestDevice+"/event"))
	}
}

// After an MQTT reconnect the next press publishes the discovery again; the button stays known
func TestPushButtonDiscoveryResentAfterReconnect(t *testing.T) {
	fc := setupPushButtonTest(t)
	shutterMu.Lock()
	oldShutter := shutterDiscovered
	shutterMu.Unlock()
	t.Cleanup(func() { shutterMu.Lock(); shutterDiscovered = oldShutter; shutterMu.Unlock() })
	topic := "homeassistant/event/max_" + ackTestDevice + "_button/config"

	handleSerialMessage(pushButtonState("01", ackTestDevice, ackTestGateway, "10", "00"))
	if fc.count[topic] != 1 {
		t.Fatalf("discovery published %d times", fc.count[topic])
	}
	handleSerialMessage(pushButtonState("02", ackTestDevice, ackTestGateway, "10", "00"))
	if fc.count[topic] != 1 {
		t.Fatal("discovery published again without reconnect")
	}
	resendContactDiscovery()
	if !isKnownDevice(ackTestDevice) {
		t.Fatal("button unknown after reconnect")
	}
	handleSerialMessage(pushButtonState("03", ackTestDevice, "000000", "10", "00"))
	if fc.count[topic] != 2 {
		t.Fatalf("discovery not published again after reconnect (%d)", fc.count[topic])
	}
}
