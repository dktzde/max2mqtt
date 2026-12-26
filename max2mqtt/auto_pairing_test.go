package main

import (
	"strings"
	"testing"
	"time"
)

// setupPairing gives the test a gateway, the option value, a closed pairing window and records what
// would run after a delay (time sync, week profile) instead of starting timers
func setupPairing(t *testing.T, option string) *[]func() {
	t.Helper()
	setupAckCounterTest(t)
	resetKnownDevices(t)
	resetIdentities(t)
	resetProgrammeStatus(t)
	resetDayGroups(t)
	oldOption, oldUntil, oldRun := config.AutoPairing, pairingUntil, runAfter
	config.AutoPairing, pairingUntil = option, time.Time{}
	later := &[]func(){}
	runAfter = func(d time.Duration, f func()) {
		if d == pairResendDelay {
			*later = append(*later, f)
		}
	}
	openPairings = map[string]*openPairing{}
	t.Cleanup(func() {
		config.AutoPairing, pairingUntil, runAfter = oldOption, oldUntil, oldRun
		openPairings = map[string]*openPairing{}
	})
	return later
}

func pairPing(src, dst string) {
	handleSerialMessage("Z17000400" + src + dst + "001401FF49484130303030303030")
}

func makeKnown(id string) {
	stateMutex.Lock()
	stateCache[id] = &MaxDeviceData{Mode: "auto"}
	stateMutex.Unlock()
}

func TestAutoPairingAnswers(t *testing.T) {
	for _, c := range []struct {
		option, dst   string
		known, window bool
		want          bool
	}{
		{"off", broadcastAddr, true, false, false},
		{"off", broadcastAddr, false, false, false},
		{"off", ackTestGateway, true, false, false},
		{"off", broadcastAddr, false, true, true},
		{"known", broadcastAddr, true, false, true},
		{"known", broadcastAddr, false, false, false},
		{"known", broadcastAddr, false, true, true},
		{"known", ackTestGateway, false, false, true},
		{"known", ackTestOther, true, false, false},
		{"all", broadcastAddr, true, false, true},
		{"all", broadcastAddr, false, false, true},
		{"all", ackTestGateway, false, false, true},
		{"all", ackTestOther, true, false, false},
	} {
		setupPairing(t, c.option)
		if c.known {
			makeKnown(ackTestDevice)
		}
		if c.window {
			pairingUntil = time.Now().Add(time.Minute)
		}
		pairPing(ackTestDevice, c.dst)
		tx := drainTX()
		if got := len(tx) == 1 && strings.HasPrefix(tx[0][6:], "0001"); got != c.want || len(tx) > 1 {
			t.Errorf("%+v: sent %v", c, tx)
		}
	}
}

func TestInvalidAutoPairingIsOff(t *testing.T) {
	old := config.AutoPairing
	t.Cleanup(func() { config.AutoPairing = old })
	for in, want := range map[string]string{"": "off", "yes": "off", "off": "off", "known": "known", "all": "all"} {
		config.AutoPairing = in
		if checkAutoPairing(); config.AutoPairing != want {
			t.Errorf("%q became %q, want %q", in, config.AutoPairing, want)
		}
	}
}

var pairTestDays = map[int][]ProgrammeSlot{
	0: {{Temp: 18, Until: "24:00"}},
	1: {{Temp: 18, Until: "24:00"}},
	2: {{Temp: 16, Until: "07:00"}, {Temp: 14, Until: "24:00"}},
}

// pairAndAck lets the device pair after a reset and acknowledge the PairPong
func pairAndAck(t *testing.T) {
	t.Helper()
	pairPing(ackTestDevice, broadcastAddr)
	receiveShortAck(ackTestDevice, ackTestGateway, sentCounter(t))
}

