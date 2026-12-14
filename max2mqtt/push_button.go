package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// PushButtonData is the state of a MAX! eco push button (PushButtonState, 0x50)
type PushButtonData struct {
	Button  string `json:"button"`  // comfort | eco: the button pressed last
	Battery string `json:"battery"` // ok | low
	RFError bool   `json:"rf_error"`
}

// TopicFormatEvent carries one message per button press (not retained)
const TopicFormatEvent = "max/%s/event"

// Event types of the Home Assistant event entity
const (
	pushButtonComfort = "comfort"
	pushButtonEco     = "eco"
)

// A push button repeats a message with the same counter when it gets no Ack;
// repeats within this window are processed only once.
const pushButtonRepeatWindow = 10 * time.Second

var (
	pushButtonMu         sync.Mutex
	pushButtonLastCnt    = map[string]int{}
	pushButtonLastTime   = map[string]time.Time{}
	pushButtonDiscovered = map[string]bool{}
)

// decodePushButton decodes the 2-byte PushButtonState payload (FHEM 10_MAX.pm):
// byte 0 bit 6 rferror, bit 7 battery low; byte 1 = 1 comfort (sun) button, 0 eco (moon) button
func decodePushButton(payload []byte) *PushButtonData {
	if len(payload) < 2 {
		return nil
	}
	data := &PushButtonData{Button: pushButtonEco, Battery: "ok"}
	if payload[1] != 0 {
		data.Button = pushButtonComfort
	}
	if payload[0]&0x40 != 0 {
		data.RFError = true
	}
	if payload[0]&0x80 != 0 {
		data.Battery = "low"
	}
	return data
}

// isPushButtonRepeat reports whether the packet repeats one already processed
func isPushButtonRepeat(src string, cnt int, now time.Time) bool {
	pushButtonMu.Lock()
	defer pushButtonMu.Unlock()
	last, ok := pushButtonLastCnt[src]
	repeat := ok && last == cnt && now.Sub(pushButtonLastTime[src]) < pushButtonRepeatWindow
	pushButtonLastCnt[src] = cnt
	pushButtonLastTime[src] = now
	return repeat
}

// handlePushButton publishes a button press as event and the device state (battery, RF error).
// The bridge never sends anything to thermostats because of a press.
func handlePushButton(pkt *MaxPacket) {
	// decode first: a short packet must not record its counter and hide a valid one
	data := decodePushButton(pkt.Payload)
	if data == nil {
		slog.Debug("PushButtonState too short", "src", pkt.SrcAddr, "payload_len", len(pkt.Payload))
		return
	}
	if isPushButtonRepeat(pkt.SrcAddr, pkt.MsgCount, time.Now()) {
		slog.Debug("Ignored repeated PushButtonState", "src", pkt.SrcAddr, "dst", pkt.DstAddr, "cnt", pkt.MsgCount)
		return
	}
	markDeviceType(pkt.SrcAddr, pkt.Type)
	slog.Info("Decoded Push Button", "src", pkt.SrcAddr, "button", data.Button, "battery", data.Battery, "rf_error", data.RFError)

	sendPushButtonDiscovery(pkt.SrcAddr)

	event, _ := json.Marshal(map[string]string{"event_type": data.Button})
	mqttClient.Publish(fmt.Sprintf(TopicFormatEvent, pkt.SrcAddr), 0, false, event).Wait()

	payload, err := json.Marshal(data)
	if err != nil {
		slog.Error("Failed to marshal push button state", "device", pkt.SrcAddr, "error", err)
		return
	}
	mqttClient.Publish(fmt.Sprintf(TopicFormatState, pkt.SrcAddr), 0, true, payload).Wait()
}

// sendPushButtonDiscovery publishes the event entity and the battery and RF error binary sensors (once per run)
func sendPushButtonDiscovery(srcAddr string) {
	pushButtonMu.Lock()
	done := pushButtonDiscovered[srcAddr]
	pushButtonDiscovered[srcAddr] = true
	pushButtonMu.Unlock()
	if done {
		return
	}

	deviceID := "max_" + srcAddr
	deviceInfo := discoveryDeviceInfo(srcAddr)
	stateTopic := fmt.Sprintf(TopicFormatState, srcAddr)

	publishDiscovery(fmt.Sprintf("homeassistant/event/%s_button/config", deviceID), map[string]interface{}{
		"name":         "Button",
		"unique_id":    deviceID + "_button",
		"device_class": "button",
		"event_types":  []string{pushButtonComfort, pushButtonEco},
		"state_topic":  fmt.Sprintf(TopicFormatEvent, srcAddr),
		"device":       deviceInfo,
	})

	sensors := []struct {
		suffix string
		cfg    map[string]interface{}
	}{
		{"battery", map[string]interface{}{
			"name":           "Battery",
			"device_class":   "battery",
			"value_template": "{{ 'ON' if value_json.get('battery') == 'low' else 'OFF' }}",
		}},
		{"rf_error", map[string]interface{}{
			"name":            "RF Error",
			"device_class":    "problem",
			"entity_category": "diagnostic",
			"value_template":  "{{ 'ON' if value_json.get('rf_error') else 'OFF' }}",
		}},
	}
	for _, s := range sensors {
		s.cfg["unique_id"] = deviceID + "_" + s.suffix
		s.cfg["state_topic"] = stateTopic
		s.cfg["device"] = deviceInfo
		publishDiscovery(fmt.Sprintf("homeassistant/binary_sensor/%s_%s/config", deviceID, s.suffix), s.cfg)
	}
	publishButtonDiscovery(srcAddr, "forget", "Forget Device", "mdi:delete-forever",
		fmt.Sprintf("max/%s/forget/set", srcAddr))
}

// resendContactDiscovery lets the next message of each shutter contact and push button publish its
// discovery again. Called on every MQTT (re)connect: a QoS 0 discovery sent while the client was
// reconnecting is dropped without an error. The devices stay known through their device config.
func resendContactDiscovery() {
	shutterMu.Lock()
	shutterDiscovered = map[string]bool{}
	shutterMu.Unlock()
	pushButtonMu.Lock()
	pushButtonDiscovered = map[string]bool{}
	pushButtonMu.Unlock()
}
