package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func resetIdentities(t *testing.T) {
	t.Helper()
	clearAll := func() {
		identityMu.Lock()
		identities = map[string]DeviceIdentity{}
		identityMu.Unlock()
	}
	clearAll()
	t.Cleanup(clearAll)
}

func TestDecodeIdentity(t *testing.T) {
	for _, c := range []struct {
		payload string
		want    DeviceIdentity
		ok      bool
	}{
		{"\x14\x01\xFFABC0123456", DeviceIdentity{"1.4", "ABC0123456"}, true},
		{"\x10\x03\x00ABC\x00123456", DeviceIdentity{"1.0", ""}, true},
		{"\x14\x01\xFFABC", DeviceIdentity{}, false},
	} {
		if got, ok := decodeIdentity([]byte(c.payload)); got != c.want || ok != c.ok {
			t.Errorf("%q: %+v %v, want %+v %v", c.payload, got, ok, c.want, c.ok)
		}
	}
}

func TestFirmwareShownAndKept(t *testing.T) {
	setupPairing(t, autoPairingOff)
	resetIdentities(t)
	fc := mqttClient.(*fakeMQTT)

	pairPing(ackTestDevice, broadcastAddr)
	if _, ok := deviceIdentity(ackTestDevice); ok {
		t.Fatal("identity of an unknown device stored")
	}
	makeKnown(ackTestDevice)
	pairPing(ackTestDevice, broadcastAddr) // not answered, but the device is known
	var attrs map[string]interface{}
	if err := json.Unmarshal([]byte(fc.get("max/"+ackTestDevice+"/attributes")), &attrs); err != nil || attrs["firmware"] != "1.4" || attrs["serial"] != "IHA0000000" {
		t.Fatalf("attributes %v (%v), want firmware 1.4 and the serial number", attrs, err)
	}
	if info := discoveryDeviceInfo(ackTestDevice); info["sw_version"] != "1.4" || info["serial_number"] != "IHA0000000" {
		t.Fatalf("device info %v", info)
	}

	oldFile, oldSaved := deviceDataFile, lastSaved
	deviceDataFile, lastSaved = filepath.Join(t.TempDir(), "devices.json"), nil
	t.Cleanup(func() { deviceDataFile, lastSaved = oldFile, oldSaved })
	if err := saveDeviceDataErr(); err != nil {
		t.Fatal(err)
	}
	forgetDeviceCaches(ackTestDevice)
	if _, ok := deviceIdentity(ackTestDevice); ok {
		t.Fatal("identity kept after Forget Device")
	}
	if _, ok := discoveryDeviceInfo(ackTestDevice)["sw_version"]; ok {
		t.Fatal("device info with a firmware that is not known")
	}
	loadDeviceData()
	if id, _ := deviceIdentity(ackTestDevice); id.Firmware != "1.4" {
		t.Fatalf("after a restart %+v, want firmware 1.4", id)
	}
}

func TestContactDiscoveryRepeatedForFirmware(t *testing.T) {
	setupPairing(t, autoPairingKnown)
	resetIdentities(t)
	shutterMu.Lock()
	shutterDiscovered[ackTestDevice] = true
	shutterMu.Unlock()
	t.Cleanup(func() {
		shutterMu.Lock()
		delete(shutterDiscovered, ackTestDevice)
		shutterMu.Unlock()
	})
	pairPing(ackTestDevice, broadcastAddr)
	shutterMu.Lock()
	defer shutterMu.Unlock()
	if shutterDiscovered[ackTestDevice] {
		t.Fatal("window contact does not publish its discovery again")
	}
}

// Paired, but nothing heard since: still a known device after a restart
func TestPairedDeviceStaysKnownAfterRestart(t *testing.T) {
	setupPairing(t, autoPairingAll)
	oldFile, oldSaved := deviceDataFile, lastSaved
	deviceDataFile, lastSaved = filepath.Join(t.TempDir(), "devices.json"), nil
	t.Cleanup(func() { deviceDataFile, lastSaved = oldFile, oldSaved })
	pairPing(ackTestDevice, broadcastAddr)
	if err := saveDeviceDataErr(); err != nil {
		t.Fatal(err)
	}
	forgetDeviceCaches(ackTestDevice)
	if isKnownDevice(ackTestDevice) {
		t.Fatal("device still known without the file")
	}
	loadDeviceData()
	if !isKnownDevice(ackTestDevice) {
		t.Fatal("paired device unknown after a restart")
	}
}
