package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Week profile (ConfigWeekProfile 0x10): per day up to 13 control points "temperature until time".
// MAX! devices cannot be asked for their week profile, so the bridge keeps the last one it sent
// (or one imported with max/<id>/programme/import) and publishes it:
//   - max/<id>/programme: whole week as JSON in MAX! Cube format {"monday":[{"temp":18,"until":"07:00"},...],...}
//   - max/<id>/week_profile/<day>: one day in FHEM syntax "17,06:00,21,22:00,17" (text entity per day)
//
// Inputs:
//   - max/<id>/week_profile/<day>/set: one day in FHEM syntax (last temperature until 24:00)
//   - max/<id>/programme/set: {"day":"monday","slots":[{"temp":..,"until":"HH:MM"},...]} (like the
//     MAX! Cube integration's set_programme service) or the whole week in Cube format
//   - max/<id>/programme/import: whole or part of the week in Cube format, stored only (nothing sent)
//   - max/<id>/week_profile/set: {"Mon":{"time":["06:00","24:00"],"temp":[17,21]}} (older JSON format)
// Unchanged days are not sent again.

// WeekDayProfile matches FHEM/weekprofile JSON style:
// {"time":["06:00","22:00"],"temp":[20.0,17.0]}
type WeekDayProfile struct {
	Time []string  `json:"time"`
	Temp []float64 `json:"temp"`
}

// WeekProfileMQTT is a map of day name -> profile (Mon..Sun or Sat..Fri).
type WeekProfileMQTT map[string]WeekDayProfile

// ProgrammeSlot is one control point: temperature until a time of day (MAX! Cube format)
type ProgrammeSlot struct {
	Temp  float64 `json:"temp"`
	Until string  `json:"until"`
}

// Programme is a week profile in MAX! Cube format, keyed by lower-case English day names
type Programme map[string][]ProgrammeSlot

// weekDays in MAX! order: the index is the day number used in ConfigWeekProfile
var weekDays = []string{"saturday", "sunday", "monday", "tuesday", "wednesday", "thursday", "friday"}

const maxControlPoints = 13

var (
	programmeMu sync.Mutex
	programmes  = map[string]Programme{}
	// programmeUnsure holds the days loaded from the file whose transfer was not acknowledged before
	// the restart: the device may still have the old points. Guarded by programmeMu.
	programmeUnsure = map[string]map[string]bool{}

	// programmeSendMu keeps "store or read the days" and "queue their telegrams" together, so a
	// profile sent again after pairing cannot be queued behind a newer one from the user. The
	// callbacks of a transfer must not take it: a full queue calls them while it is held.
	programmeSendMu sync.Mutex
)

// dayIndex accepts "Mon", "mon", "monday", "Monday" and returns the MAX! day number
func dayIndex(name string) (int, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	for i, d := range weekDays {
		if n == d || (len(n) == 3 && strings.HasPrefix(d, n)) {
			return i, true
		}
	}
	return 0, false
}

// normalizeSlots checks a day: 1-13 points, temperatures 4.5-30.5 in steps of 0.5, times in
// steps of 5 minutes and rising, the last one 24:00. Times are returned as "HH:MM".
func normalizeSlots(slots []ProgrammeSlot) ([]ProgrammeSlot, error) {
	if len(slots) == 0 || len(slots) > maxControlPoints {
		return nil, fmt.Errorf("need 1-%d control points, got %d", maxControlPoints, len(slots))
	}
	out := make([]ProgrammeSlot, 0, len(slots))
	prev := -1
	for i, s := range slots {
		if s.Temp < 4.5 || s.Temp > 30.5 || s.Temp*2 != math.Trunc(s.Temp*2) {
			return nil, fmt.Errorf("temperature %.1f: use 4.5-30.5 in steps of 0.5", s.Temp)
		}
		mins, err := parseHHMM(s.Until)
		if err != nil {
			return nil, err
		}
		if mins%5 != 0 || mins <= prev {
			return nil, fmt.Errorf("time %s: use rising times in steps of 5 minutes", s.Until)
		}
		if i == len(slots)-1 && mins != 24*60 {
			return nil, fmt.Errorf("the last control point must end at 24:00, not %s", s.Until)
		}
		prev = mins
		out = append(out, ProgrammeSlot{Temp: s.Temp, Until: fmt.Sprintf("%02d:%02d", mins/60, mins%60)})
	}
	return out, nil
}

