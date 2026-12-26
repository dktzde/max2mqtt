package main

import (
	"log/slog"
	"sync"
	"time"
)

// Automatic pairing (option auto_pairing). A device that looks for a gateway sends PairPing:
//   - to the broadcast address 000000 after a factory reset (or when it was never paired), or
//   - to the gateway it was paired with last, after a battery change or when pairing is started again
//     without a reset.
//
// "off" answers only while the pairing window is open (max/bridge/pair). "known" also answers devices
// the bridge already knows, and devices that ask for this gateway, at any time; FHEM does the same
// (14_CUL_MAX.pm, PairPing). "all" also answers devices the bridge does not know. A device that asks
// for another gateway is never answered automatically: it would not accept this one without a reset.
//
// Pairing after a factory reset leaves the device with its default week profile and without a room
// (group). With "known" and "all" the bridge therefore sends the stored week profile again once the
// device acknowledged the PairPong.
const (
	autoPairingOff   = "off"
	autoPairingKnown = "known"
	autoPairingAll   = "all"
)

const broadcastAddr = "000000"

// The time sync goes out after the PairPong, the week profile after it
const (
	pairTimeSyncDelay = 2 * time.Second
	pairResendDelay   = 4 * time.Second
)

// runAfter starts f in the background after d (replaced in tests)
var runAfter = func(d time.Duration, f func()) { time.AfterFunc(d, f) }

// pairAckTimeout: message counters repeat after 255 telegrams, so a late Ack may belong to another one
const pairAckTimeout = time.Minute

// openPairing is a PairPong the device has not acknowledged yet. A device repeats its PairPing about
// every 5 s and may acknowledge an earlier PairPong, so all their message counters are kept.
type openPairing struct {
	counters map[int]bool
	reset    bool // the device asked with the broadcast address: factory settings
	last     time.Time
}

var (
	openPairingsMu sync.Mutex
	openPairings   = map[string]*openPairing{}
)

// checkAutoPairing replaces an unknown value of the option by "off"
func checkAutoPairing() {
	switch config.AutoPairing {
	case autoPairingOff, autoPairingKnown, autoPairingAll:
	default:
		slog.Warn("Invalid auto_pairing, using off", "value", config.AutoPairing)
		config.AutoPairing = autoPairingOff
	}
}

func autoPairingEnabled() bool {
	return config.AutoPairing == autoPairingKnown || config.AutoPairing == autoPairingAll
}

// autoPairingAccepts reports whether a PairPing is answered without an open pairing window
func autoPairingAccepts(pkt *MaxPacket) bool {
	if !autoPairingEnabled() {
		return false
	}
	switch pkt.DstAddr {
	case gatewayAddrHex():
		return true
	case broadcastAddr:
		return config.AutoPairing == autoPairingAll || isKnownDevice(pkt.SrcAddr)
	}
	return false
}

// handlePairPing answers a device that looks for a gateway, or logs why not
func handlePairPing(pkt *MaxPacket) {
	defer rememberIdentity(pkt) // after the answer, which makes a new device known
	windowOpen := time.Now().Before(pairingUntil)
	switch {
	case windowOpen:
		slog.Info("Received PairPing while in pairing mode. Sending PairPong...", "src", pkt.SrcAddr)
	case autoPairingAccepts(pkt):
		slog.Info("Received PairPing, pairing automatically. Sending PairPong...", "src", pkt.SrcAddr, "auto_pairing", config.AutoPairing)
	case autoPairingEnabled():
		slog.Info("Received PairPing, not answered (unknown device or another gateway wanted); open the pairing window to pair it",
			"src", pkt.SrcAddr, "dst", pkt.DstAddr, "auto_pairing", config.AutoPairing)
		return
	default:
		slog.Debug("Received PairPing but pairing mode is not active.", "src", pkt.SrcAddr)
		return
	}
	cnt, ok := sendPairPong(pkt.SrcAddr)
	if !ok || !autoPairingEnabled() {
		return
	}
	openPairingsMu.Lock()
	defer openPairingsMu.Unlock()
	for id, p := range openPairings {
		if time.Since(p.last) > pairAckTimeout {
			delete(openPairings, id)
		}
	}
	p := openPairings[pkt.SrcAddr]
	if p == nil {
		p = &openPairing{counters: map[int]bool{}}
		openPairings[pkt.SrcAddr] = p
	}
	p.counters[cnt] = true
	p.reset = pkt.DstAddr == broadcastAddr
	p.last = time.Now()
}

// pairingAcked is called for every Ack a device sends to the gateway. The Ack of a PairPong means the
// device is paired: only then it accepts the week profile.
func pairingAcked(deviceID string, cnt int) {
	openPairingsMu.Lock()
	p := openPairings[deviceID]
	if p == nil || !p.counters[cnt] || time.Since(p.last) > pairAckTimeout {
		openPairingsMu.Unlock()
		return
	}
	delete(openPairings, deviceID)
	openPairingsMu.Unlock()

	slog.Info("Device paired", "device", deviceID, "after_reset", p.reset)
	if p.reset {
		// a telegram for the old room would not match the device any more
		clearDeviceGroupID(deviceID)
	}
	runAfter(pairResendDelay, func() { resendProgramme(deviceID) })
}