func TestWeekProfileSentAfterPairing(t *testing.T) {
	later := setupPairing(t, autoPairingKnown)
	setProgramme(ackTestDevice, pairTestDays, false)
	updateDeviceGroupID(ackTestDevice, 5)
	pairPing(ackTestDevice, broadcastAddr)
	cnt := sentCounter(t)
	receiveShortAck(ackTestDevice, ackTestGateway, cnt+1)
	receiveShortAck(ackTestDevice, ackTestOther, cnt)
	if len(*later) != 0 {
		t.Fatal("week profile scheduled without the Ack of the PairPong")
	}
	if getDeviceGroupID(ackTestDevice) != 5 {
		t.Fatal("group cleared before the device was paired")
	}
	receiveShortAck(ackTestDevice, ackTestGateway, cnt)
	receiveShortAck(ackTestDevice, ackTestGateway, cnt)
	if len(*later) != 1 {
		t.Fatalf("week profile scheduled %d times, want once", len(*later))
	}
	if getDeviceGroupID(ackTestDevice) != 0 {
		t.Fatal("group of a reset device kept")
	}
	(*later)[0]()
	tx := drainTX()
	if len(tx) != 2 { // weekend as day group 7, Monday
		t.Fatalf("sent %v, want two telegrams", tx)
	}
	for i, day := range []string{"07", "02"} {
		if tx[i][6:10] != "0010" || !strings.HasPrefix(payloadOf(tx[i]), day) || tx[i][22:24] != "00" {
			t.Errorf("telegram %d: %s, want week profile for day %s to group 0", i, tx[i], day)
		}
	}
}

func TestEarlierPairPongMayBeAcked(t *testing.T) {
	later := setupPairing(t, autoPairingAll)
	pairPing(ackTestDevice, broadcastAddr)
	first := sentCounter(t)
	pairPing(ackTestDevice, broadcastAddr)
	receiveShortAck(ackTestDevice, ackTestGateway, first)
	if len(*later) != 1 {
		t.Fatal("Ack of the first PairPong ignored")
	}
}

func TestLateAckIsNotAPairing(t *testing.T) {
	later := setupPairing(t, autoPairingAll)
	pairPing(ackTestDevice, broadcastAddr)
	cnt := sentCounter(t)
	openPairings[ackTestDevice].last = time.Now().Add(-2 * pairAckTimeout)
	receiveShortAck(ackTestDevice, ackTestGateway, cnt)
	if len(*later) != 0 {
		t.Fatal("late Ack with the same counter taken for the PairPong's")
	}
}

func TestPairingWithoutResetKeepsGroup(t *testing.T) {
	later := setupPairing(t, autoPairingKnown)
	updateDeviceGroupID(ackTestDevice, 5)
	pairPing(ackTestDevice, ackTestGateway)
	receiveShortAck(ackTestDevice, ackTestGateway, sentCounter(t))
	if len(*later) != 1 || getDeviceGroupID(ackTestDevice) != 5 {
		t.Fatalf("scheduled %d, group %d; want 1 and 5", len(*later), getDeviceGroupID(ackTestDevice))
	}
}

func TestOffSendsNoWeekProfileAfterPairing(t *testing.T) {
	later := setupPairing(t, autoPairingOff)
	setProgramme(ackTestDevice, pairTestDays, false)
	updateDeviceGroupID(ackTestDevice, 5)
	pairingUntil = time.Now().Add(time.Minute)
	pairAndAck(t)
	if len(*later) != 0 || getDeviceGroupID(ackTestDevice) != 5 {
		t.Fatal("auto_pairing off changed what happens after pairing")
	}
}

func TestNoStoredWeekProfileSendsNothing(t *testing.T) {
	later := setupPairing(t, autoPairingAll)
	pairAndAck(t)
	(*later)[0]()
	if tx := drainTX(); len(tx) != 0 {
		t.Fatalf("sent %v without a stored week profile", tx)
	}
}