// parseFHEMDay parses "17,06:00,21,22:00,17": temperature, until, ..., last temperature until 24:00
func parseFHEMDay(s string) ([]ProgrammeSlot, error) {
	parts := strings.Split(strings.ReplaceAll(s, " ", ""), ",")
	if len(parts)%2 == 0 {
		return nil, fmt.Errorf("use temp,until,temp,...,temp (last temperature until 24:00)")
	}
	var slots []ProgrammeSlot
	for i := 0; i < len(parts); i += 2 {
		temp, err := strconv.ParseFloat(parts[i], 64)
		if err != nil {
			return nil, fmt.Errorf("invalid temperature %q", parts[i])
		}
		until := "24:00"
		if i+1 < len(parts) {
			until = parts[i+1]
		}
		slots = append(slots, ProgrammeSlot{Temp: temp, Until: until})
	}
	return normalizeSlots(slots)
}

// formatFHEMDay is the inverse of parseFHEMDay
func formatFHEMDay(slots []ProgrammeSlot) string {
	var parts []string
	for i, s := range slots {
		parts = append(parts, strconv.FormatFloat(s.Temp, 'f', -1, 64))
		if i < len(slots)-1 {
			parts = append(parts, s.Until)
		}
	}
	return strings.Join(parts, ",")
}

