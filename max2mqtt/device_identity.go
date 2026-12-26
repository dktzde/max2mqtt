package main

import (
	"fmt"
	"log/slog"
	"sync"
)

// DeviceIdentity is what a device tells about itself in a PairPing, the only telegram that carries
// it. It cannot be asked for, so it is kept in devices.json.
type DeviceIdentity struct {
	Firmware string `json:"firmware"`
	Serial   string `json:"serial,omitempty"`
}

var (
	identityMu sync.Mutex
	identities = map[string]DeviceIdentity{}
)

// decodeIdentity decodes the PairPing payload (FHEM 14_CUL_MAX.pm): firmware (high and low nibble),
// device type, test result, serial number (10 characters)
func decodeIdentity(payload []byte) (DeviceIdentity, bool) {
	if len(payload) != 13 {
		return DeviceIdentity{}, false
	}
	id := DeviceIdentity{Firmware: fmt.Sprintf("%d.%d", payload[0]>>4, payload[0]&0x0F)}
	for _, c := range payload[3:] {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return id, true // firmware only
		}
	}
	id.Serial = string(payload[3:])
	return id, true
}

func deviceIdentity(deviceID string) (DeviceIdentity, bool) {
	identityMu.Lock()
	defer identityMu.Unlock()
	id, ok := identities[deviceID]
	return id, ok
}

// rememberIdentity stores the identity from a PairPing of a known (or just paired) device and shows
// it: in the attributes at once, on the device page with the next discovery
func rememberIdentity(pkt *MaxPacket) {
	id, ok := decodeIdentity(pkt.Payload)
	if !ok {
		return
	}
	// checked under the lock: Forget Device deletes the identity after everything that makes the
	// device known, so it cannot come back
	identityMu.Lock()
	if !isKnownDevice(pkt.SrcAddr) {
		identityMu.Unlock()
		return
	}
	changed := identities[pkt.SrcAddr] != id
	identities[pkt.SrcAddr] = id
	identityMu.Unlock()
	if !changed {
		return
	}
	slog.Info("Device firmware", "device", pkt.SrcAddr, "firmware", id.Firmware)
	// window contacts and push buttons publish their discovery only once: again with the next message
	shutterMu.Lock()
	if shutterDiscovered[pkt.SrcAddr] {
		shutterDiscovered[pkt.SrcAddr] = false
	}
	shutterMu.Unlock()
	pushButtonMu.Lock()
	if pushButtonDiscovered[pkt.SrcAddr] {
		pushButtonDiscovered[pkt.SrcAddr] = false
	}
	pushButtonMu.Unlock()
	stateMutex.RLock()
	_, hasClimate := stateCache[pkt.SrcAddr]
	stateMutex.RUnlock()
	if hasClimate {
		publishAttributes(pkt.SrcAddr)
	}
}
