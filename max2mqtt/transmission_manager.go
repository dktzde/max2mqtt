package main

import (
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QueuedCommand represents a TX command waiting in the local queue
type QueuedCommand struct {
	Payload     string
	Description string
	DeviceID    string
	CreatedAt   time.Time
	// Bulk: long transfers (week profile). They are never dropped for lack of credits,
	// wait until the credits are above MinCredits plus ReservePercent and let normal commands
	// (setpoint, mode, config) go first. After bulkNotifyAfter Home Assistant
	// shows a notification.
	Bulk bool
	// Cnt is the message counter of the telegram. A command with Cnt > 0 waits for the
	// device's Ack (see bulkAckTimeout) before the next telegram is sent, and is sent again
	// up to MaxTries times without one.
	Cnt int
	// MaxTries is how often a command with Cnt > 0 is sent without an Ack; 0 = bulkMaxTries
	MaxTries int
	// Tries counts how often the command was sent
	Tries int
	// OnAcked is called when the device acknowledged the command
	OnAcked func()
	// OnUnacked is called when the command got no Ack after MaxTries tries, or when a later try
	// could not be sent; the failure says why
	OnUnacked func(commandFailure)
	// OnDropped is called when a command with Cnt > 0 was dropped before its first try was sent
	// (no duty cycle credits until its timeout, or the serial queue was full); a command dropped
	// before a later try calls OnUnacked, as it was sent before without an Ack
	OnDropped func(commandFailure)

	// waitReason is why the command waited last (duty cycle credits or a busy CUL queue), and
	// lastCredits/neededCredits the credits then; dropReason is set when it was dropped
	waitReason    failReason
	lastCredits   int
	neededCredits int
	dropReason    failReason
}

// maxTries returns how often the command is sent without an Ack
func (c *QueuedCommand) maxTries() int {
	if c.MaxTries > 0 {
		return c.MaxTries
	}
	return bulkMaxTries
}

// bulkAckTimeout is the longest wait for the device's Ack of a telegram (week profile and
// commands to a device, see EnqueueAcked). A radiator thermostat answers about 2 s after the CUL
// got the telegram (the CUL sends a 1 s wakeup preamble first); a telegram sent to the device
// before that is lost. FHEM waits for the Ack (3 s timeout) before it sends the next packet to the
// same device.
var bulkAckTimeout = 5 * time.Second

// bulkMaxTries is how often a telegram is sent without an Ack before giving up
var bulkMaxTries = 3

// ackWait is the Ack the dispatcher waits for after a bulk telegram
type ackWait struct {
	deviceID string
	cnt      int
	acked    chan struct{}
}

// creditRetryInterval is the pause between credit queries while a command waits for credits.
// The CUL refills about 1 credit per second (1 % of an hour), a TX with wakeup preamble costs about 100.
var creditRetryInterval = 15 * time.Second

// TransmissionManager handles the complexity of sending commands to MAX! devices.
// It manages the Regulatory Duty Cycle (via CUL Credits), ensuring we don't exceed
// the 1% airtime limit. Commands are dispatched when credits are available.
//
// Telegrams to a device that it answers with an Ack (setpoint, mode, config, links, week profile)
// wait for that Ack before the next telegram goes out and are sent again without one, like FHEM.
// A lost setpoint would otherwise stay lost: a radiator thermostat reports its state only when
// something changes, and the bridge shows the optimistic state until then.
type TransmissionManager struct {
	// Duty Cycle State
	CurrentCredits int
	QueueLength    int // Current buffering level reported by CUL (Real-time hardware state)
	MinCredits     int
	ReservePercent int // share of the CUL's credit maximum that bulk commands leave for normal commands
	MaxQueue       int // Configured limit for concurrent commands (Software throttle)
	Timeout        time.Duration

	mutex          sync.RWMutex
	queue          chan QueuedCommand
	bulkQueue      chan QueuedCommand
	creditResponse chan struct{} // Signal when credit response received
	stop           chan struct{} // closed to end the dispatcher (tests); nil = run forever
	bulkWait       *bulkWaitTracker

	ackMu   sync.Mutex
	ackWait *ackWait
}

var txMgr *TransmissionManager

// creditResponseRegex matches credit response format: "yy xxx" (e.g., "00 900", "01 850")
var creditResponseRegex = regexp.MustCompile(`^\d+\s+\d+$`)

// whitespaceRegex is precompiled for performance in sscanf
var whitespaceRegex = regexp.MustCompile(`\s+`)

func initTransmissionManager() {
	// Parse Timeout
	timeout, err := time.ParseDuration(config.CommandTimeout)
	if err != nil {
		slog.Warn("Invalid CommandTimeout, defaulting to 1m", "value", config.CommandTimeout)
		timeout = 1 * time.Minute
	}

	txMgr = &TransmissionManager{
		CurrentCredits: 0, // Start pessimistic - will query before first TX
		QueueLength:    0,
		MinCredits:     config.DutyCycleMinCredits,
		ReservePercent: config.WeekProfileReserve,
		MaxQueue:       config.MaxCulQueue,
		Timeout:        timeout,
		queue:          make(chan QueuedCommand, 100),
		bulkQueue:      make(chan QueuedCommand, 200),
		creditResponse: make(chan struct{}, 1),
		bulkWait:       newBulkWaitTracker(),
	}

	fmt.Printf("time=\"%s\" level=info msg=\"TransmissionManager initialized. MinCredits: %d, WeekProfileReserve: %d%%, MaxQueue: %d, Timeout: %s\"\n",
		time.Now().Format(time.RFC3339), config.DutyCycleMinCredits, config.WeekProfileReserve, config.MaxCulQueue, timeout)

	go txMgr.dispatcherLoop()
	initVerificationManager()
}

func (t *TransmissionManager) Start() {
	// Optional: Any explicit start logic
}

// UpdateCredits updates both credits and queue length from CUL response
func (t *TransmissionManager) UpdateCredits(credits, queueLen int) {
	t.mutex.Lock()
	t.CurrentCredits = credits
	t.QueueLength = queueLen
	t.mutex.Unlock()
	slog.Debug("TxMgr: Updated", "credits", credits, "queue", queueLen)
}

// SignalCreditResponse notifies the dispatcher that a credit report "yy xxx" has been received.
// This unblocks the dispatcher if it was waiting for a credit check.
func (t *TransmissionManager) SignalCreditResponse() {
	select {
	case t.creditResponse <- struct{}{}:
	default:
		// Channel already has a signal, don't block
	}
}

// Enqueue adds a command to the transmission queue.
// It is safe to call from multiple goroutines (e.g., MQTT handlers).
func (t *TransmissionManager) Enqueue(devicedID, payload, description string) {
	t.enqueue(QueuedCommand{
		Payload:     payload,
		Description: description,
		DeviceID:    devicedID,
		CreatedAt:   time.Now(),
	})
}

// EnqueueAcked adds a command to a device that waits for the device's Ack (message counter cnt)
// before the next telegram goes out, and is sent again up to maxTries times (0 = bulkMaxTries)
// without one. onAcked is called after the Ack, onUnacked after the last try, onDropped when the
// command was dropped without being sent (credit timeout); all may be nil.
func (t *TransmissionManager) EnqueueAcked(devicedID, payload, description string, cnt, maxTries int, onAcked func(), onUnacked, onDropped func(commandFailure)) {
	t.enqueue(QueuedCommand{
		Payload:     payload,
		Description: description,
		DeviceID:    devicedID,
		CreatedAt:   time.Now(),
		Cnt:         cnt,
		MaxTries:    maxTries,
		OnAcked:     onAcked,
		OnUnacked:   onUnacked,
		OnDropped:   onDropped,
	})
}

// EnqueueBulk adds a command of a long transfer (week profile), see QueuedCommand.Bulk.
// It does not wait for an Ack; use EnqueueBulkAcked for telegrams to a device.
func (t *TransmissionManager) EnqueueBulk(devicedID, payload, description string) {
	t.EnqueueBulkAcked(devicedID, payload, description, 0, nil, nil)
}

// EnqueueBulkAcked adds a bulk command whose Ack (message counter cnt) is awaited before the
// next telegram goes out; onAcked is called after the device's Ack, onUnacked when no Ack came
// after bulkMaxTries tries or the queue was full. Both may be nil.
func (t *TransmissionManager) EnqueueBulkAcked(devicedID, payload, description string, cnt int, onAcked, onUnacked func()) {
	var unacked func(commandFailure)
	if onUnacked != nil {
		unacked = func(commandFailure) { onUnacked() }
	}
	t.enqueue(QueuedCommand{
		Payload:     payload,
		Description: description,
		DeviceID:    devicedID,
		CreatedAt:   time.Now(),
		Bulk:        true,
		Cnt:         cnt,
		OnAcked:     onAcked,
		OnUnacked:   unacked,
		OnDropped:   unacked,
	})
}

// AckReceived is called for every Ack a device sends to the gateway (cnt = message counter of
// the acknowledged telegram). It ends the wait for that telegram's Ack.
func (t *TransmissionManager) AckReceived(deviceID string, cnt int) {
	if t == nil {
		return
	}
	t.ackMu.Lock()
	defer t.ackMu.Unlock()
	if w := t.ackWait; w != nil && w.deviceID == deviceID && w.cnt == cnt {
		select {
		case w.acked <- struct{}{}:
		default:
		}
	}
}

// expectAck registers the Ack for cmd before it is sent, so an early Ack is not missed
func (t *TransmissionManager) expectAck(cmd QueuedCommand) {
	t.ackMu.Lock()
	t.ackWait = &ackWait{deviceID: cmd.DeviceID, cnt: cmd.Cnt, acked: make(chan struct{}, 1)}
	t.ackMu.Unlock()
}

func (t *TransmissionManager) clearAck() {
	t.ackMu.Lock()
	t.ackWait = nil
	t.ackMu.Unlock()
}

// awaitAck waits up to bulkAckTimeout for the Ack registered with expectAck
func (t *TransmissionManager) awaitAck() bool {
	t.ackMu.Lock()
	w := t.ackWait
	t.ackMu.Unlock()
	defer t.clearAck()
	if w == nil {
		return false
	}
	select {
	case <-w.acked:
		return true
	case <-time.After(bulkAckTimeout):
		return false
	case <-t.stop:
		return false
	}
}

// finishBulk is called after a bulk command was sent. It waits for the device's Ack when the
// command has a message counter and returns false when the command has to be sent again.
func (t *TransmissionManager) finishBulk(cmd *QueuedCommand) bool {
	if cmd.Cnt > 0 && !t.finishAcked(cmd) {
		return false
	}
	t.bulkWait.done(*cmd)
	return true
}

// finishAcked is called after a command with a message counter was sent. It waits for the
// device's Ack and returns false when the command has to be sent again, true when it is done
// (acknowledged, or not acknowledged after the last try).
func (t *TransmissionManager) finishAcked(cmd *QueuedCommand) bool {
	cmd.Tries++
	if t.awaitAck() {
		slog.Debug("TxMgr: Command acknowledged", "device", cmd.DeviceID, "desc", cmd.Description, "tries", cmd.Tries)
		if cmd.OnAcked != nil {
			cmd.OnAcked()
		}
		return true
	}
	if cmd.Tries < cmd.maxTries() {
		slog.Warn("TxMgr: No Ack, sending again", "device", cmd.DeviceID, "desc", cmd.Description, "try", cmd.Tries+1, "of", cmd.maxTries())
		return false
	}
	if cmd.maxTries() > 1 {
		slog.Error("TxMgr: Giving up: "+commandFailure{Reason: failNoAck, Tries: cmd.Tries}.summary(), "device", cmd.DeviceID, "desc", cmd.Description, "tries", cmd.Tries, "reason", failNoAck)
	} else {
		slog.Info("TxMgr: No Ack", "device", cmd.DeviceID, "desc", cmd.Description)
	}
	if cmd.OnUnacked != nil {
		cmd.OnUnacked(commandFailure{Reason: failNoAck, Tries: cmd.Tries})
	}
	return true
}

func (t *TransmissionManager) enqueue(cmd QueuedCommand) {
	devicedID, description := cmd.DeviceID, cmd.Description
	queue := t.queue
	if cmd.Bulk {
		queue = t.bulkQueue
	}

	select {

	case queue <- cmd:
		if cmd.Bulk {
			t.bulkWait.added(devicedID)
		}
		slog.Debug("TxMgr: Enqueued command", "device", devicedID, "desc", description)
	default:
		slog.Warn("TxMgr: Queue full! Dropping command", "device", devicedID, "desc", description)
		// the command never reaches the dispatcher: end its pending state (command_status not_sent)
		if cmd.OnDropped != nil {
			cmd.OnDropped(commandFailure{Reason: failQueueFull, Waited: time.Since(cmd.CreatedAt)})
		}
	}
}

// maybeRestoreState restores state for non-broadcast devices.
// Returns early if deviceID is the broadcast address.
func (t *TransmissionManager) maybeRestoreState(deviceID string) {
	if deviceID == "000000" {
		return
	}
	t.restoreState(deviceID)
}

// drainChannel clears any pending signal from a channel without blocking.
func drainChannel(ch <-chan struct{}) {
	select {
	case <-ch:
	default:
	}
}

// dispatcherLoop consumes queued commands and dispatches them.
// Normal commands go first; a bulk command waiting for credits lets them pass.
// Broadcasts (deviceID=000000) skip state restoration.
// Normal commands do not wait for ACKs—the next RX from the device will self-correct state if
// needed. Week profile telegrams wait for the device's Ack (finishBulk), because the device
// misses a telegram sent while it is still answering the previous one.
func (t *TransmissionManager) dispatcherLoop() {
	var bulk *QueuedCommand
	for {
		select {
		case cmd := <-t.queue:
			t.processCommand(cmd)
			continue
		case <-t.stop:
			return
		default:
		}
		if bulk == nil {
			select {
			case cmd := <-t.queue:
				t.processCommand(cmd)
				continue
			case cmd := <-t.bulkQueue:
				bulk = &cmd
			case <-t.stop:
				return
			}
		}
		if bulk.Cnt > 0 {
			t.expectAck(*bulk)
		}
		// A bulk command not taken by the serial queue (done but not sent) is tried again later
		if done, sent := t.tryDispatch(bulk); done && sent {
			if t.finishBulk(bulk) {
				bulk = nil
			}
			continue
		}
		t.clearAck()
		select {
		case cmd := <-t.queue:
			t.processCommand(cmd)
		case <-time.After(creditRetryInterval):
		}
	}
}

// processCommand sends a normal command, waiting for duty cycle credits until its timeout.
// A command with a message counter then waits for the device's Ack and is sent again without one.
func (t *TransmissionManager) processCommand(cmd QueuedCommand) {
	for {
		if cmd.Cnt > 0 {
			t.expectAck(cmd)
		}
		done, sent := t.tryDispatch(&cmd)
		if !done {
			t.clearAck()
			select {
			case <-time.After(creditRetryInterval):
				continue
			case <-t.stop:
				return
			}
		}
		if !sent {
			t.clearAck()
			if cmd.Cnt > 0 {
				t.commandDropped(cmd)
			}
			return
		}
		if cmd.Cnt == 0 || t.finishAcked(&cmd) {
			return
		}
	}
}

// commandDropped runs the failure callback of a command with a message counter that was dropped
// without being sent: OnDropped before the first try, OnUnacked when earlier tries went out
// without an Ack (the command was sent, but not acknowledged).
func (t *TransmissionManager) commandDropped(cmd QueuedCommand) {
	f := cmd.failure()
	if cmd.Tries == 0 {
		if cmd.OnDropped != nil {
			cmd.OnDropped(f)
		}
		return
	}
	slog.Error("TxMgr: Giving up: "+f.summary(), "device", cmd.DeviceID, "desc", cmd.Description, "tries", cmd.Tries, "reason", f.Reason)
	if cmd.OnUnacked != nil {
		cmd.OnUnacked(f)
	}
}

// failure describes why a command was dropped without being sent (again)
func (c *QueuedCommand) failure() commandFailure {
	reason := c.dropReason
	if reason == "" {
		reason = failQueueTimeout
	}
	return commandFailure{
		Reason:  reason,
		Tries:   c.Tries,
		Credits: c.lastCredits,
		Needed:  c.neededCredits,
		Waited:  time.Since(c.CreatedAt),
	}
}

// dropAfterTimeout marks a command whose command_timeout passed: the reason is why it waited last
// (no credits, busy CUL queue) or, when it never had to wait, the queue of the bridge itself
func (t *TransmissionManager) dropAfterTimeout(cmd *QueuedCommand) {
	cmd.dropReason = cmd.waitReason
	if cmd.dropReason == "" {
		cmd.dropReason = failQueueTimeout
		if cmd.Tries > 0 {
			// sent, then the timeout passed while waiting for the device's Ack
			cmd.dropReason = failNoAck
		}
	}
	f := cmd.failure()
	slog.Warn("Command "+f.notSentText()+". Restoring state.", "device", cmd.DeviceID, "desc", cmd.Description, "reason", f.Reason)
	t.maybeRestoreState(cmd.DeviceID)
}

// bulkMinCredits returns the credits a bulk command needs: minCredits plus reservePercent
// of the CUL's credit maximum, so a direct command can still be sent right after a bulk message.
func bulkMinCredits(minCredits, reservePercent int) int {
	reservePercent = max(0, min(reservePercent, 100))
	return minCredits + creditMax()*reservePercent/100
}

// minCredits returns the credits the command needs before it is sent
func (t *TransmissionManager) minCredits(cmd QueuedCommand) int {
	if cmd.Bulk {
		return bulkMinCredits(t.MinCredits, t.ReservePercent)
	}
	return t.MinCredits
}

// deadline returns the time until which a normal command may wait for credits
func (t *TransmissionManager) deadline(cmd QueuedCommand) time.Time {
	return cmd.CreatedAt.Add(t.Timeout)
}

// tryDispatch sends the command if the CUL has credits and queue space.
// done is true when the command is done (sent, or dropped after its timeout) and false when it
// has to wait for credits; sent tells whether it went to the CUL.
// The command records why it waited and, when it is dropped, why (see QueuedCommand.dropReason).
func (t *TransmissionManager) tryDispatch(cmd *QueuedCommand) (done, sent bool) {
	// 1. Check Timeout before even querying (bulk commands wait without limit)
	if !cmd.Bulk && time.Now().After(t.deadline(*cmd)) {
		t.dropAfterTimeout(cmd)
		return true, false
	}

	// 2. Query credits and wait for response
	credits, queueLen, ok, timedOut := t.queryCreditStatus()
	if !ok && timedOut && reconnectAfterCreditTimeout() {
		// The CUL had stopped answering and is connected again: ask once more
		credits, queueLen, ok, _ = t.queryCreditStatus()
		// The reconnect took time: check the deadline again (bulk commands wait without limit)
		if !cmd.Bulk && time.Now().After(t.deadline(*cmd)) {
			cmd.waitReason = failCULNotReady
			t.dropAfterTimeout(cmd)
			return true, false
		}
	}
	if !ok {
		// PairPong bypasses TxMgr; if credit query fails we still TX with a warning
		// so setpoint/mode changes are not silently dropped (HA would appear "broken").
		t.mutex.RLock()
		credits = t.CurrentCredits
		queueLen = t.QueueLength
		t.mutex.RUnlock()
		slog.Warn("TxMgr: Credit query failed; sending anyway", "device", cmd.DeviceID, "lastCredits", credits, "queue", queueLen)
	}

	if queueLen >= t.MaxQueue {
		slog.Warn("TxMgr: CUL queue too busy. Waiting.", "queue", queueLen, "limit", t.MaxQueue, "device", cmd.DeviceID, "desc", cmd.Description)
		cmd.waitReason = failCULBusy
		t.bulkWaiting(*cmd)
		return false, false
	}

	if ok && credits < t.minCredits(*cmd) {
		if cmd.Bulk {
			slog.Info("TxMgr: Week profile waiting for credits.", "credits", credits, "min", t.minCredits(*cmd), "device", cmd.DeviceID, "desc", cmd.Description, "since", cmd.CreatedAt.Format(time.TimeOnly))
		} else {
			slog.Warn("TxMgr: Duty cycle: insufficient credits. Waiting.", "credits", credits, "min", t.MinCredits, "device", cmd.DeviceID, "desc", cmd.Description, "until", t.deadline(*cmd).Format(time.TimeOnly))
		}
		cmd.waitReason, cmd.lastCredits, cmd.neededCredits = failDutyCycle, credits, t.minCredits(*cmd)
		t.bulkWaiting(*cmd)
		return false, false
	}

	// Brief pause after credit query so TCP/serial bridges finish the X reply before Zs
	time.Sleep(50 * time.Millisecond)
	if !t.dispatchToSerial(*cmd, credits, queueLen) {
		cmd.dropReason = failCULBusy
		return true, false
	}
	// sent: an earlier wait (credits, busy CUL) is resolved and no longer explains a later failure
	cmd.waitReason, cmd.lastCredits, cmd.neededCredits = "", 0, 0
	return true, true
}

// bulkWaiting raises the Home Assistant notification for a bulk command that waits too long
func (t *TransmissionManager) bulkWaiting(cmd QueuedCommand) {
	if cmd.Bulk {
		t.bulkWait.waiting(cmd)
	}
}

// queryCreditStatus sends a credit query and waits for the response.
// Returns (credits, queueLen, success, timedOut); timedOut is true when the CUL did not answer.
func (t *TransmissionManager) queryCreditStatus() (credits int, queueLen int, ok bool, timedOut bool) {
	slog.Debug("TxMgr: Querying credits before TX (X)")

	drainChannel(t.creditResponse)

	select {
	case serialWrite <- "X":
	default:
		slog.Warn("TxMgr: Could not send credit query (channel full)")
		return 0, 0, false, false
	}

	const queryTimeout = 5 * time.Second
	select {
	case <-t.creditResponse:
	case <-time.After(queryTimeout):
		slog.Warn("TxMgr: Credit query timeout", "timeout", queryTimeout)
		return 0, 0, false, true
	}

	t.mutex.RLock()
	credits = t.CurrentCredits
	queueLen = t.QueueLength
	t.mutex.RUnlock()

	slog.Debug("TxMgr: Credit query OK", "credits", credits, "cul_queue", queueLen)
	return credits, queueLen, true, false
}

// dispatchToSerial sends the command payload to the serial channel and reports whether the
// channel took it.
func (t *TransmissionManager) dispatchToSerial(cmd QueuedCommand, credits, queueLen int) bool {
	select {

	case serialWrite <- cmd.Payload:
		slog.Info("TxMgr: TX dispatched", "device", cmd.DeviceID, "desc", cmd.Description, "credits", credits, "queue", queueLen)
		return true
	default:
		slog.Error("TxMgr: Serial write channel full! Dropping command", "device", cmd.DeviceID)
		return false
	}
}

func (t *TransmissionManager) restoreState(deviceID string) {
	stateMutex.RLock()
	existing, ok := stateCache[deviceID]
	stateMutex.RUnlock()

	if !ok {
		slog.Warn("TxMgr: No state known to restore.", "device", deviceID)
		return
	}

	// Re-publish the existing clean state to MQTT
	// This overwrites any optimistic UI changes in HA
	slog.Info("TxMgr: Restoring state", "device", deviceID, "state", existing)
	publishState(deviceID, existing)
}

// ParseCreditResponse checks if a line matches the credit response format
// and returns (queueLen, credits, matched)
func ParseCreditResponse(text string) (queueLen int, credits int, matched bool) {
	text = strings.TrimSpace(text)
	if creditResponseRegex.MatchString(text) {
		var q, c int
		if _, err := sscanf(text, &q, &c); err == nil {
			return q, c, true
		}
	}
	// Some firmwares reply with a bare credit number after X
	if c, err := strconv.Atoi(text); err == nil && c >= 0 && c <= 9999 {
		return 0, c, true
	}
	return 0, 0, false
}

// sscanf is a helper to parse two integers from a space-separated string
func sscanf(text string, q *int, c *int) (int, error) {
	parts := whitespaceRegex.Split(text, -1)
	if len(parts) < 2 {
		return 0, nil
	}

	qVal, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, err
	}
	*q = qVal

	cVal, err := strconv.Atoi(parts[1])
	if err != nil {
		return 1, err
	}
	*c = cVal

	return 2, nil
}