func slotsEqual(a, b []ProgrammeSlot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// encodeDaySlots packs a day into 13 control points of 2 bytes: temperature*2 in bits 9-15,
// until time in 5-minute steps in bits 0-8; unused points are 17 °C until 24:00 (0x4520, FHEM)
func encodeDaySlots(slots []ProgrammeSlot) []byte {
	out := make([]byte, 0, 2*maxControlPoints)
	for _, s := range slots {
		mins, _ := parseHHMM(s.Until)
		word := (uint16(s.Temp*2) << 9) | uint16(mins/5)
		out = append(out, byte(word>>8), byte(word))
	}
	for len(out) < 2*maxControlPoints {
		out = append(out, 0x45, 0x20)
	}
	return out
}

// Day groups: one ConfigWeekProfile telegram for several days.
//
// Day numbers 0-6 are Saturday to Friday (FHEM 10_MAX.pm, Cube protocol). A MAX! radiator
// thermostat also uses 7 and 8: when its week program is edited on the device itself, it sends the
// program to its linked partners as one telegram per day group, not per day. Found by listening
// with a CUL on 2026-11-02 (Wohnzimmer thermostats of the maintainer, linked to each other only, no
// Cube): the maintainer changed Monday-Friday on the display of one thermostat; it sent a WakeUp
// (0xF1) and then two 0x10 telegrams to each partner: day 8 with exactly the Monday-Friday points
// set on the display (15 °C until 05:40, 19 °C until 19:00, 13 °C until 24:00) and day 7 with the
// Saturday/Sunday points. The partners acknowledged both and at once followed the new Monday-Friday
// setpoint. Sending the same program again by hand gave the same telegrams. Neither FHEM nor the
// Cube protocol documents these numbers.
// Day 9 is Monday-Sunday: choosing Mo-So on the display (it shows the former Saturday/Sunday points
// to start from) and saving sent one 0x10 telegram with day 9 to each partner (2026-11-02 08:52,
// 15 °C until 05:30, 19.5 °C until 19:00, 14 °C until 24:00), acknowledged by both.
// Sending a group instead of its days saves telegrams and duty cycle: a whole week with the same
// program on workdays and on the weekend takes 2 telegrams instead of 7, the same program every
// day only 1. A device that does not acknowledge a group telegram gets single days from then on
// (until the add-on restarts).
type dayGroup struct {
	index int    // day number in ConfigWeekProfile
	name  string // for logs and notifications
	days  []int  // MAX! day numbers it stands for
}

// Checked in this order: a week with the same points every day takes one telegram (day 9)
var dayGroups = []dayGroup{
	{9, "monday-sunday", []int{0, 1, 2, 3, 4, 5, 6}},
	{8, "monday-friday", []int{2, 3, 4, 5, 6}},
	{7, "saturday-sunday", []int{0, 1}},
}

var (
	noDayGroupsMu sync.Mutex
	noDayGroups   = map[string]bool{} // devices that did not acknowledge a group telegram
)

func dayGroupsAllowed(deviceID string) bool {
	noDayGroupsMu.Lock()
	defer noDayGroupsMu.Unlock()
	return !noDayGroups[deviceID]
}

// sendDays sends the given days, as day groups where possible. keep: see sendProfileTelegrams.
func sendDays(deviceID string, toSend []int, days map[int][]ProgrammeSlot, keep bool) {
	groups, single := groupDays(deviceID, toSend, days)
	for _, g := range groups {
		sendProfileTelegrams(deviceID, g.index, g.name, g.days, days[g.days[0]], keep)
	}
	for _, day := range single {
		sendProfileTelegrams(deviceID, day, weekDays[day], []int{day}, days[day], keep)
	}
}

// resendProgramme sends the whole stored week profile again, also unchanged days: a device that was
// reset has its factory profile. Days without an Ack stay stored, so the next pairing sends them again.
func resendProgramme(deviceID string) {
	programmeSendMu.Lock()
	defer programmeSendMu.Unlock()
	days := map[int][]ProgrammeSlot{}
	var toSend []int
	programmeMu.Lock()
	for day, name := range weekDays {
		if slots, ok := programmes[deviceID][name]; ok {
			days[day] = append([]ProgrammeSlot(nil), slots...)
			toSend = append(toSend, day)
			delete(programmeUnsure[deviceID], name)
		}
	}
	programmeMu.Unlock()
	if len(toSend) == 0 {
		slog.Info("No stored week profile to send after pairing", "device", deviceID)
		return
	}
	slog.Info("Sending the stored week profile after pairing", "device", deviceID, "days", len(toSend))
	sendDays(deviceID, toSend, days, true)
}

// sendProfileTelegrams sends the points of one day or day group: control points 1-7 in part 0,
// points 8-13 in part 1 only when there are more than 7 (as FHEM does), which saves airtime and
// duty cycle. The days count as acknowledged once the device acknowledged every part.
// Without an Ack the days are forgotten, or with keep stay stored and count as not acknowledged.
func sendProfileTelegrams(deviceID string, index int, name string, days []int, slots []ProgrammeSlot, keep bool) {
	if b, err := hex.DecodeString(deviceID); err != nil || len(b) != 3 {
		slog.Error("Week profile not sent: invalid device address", "device", deviceID)
		return
	}
	data := encodeDaySlots(slots)
	parts := 1
	if len(slots) > 7 {
		parts = 2
	}
	// gen identifies this transfer: an Ack for an older transfer of the same day must not mark a
	// newer, still pending one as acknowledged
	gen := setProgrammeStatus(deviceID, days, statusPending, nil)
	var mu sync.Mutex
	left, failed := parts, false
	acked := func() {
		mu.Lock()
		left--
		done := left == 0 && !failed
		mu.Unlock()
		if done {
			setProgrammeStatus(deviceID, days, statusAcknowledged, gen)
		}
	}
	unacked := func() {
		mu.Lock()
		first := !failed
		failed = true
		mu.Unlock()
		if first {
			setProgrammeStatus(deviceID, days, statusNotAcknowledged, gen)
			weekProfileDaysUnacked(deviceID, name, days, slots, index >= len(weekDays), keep)
		}
	}
	sendBulkCommand(deviceID, 0x10, append([]byte{byte(index)}, data[:14]...), fmt.Sprintf("WeekProfile %s part0", name), acked, unacked)
	if parts == 2 {
		sendBulkCommand(deviceID, 0x10, append([]byte{0x10 | byte(index)}, data[14:]...), fmt.Sprintf("WeekProfile %s part1", name), acked, unacked)
	}
}

// Acknowledgement state of the days sent last, published in the attribute programme_status
// ({"monday": {"state": "acknowledged", "at": "2026-11-05T09:41:43+01:00"}, ...}), so Home
// Assistant can show whether the device took a new week profile. Not persisted (a restart keeps only
// which days were not acknowledged, see programmeUnsure).
const (
	statusPending         = "pending"
	statusAcknowledged    = "acknowledged"
	statusNotAcknowledged = "not_acknowledged"
)

// DayStatus is the acknowledgement state of one day of the week profile
type DayStatus struct {
	State string `json:"state"`
	At    string `json:"at"`
}

var (
	programmeStatusMu  sync.Mutex
	programmeStatus    = map[string]map[string]DayStatus{}
	programmeStatusGen = map[string]map[string]uint64{} // transfer number per device and day
)

// setProgrammeStatus sets the state of the given days (MAX! day numbers) and publishes the
// attributes. With gen == nil it starts a new transfer of these days and returns its numbers;
// otherwise it changes only the days whose current transfer is still the one in gen.
func setProgrammeStatus(deviceID string, days []int, state string, gen map[string]uint64) map[string]uint64 {
	at := time.Now().Format(time.RFC3339)
	programmeStatusMu.Lock()
	m := programmeStatus[deviceID]
	if m == nil {
		m = map[string]DayStatus{}
		programmeStatus[deviceID] = m
	}
	g := programmeStatusGen[deviceID]
	if g == nil {
		g = map[string]uint64{}
		programmeStatusGen[deviceID] = g
	}
	out := map[string]uint64{}
	changed := false
	for _, d := range days {
		day := weekDays[d]
		if gen == nil {
			g[day]++
			out[day] = g[day]
		} else if gen[day] != g[day] {
			continue // a newer transfer of this day is under way
		}
		m[day] = DayStatus{State: state, At: at}
		changed = true
	}
	programmeStatusMu.Unlock()
	if changed {
		publishAttributes(deviceID)
	}
	return out
}

// programmeStatusOf returns a copy of the acknowledgement state of a device (nil when nothing was sent)
func programmeStatusOf(deviceID string) map[string]DayStatus {
	programmeStatusMu.Lock()
	defer programmeStatusMu.Unlock()
	if len(programmeStatus[deviceID]) == 0 {
		return nil
	}
	out := map[string]DayStatus{}
	for d, s := range programmeStatus[deviceID] {
		out[d] = s
	}
	return out
}

// groupDays replaces the days of a day group by one group telegram when all of them are to be sent
// with the same points; it returns the groups to send and the days left over
func groupDays(deviceID string, toSend []int, days map[int][]ProgrammeSlot) ([]dayGroup, []int) {
	if !dayGroupsAllowed(deviceID) {
		return nil, toSend
	}
	pending := map[int]bool{}
	for _, d := range toSend {
		pending[d] = true
	}
	var groups []dayGroup
	for _, g := range dayGroups {
		same := true
		for _, d := range g.days {
			if !pending[d] || !slotsEqual(days[d], days[g.days[0]]) {
				same = false
				break
			}
		}
		if same {
			groups = append(groups, g)
			for _, d := range g.days {
				delete(pending, d)
			}
		}
	}
	var rest []int
	for _, d := range toSend {
		if pending[d] {
			rest = append(rest, d)
		}
	}
	return groups, rest
}

// weekProfileUnackedID is the Home Assistant notification for days a device did not acknowledge
func weekProfileUnackedID(deviceID string) string {
	return "max2mqtt_week_profile_unacked_" + deviceID
}

// weekProfileDayUnacked forgets a day the device did not acknowledge, so the device's profile for
// that day counts as unknown and the next programme/set sends it again instead of skipping it as
// unchanged, and tells Home Assistant.
func weekProfileDayUnacked(deviceID string, day int) {
	weekProfileDaysUnacked(deviceID, weekDays[day], []int{day}, nil, false, false)
}

// weekProfileDaysUnacked does the same for the days of one telegram (a day or a day group). After
// an unacknowledged group telegram the device gets single days from then on. With keep (profile sent
// again after pairing) the days stay stored: the next programme/set or pairing sends them again.
// Days that have other points than the sent ones by now (set again or forgotten in the meantime) are
// left alone; sent == nil skips this check.
func weekProfileDaysUnacked(deviceID, name string, days []int, sent []ProgrammeSlot, group, keep bool) {
	var affected []string
	programmeMu.Lock()
	for _, d := range days {
		if sent != nil && !slotsEqual(programmes[deviceID][weekDays[d]], sent) {
			continue
		}
		affected = append(affected, weekDays[d])
		if !keep {
			delete(programmes[deviceID], weekDays[d])
			continue
		}
		if programmeUnsure[deviceID] == nil {
			programmeUnsure[deviceID] = map[string]bool{}
		}
		programmeUnsure[deviceID][weekDays[d]] = true
	}
	programmeMu.Unlock()
	if group {
		noDayGroupsMu.Lock()
		noDayGroups[deviceID] = true
		noDayGroupsMu.Unlock()
	}
	if len(affected) == 0 {
		slog.Info("Week profile transfer without an Ack, but the days were changed since", "device", deviceID, "days", name)
		return
	}
	if len(affected) < len(days) {
		name = strings.Join(affected, ", ")
	}
	publishProgramme(deviceID)
	logText, hint := "the days are now unknown, send them again", "These days are now unknown to the bridge; send them again"
	if keep {
		logText, hint = "the device may have other points, send them again", "The bridge keeps these days, but the device may have others; send them again"
	}
	slog.Error("Week profile not acknowledged by the device; "+logText, "device", deviceID, "days", name, "day_group", group)
	tries := bulkMaxTries
	notifyDevice(weekProfileUnackedID(deviceID), deviceID, func(devName, label string) (string, string) {
		return withDeviceName("MAX! week profile not acknowledged", devName),
			fmt.Sprintf("MAX! device %s did not acknowledge the week profile for %s after %d tries. %s (max/%s/programme/set).",
				label, name, tries, hint, deviceID)
	})
}

// setProgramme stores the given days and, if send is set, sends the days that changed
func setProgramme(deviceID string, days map[int][]ProgrammeSlot, send bool) {
	deviceID = strings.ToUpper(deviceID)
	programmeSendMu.Lock()
	defer programmeSendMu.Unlock()
	programmeMu.Lock()
	prog := programmes[deviceID]
	if prog == nil {
		prog = Programme{}
		programmes[deviceID] = prog
	}
	var toSend []int
	changed := false
	for day := range weekDays {
		slots, ok := days[day]
		if !ok {
			continue
		}
		if send {
			if old, known := prog[weekDays[day]]; known && slotsEqual(old, slots) && !programmeUnsure[deviceID][weekDays[day]] {
				slog.Info("Week profile unchanged, not sent", "device", deviceID, "day", weekDays[day])
			} else {
				toSend = append(toSend, day)
			}
		}
		changed = changed || !slotsEqual(prog[weekDays[day]], slots)
		prog[weekDays[day]] = slots
		delete(programmeUnsure[deviceID], weekDays[day])
	}
	programmeMu.Unlock()
	if changed {
		forgetOverride(deviceID)
	}

	sendDays(deviceID, toSend, days, false)
	if !send {
		slog.Info("Imported week profile (not sent)", "device", deviceID, "days", len(days))
	}
	publishProgramme(deviceID)
}

// publishProgramme publishes the stored week profile (whole week and per day), retained
func publishProgramme(deviceID string) {
	if mqttClient == nil {
		return
	}
	programmeMu.Lock()
	prog := Programme{}
	for d, s := range programmes[deviceID] {
		prog[d] = append([]ProgrammeSlot(nil), s...)
	}
	programmeMu.Unlock()
	mqttClient.Publish(fmt.Sprintf("max/%s/programme", deviceID), 0, true, mustJSON(prog))
	for d, slots := range prog {
		mqttClient.Publish(fmt.Sprintf("max/%s/week_profile/%s", deviceID, d), 0, true, formatFHEMDay(slots))
	}
	publishAttributes(deviceID)
}

// parseProgrammePayload reads {"day":"monday","slots":[...]} or {"monday":[...],...}
func parseProgrammePayload(payload []byte) (map[int][]ProgrammeSlot, error) {
	var single struct {
		Day   string          `json:"day"`
		Slots []ProgrammeSlot `json:"slots"`
	}
	if err := json.Unmarshal(payload, &single); err == nil && single.Day != "" {
		day, ok := dayIndex(single.Day)
		if !ok {
			return nil, fmt.Errorf("unknown day %q", single.Day)
		}
		slots, err := normalizeSlots(single.Slots)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", single.Day, err)
		}
		return map[int][]ProgrammeSlot{day: slots}, nil
	}
	var week map[string][]ProgrammeSlot
	if err := json.Unmarshal(payload, &week); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	days := map[int][]ProgrammeSlot{}
	for name, s := range week {
		day, ok := dayIndex(name)
		if !ok {
			return nil, fmt.Errorf("unknown day %q", name)
		}
		slots, err := normalizeSlots(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		days[day] = slots
	}
	if len(days) == 0 {
		return nil, fmt.Errorf("no days given")
	}
	return days, nil
}

func handleMQTTProgrammeSet(client mqtt.Client, msg mqtt.Message) {
	handleProgrammePayload(msg, true)
}

func handleMQTTProgrammeImport(client mqtt.Client, msg mqtt.Message) {
	handleProgrammePayload(msg, false)
}

func handleProgrammePayload(msg mqtt.Message, send bool) {
	deviceID, ok := topicDeviceID(msg.Topic())
	if !ok {
		return
	}
	days, err := parseProgrammePayload(msg.Payload())
	if err != nil {
		slog.Error("Invalid programme", "topic", msg.Topic(), "error", err)
		return
	}
	setProgramme(deviceID, days, send)
}

// handleMQTTWeekProfileDay handles max/<id>/week_profile/<day>/set in FHEM syntax
func handleMQTTWeekProfileDay(client mqtt.Client, msg mqtt.Message) {
	parts := strings.Split(msg.Topic(), "/")
	if len(parts) < 5 {
		return
	}
	day, ok := dayIndex(parts[3])
	if !ok {
		slog.Error("Unknown weekday in topic", "topic", msg.Topic())
		return
	}
	slots, err := parseFHEMDay(string(msg.Payload()))
	if err != nil {
		slog.Error("Invalid week profile day", "topic", msg.Topic(), "payload", string(msg.Payload()), "error", err)
		publishProgramme(strings.ToUpper(parts[1]))
		return
	}
	setProgramme(parts[1], map[int][]ProgrammeSlot{day: slots}, true)
}

// handleMQTTWeekProfile handles the older JSON format on max/<id>/week_profile/set
func handleMQTTWeekProfile(client mqtt.Client, msg mqtt.Message) {
	deviceID, ok := topicDeviceID(msg.Topic())
	if !ok {
		return
	}
	var profile WeekProfileMQTT
	if err := json.Unmarshal(msg.Payload(), &profile); err != nil {
		slog.Error("Invalid week profile JSON", "error", err)
		return
	}
	slog.Info("Setting week profile", "device", deviceID, "days", len(profile))
	days := map[int][]ProgrammeSlot{}
	for dayName, dayProf := range profile {
		day, ok := dayIndex(dayName)
		if !ok {
			slog.Warn("Unknown weekday in week profile", "day", dayName)
			continue
		}
		if len(dayProf.Time) != len(dayProf.Temp) {
			slog.Error("Failed to encode day profile", "day", dayName, "error", "time/temp length mismatch")
			continue
		}
		var slots []ProgrammeSlot
		for i := range dayProf.Time {
			slots = append(slots, ProgrammeSlot{Temp: dayProf.Temp[i], Until: dayProf.Time[i]})
		}
		norm, err := normalizeSlots(slots)
		if err != nil {
			slog.Error("Failed to encode day profile", "day", dayName, "error", err)
			continue
		}
		days[day] = norm
	}
	if len(days) > 0 {
		setProgramme(deviceID, days, true)
	}
}

func parseHHMM(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "24:00" {
		return 24 * 60, nil
	}
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid time %q", s)
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid time %q", s)
	}
	return h*60 + m, nil
}

func mustJSON(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}

func publishWeekProfileDiscovery(srcAddr string) {
	deviceID := "max_" + srcAddr
	// The former single "Week Profile JSON" text entity could not hold a week (Home Assistant
	// limits text states to 255 characters): remove it, one text entity per day instead
	mqttClient.Publish(fmt.Sprintf("homeassistant/text/%s_week_profile/config", deviceID), 0, true, "")
	for _, day := range weekDays {
		topic := fmt.Sprintf("homeassistant/text/%s_week_profile_%s/config", deviceID, day)
		payload := map[string]interface{}{
			"name":            "Week Profile " + strings.ToUpper(day[:1]) + day[1:],
			"unique_id":       deviceID + "_week_profile_" + day,
			"icon":            "mdi:calendar-clock",
			"entity_category": "config",
			"command_topic":   fmt.Sprintf("max/%s/week_profile/%s/set", srcAddr, day),
			"state_topic":     fmt.Sprintf("max/%s/week_profile/%s", srcAddr, day),
			"max":             255,
			"mode":            "text",
			"device":          discoveryDeviceInfo(srcAddr),
		}
		publishDiscovery(topic, payload)
	}
}