// Without an Ack the stored days must survive, so the next pairing can send them
func TestUnackedWeekProfileAfterPairingIsKept(t *testing.T) {
	setBulkAck(t, 20*time.Millisecond, 1)
	recordNotifications(t, time.Minute)
	credits, _, start := startTxTest(t, time.Minute)
	resetProgrammeStatus(t)
	resetDayGroups(t)
	fc := mqttClient.(*fakeMQTT)
	credits.Store(900)
	start()
	setProgramme(ackTestDevice, map[int][]ProgrammeSlot{2: pairTestDays[2]}, false)
	resendProgramme(ackTestDevice)
	waitStatus(t, fc, ackTestDevice, "monday", statusNotAcknowledged)
	deadline := time.Now().Add(2 * time.Second)
	for {
		programmeMu.Lock()
		kept, unsure := len(programmes[ackTestDevice]["monday"]) == 2, programmeUnsure[ackTestDevice]["monday"]
		programmeMu.Unlock()
		if !kept {
			t.Fatal("stored day lost")
		}
		if unsure {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("day not marked as unsure: setting it again would be skipped")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func storedDay(id, day string) ([]ProgrammeSlot, bool) {
	programmeMu.Lock()
	defer programmeMu.Unlock()
	return programmes[id][day], programmeUnsure[id][day]
}

// A transfer that fails late must not touch a day the user has set again since
func TestFailedTransferKeepsNewerDay(t *testing.T) {
	setupPairing(t, autoPairingKnown)
	recordNotifications(t, time.Minute)
	newer := []ProgrammeSlot{{Temp: 20, Until: "24:00"}}
	for _, keep := range []bool{false, true} {
		setProgramme(ackTestDevice, map[int][]ProgrammeSlot{2: newer}, false)
		weekProfileDaysUnacked(ackTestDevice, "monday", []int{2}, pairTestDays[2], false, keep)
		if slots, unsure := storedDay(ackTestDevice, "monday"); !slotsEqual(slots, newer) || unsure {
			t.Errorf("keep %v: monday %v, unsure %v", keep, slots, unsure)
		}
	}
}

// The Ack of a transfer queued before Forget Device must not bring the attributes back
func TestAckAfterForgetPublishesNothing(t *testing.T) {
	setBulkAck(t, 2*time.Second, 1)
	credits, sent, start := startTxTest(t, time.Minute)
	resetProgrammeStatus(t)
	resetDayGroups(t)
	fc := mqttClient.(*fakeMQTT)
	credits.Store(900)
	setProgramme(ackTestDevice, map[int][]ProgrammeSlot{2: pairTestDays[2]}, false)
	resendProgramme(ackTestDevice)
	forgetDeviceCaches(ackTestDevice)
	fc.Publish("max/"+ackTestDevice+"/attributes", 1, true, "")
	acked := make(chan struct{})
	txMgr.EnqueueBulkAcked(ackTestDevice, "ZsNEXT", "next", 0, nil, nil) // sent once the first is done
	start()
	go func() {
		defer close(acked)
		txMgr.AckReceived(ackTestDevice, parseCnt(t, <-sent))
		<-sent
	}()
	select {
	case <-acked:
	case <-time.After(5 * time.Second):
		t.Fatal("telegrams not sent")
	}
	if a := fc.get("max/" + ackTestDevice + "/attributes"); a != "" || programmeStatusOf(ackTestDevice) != nil {
		t.Fatalf("forgotten device is back: %s", a)
	}
}

// A resend the full queue refuses must stay unsure, so setting the same days again sends them
func TestResendWithFullQueueStaysUnsure(t *testing.T) {
	setupPairing(t, autoPairingKnown)
	recordNotifications(t, time.Minute)
	txMgr = &TransmissionManager{bulkQueue: make(chan QueuedCommand)} // no reader: full
	t.Cleanup(func() { txMgr = nil })
	setProgramme(ackTestDevice, map[int][]ProgrammeSlot{2: pairTestDays[2]}, false)
	resendProgramme(ackTestDevice)
	if slots, unsure := storedDay(ackTestDevice, "monday"); len(slots) != 2 || !unsure {
		t.Fatalf("monday %v, unsure %v; want stored and unsure", slots, unsure)
	}
	if st := programmeStatusOf(ackTestDevice)["monday"].State; st != statusNotAcknowledged {
		t.Fatalf("status %q", st)
	}
}

func TestExpiredPairingsAreDropped(t *testing.T) {
	setupPairing(t, autoPairingAll)
	pairPing(ackTestOther, broadcastAddr)
	openPairings[ackTestOther].last = time.Now().Add(-2 * pairAckTimeout)
	pairPing(ackTestDevice, broadcastAddr)
	if len(openPairings) != 1 || openPairings[ackTestDevice] == nil {
		t.Fatalf("open pairings %v", openPairings)
	}
}