// -----------------------------------------------------------------------------------
// Verification Manager Logic
// -----------------------------------------------------------------------------------

// VerificationEntry tracks a pending verification
type VerificationEntry struct {
	TargetTemp float64
	Timer      *time.Timer
	ResendFunc func()
}

// VerificationManager manages pending command verifications
type VerificationManager struct {
	mutex         sync.Mutex
	verifications map[string]*VerificationEntry // Key: DeviceID
	timeout       time.Duration
}

var verificationMgr *VerificationManager

// initVerificationManager initializes the global verification manager
func initVerificationManager() {
	timeoutDuration, err := time.ParseDuration(config.TxCheckPeriod)
	if err != nil {
		slog.Warn("Invalid TxCheckPeriod, defaulting to 1m", "value", config.TxCheckPeriod)
		timeoutDuration = 1 * time.Minute
	}

	verificationMgr = &VerificationManager{
		verifications: make(map[string]*VerificationEntry),
		timeout:       timeoutDuration,
	}
	slog.Info("VerificationManager initialized", "period", timeoutDuration)
}

// AddVerification starts tracking a verification for a device
// resendFunc is a closure that will be executed if verification fails
func (vm *VerificationManager) AddVerification(deviceID string, targetTemp float64, resendFunc func()) {
	vm.mutex.Lock()
	defer vm.mutex.Unlock()

	// Stop existing timer if any (last write wins)
	if entry, exists := vm.verifications[deviceID]; exists {
		entry.Timer.Stop()
	}

	slog.Info("Verification started", "device", deviceID, "target", targetTemp, "timeout", vm.timeout)

	// Create new entry with timer
	timer := time.AfterFunc(vm.timeout, func() {
		vm.handleTimeout(deviceID, targetTemp)
	})

	vm.verifications[deviceID] = &VerificationEntry{
		TargetTemp: targetTemp,
		Timer:      timer,
		ResendFunc: resendFunc,
	}
}

// CheckVerification checks if the received actualTemp matches the pending verification
func (vm *VerificationManager) CheckVerification(deviceID string, actualTemp float64) {
	vm.mutex.Lock()
	defer vm.mutex.Unlock()

	entry, exists := vm.verifications[deviceID]
	if !exists {
		return
	}

	if actualTemp == entry.TargetTemp {
		slog.Info("Verification successful", "device", deviceID, "temp", actualTemp)
		entry.Timer.Stop()
		delete(vm.verifications, deviceID)
	} else {
		// Mismatch - we just wait for timeout OR subsequent update
		slog.Debug("Verification mismatch. Waiting...", "device", deviceID, "wanted", entry.TargetTemp, "got", actualTemp)
	}
}

// handleTimeout is called when the verification timer expires
func (vm *VerificationManager) handleTimeout(deviceID string, targetTemp float64) {
	vm.mutex.Lock()
	// Check if entry still exists and matches expected temp (handle race conditions)
	entry, exists := vm.verifications[deviceID]
	if !exists || entry.TargetTemp != targetTemp {
		vm.mutex.Unlock()
		return
	}
	// Remove the failed verification
	delete(vm.verifications, deviceID)
	// Extract resend func to call outside lock
	resendFunc := entry.ResendFunc
	vm.mutex.Unlock()

	slog.Warn("Verification failed: Did not receive confirmation. Resending...", "device", deviceID, "expected", targetTemp)

	// Execute resend
	if resendFunc != nil {
		resendFunc()
	}
}
