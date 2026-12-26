# Details of MAX! to MQTT Bridge for Home Assistant

## Migrating from the MAX! Cube integration

The bridge offers what Home Assistant's MAX! Cube integration offered: climate entity with HVAC modes `auto`/`heat`/`off`, presets `comfort`/`eco`/`Window Open`/`On`/`boost`/`none` with the same behavior, the same climate attributes (`valve_position`, `programme`, `comfort_temp`, `eco_temp`, `boost_duration`, …), battery and RF error ("link error") binary sensors, a valve position sensor, shutter contacts, eco push buttons and a duty cycle sensor.

1. **Write down the Cube's values** before you remove the integration: the attributes of each climate entity (Developer tools → States) contain `comfort_temp`, `eco_temp`, `window_open_temp`, `window_open_duration`, `temp_offset`, `boost_value`, `boost_duration`, `decalc_day`, `decalc_time`, `max_valve`, `valve_offset` and `programme`.
2. Set `gateway_id` to the Cube's RF address, switch the Cube off, start the bridge (see the README).
3. **Import** the values per device (nothing is sent to the device). Convert two values: the Cube shows `window_open_duration` in 5-minute steps (`6` = 30 minutes) and `decalc_day` as a number (`0` = `Sat`, `1` = `Sun`, …, `6` = `Fri`). `max_temp`/`min_temp` are not shown by the Cube integration; the factory values are `30.5`/`4.5`.

   ```yaml
   # Home Assistant action, once per device
   action: mqtt.publish
   data:
     topic: max/0A1B2C/config/import
     payload: >-
       {"comfort_temp": 16, "eco_temp": 12, "max_temp": 30.5, "min_temp": 4.5, "measurement_offset": 0,
        "window_open_temp": 7, "window_open_duration": 30,
        "boost_duration": 15, "boost_valve_position": 100, "decalc_day": "Sat", "decalc_hour": 9,
        "max_valve_setting": 100, "valve_offset": 0}
   ```

   The week program: publish the Cube's `programme` attribute unchanged to `max/<id>/programme/import`.
4. **Service `maxcube.set_programme`** becomes `mqtt.publish` to `max/<id>/programme/set` with the same data as JSON: `{"day": "monday", "slots": [{"temp": 18, "until": "07:00"}, …]}`. Unchanged days are not sent again, as with the Cube.
5. **Entity IDs:** the bridge's entities get new IDs (e.g. `climate.max_0a1b2c_…`). Rename them in Home Assistant to the old IDs of the Cube integration (after removing it), so automations and dashboards keep working.

Not available: the Cube's "free memory slots" sensor (no such thing on a CUL).

## CUL connection (USB or TCP)

The bridge talks to a CUL-FW compatible radio interface. From v1.2.0, `serial_port` selects the transport:

| Mode | `serial_port` | Notes |
|------|---------------|--------|
| USB serial | `/dev/ttyUSB0`, `/dev/serial/by-id/...`, … | Uses `baud_rate` (default `38400`) |
| Network | `tcp://host:port` | Raw TCP; `baud_rate` ignored |
| Network (alias) | `telnet://host:port` | Same as TCP (maxcul-compatible URL) |

After connect, the protocol is identical for both transports (`V`, `Zr`, `Za<gateway_id>`, credit `X`, `Z…` telegrams). On disconnect, the bridge reconnects automatically.

A CUL that stops answering while the connection stays open is reconnected too: when the bridge has received no line for 2.5 minutes (the CUL answers the credit poll every minute), or when a credit query before a command times out after at least 75 seconds without a line, it closes the connection, opens it again and sends the init commands. In the second case the command waits up to 20 s for the new connection and is sent after it. The log shows `CUL not answering, closing the connection to reconnect`.

A MAX! Cube flashed with a-culfw ("CUBe" build) also works as a TCP CUL on port 2323 (`tcp://<cube-ip>:2323`; flash guide in the [repository README](https://github.com/dktzde/max2mqtt#start-here-gateway_id)).

### Auto-Ack (`Za`)

On every (re)connect the bridge sends `Za<gateway_id>` to the CUL (same as FHEM `CUL_MAX`). culfw then acknowledges these messages by itself, about 20 ms after receiving them, but only if they are addressed to `gateway_id` (culfw `rf_moritz.c`, `moritz_handleAutoAck`):

- window contacts: ShutterContactState `0x30`
- SetTemperature `0x40`
- push buttons: PushButtonState `0x50`

Without an Ack, these devices repeat their message (a window contact sent each state 4 times with the same counter in our test) and set their `rferror` bit, which costs battery and duty cycle. Radiator thermostat state (`0x60`) is sent as broadcast and needs no Ack; wall thermostat state (`0x70`, `0x42`) is not acknowledged by culfw either.

The CUL reports every Ack it sends as a normal `Z…` line. These Acks come from the gateway address and are ignored by the bridge (log level `debug`: "Ignored own auto-Ack").

Requires culfw 1.52 or newer (FHEM uses the same limit; older firmware switches MAX mode off on `Za`). Every a-culfw version supports it.

## Time Synchronization

The bridge automatically syncs time (Type `0x03`) with devices:
-   On startup: broadcasts to all devices (after some delay)
-   After pairing: sends directly to the newly paired device
-   On device request: responds when a device sends a TimeInformation request
-   Every 1 hour: broadcasts to all devices to keep clocks accurate

## Duty Cycle and Buffer Management

The bridge adheres to 868MHz 1% transmission limits using CUL's credit system.
-   Before each TX: queries CUL credits and queue status (`X` command).
-   Only transmits if queue is below and credits are above configurable thresholds.
-   Commands are queued internally and processed sequentially. If a command cannot be sent (insufficient credits or CUL busy), it waits for credits until `command_timeout` (see "Waiting for duty cycle credits"); after that it is discarded and the previous MQTT state is restored to sync Home Assistant with the actual device state.

## Detailed Queue Behavior

1. Command is dequeued from the channel
2. Credits are checked via `X` command
3. If credits < threshold or CUL queue busy → the command waits for credits (until `command_timeout`, then it is discarded and the state restored)
4. Command is sent to the CUL (USB serial or TCP)
5. LOVF check: If CUL returns "LOVF", log warning only and recommend to increase the credit threshold
6. Commands to a device wait for the device's Ack before the next message goes out, and are sent again without one (see below)

### Waiting for the device's Ack

A message to a device that the device answers with an Ack waits for that Ack (matched by the message counter, at most 5 s, usually about 2 s) before the next message is sent, to any device, and is sent again up to 3 times without one, like FHEM. This covers SetTemperature (setpoint, mode, presets including boost, vacation), ConfigTemperatures, ConfigValve, links, group ID, display mode and week profile messages. A WakeUp waits for its Ack too, but is not sent again (the next message has its own wakeup preamble). Broadcasts and time information do not wait.

Why: a radiator thermostat misses a message that arrives while it is still answering the previous one, and it reports its state only when something changes, so a lost message could stay unnoticed for hours. Seen on 2026-11-10: a boost sent right after a config change was not acknowledged, and nothing sent it again.

After the last try without an Ack:

- a setpoint, mode or preset: Home Assistant shows the state from before the command again (or the state the device reported in the meantime);
- a config change: the previous values come back at once (see `config_status` below);
- the same happens when a command is dropped without being sent because the duty cycle credits did not suffice within `command_timeout`;
- the app shows the persistent notification `max2mqtt_command_unacked_<id>` in Home Assistant; it disappears after the next acknowledged command to that device, also after a restart of the app (the first acknowledged command of each device after the start removes it).

Notifications about a device name it the way Home Assistant does, with the radio address in brackets, e.g. "MAX! device Living room (0A1B2C)"; the name is also at the end of the title. The name is the one of the entity with the attribute `device_rf_address` (thermostats), otherwise the device name you set, otherwise the shortest entity name of the device. The app reads the names through the Home Assistant template API (`homeassistant_api`) and keeps them for 10 minutes; without a name (or outside Home Assistant) only the address is shown.

**Why it failed** is in the notification title, the log and the attributes `config_status`/`command_status` (`reason`, `detail`):

| `reason` | State | Title of the notification | Meaning |
|---|---|---|---|
| `no_ack` | `not_acknowledged` | MAX! command not acknowledged (no answer from the device) | sent 3 times, the device did not answer: radio, distance, batteries; not the duty cycle |
| `ack_timeout` | `not_acknowledged` | same | a config change got no Ack within the safety timeout |
| `duty_cycle` | `not_sent` | MAX! command not sent (duty cycle limit) | the CUL had too few credits (1 % airtime) until `command_timeout`; `detail` has the credits and the wait |
| `cul_busy` | `not_sent` | MAX! command not sent (CUL busy) | the CUL's send queue stayed full |
| `cul_not_ready` | `not_sent` | MAX! command not sent (CUL not answering) | the CUL did not answer the credit query |
| `queue_timeout` | `not_sent` | MAX! command not sent (queue timeout) | the command waited behind other commands until `command_timeout` |
| `queue_full` | `not_sent` | MAX! command not sent (queue full) | the bridge's own command queue was full when the command arrived |

When the first try went out and a later try could not be sent, the state is `not_acknowledged` and `reason` says why the next try was not sent (e.g. `duty_cycle`). A message with a wakeup preamble costs about 1 % of an hour's credits, so the CUL can send about 34 of them per hour; renewing a boost every few minutes uses most of that.

**Climate attribute `command_status`:** the state of the last SetTemperature command (setpoint, mode, preset, boost, vacation): `{"state": "not_sent", "command": "Set Preset boost", "at": "2026-11-17T18:45:15.000+01:00", "reason": "duty_cycle", "detail": "not sent: duty cycle limit (1 % airtime), credits 133, needed 200, waited 1m9s"}`. States: `pending`, `acknowledged`, `not_acknowledged`, `not_sent`. Not kept across a restart.

The WakeUp (`0xF1`) goes before the first message of a config, link, group or display command, once per command, unless the device was heard in the last 45 s. SetTemperature (setpoint, mode, presets, boost, vacation) goes out without one, like FHEM: the CUL sends every telegram with a 1 s wakeup preamble, which reaches a sleeping thermostat by itself (tested on thermostats quiet for up to 43 minutes). A WakeUp costs as much airtime as the command itself.

## Set Temperature Verification

To improve reliability for "Set Temperature" commands (Type `0x40`), a verification mechanism is implemented:

1.  **Tracking**: When a set temperature command is sent, the bridge starts tracking the expected value for that device.
2.  **Verification**: Every incoming status packet (`0x70`, `0x40`, `0x02`, etc.) from the device is checked:
    -   If the reported temperature matches the expected value, the verification is marked successful.
    -   If the reported temperature *differs*, the system continues waiting.
3.  **Timeout & Retry**: If no matching confirmation is received within the configured `TX_CHECK_PERIOD` (default 1 minute), the command is considered failed (e.g., lost packet) and is automatically resent once.
4.  **Priority**: If a user manually changes the temperature on the device immediately after an MQTT command, the verification logic sees a mismatch. It will wait for the `TX_CHECK_PERIOD` to expire and then automatically resend the MQTT command to enforce the requested value (as the verification target is always the last sent command).

## Waiting for duty cycle credits

A command that finds too few credits (`duty_cycle_min_credits`) or a busy CUL queue (`max_cul_queue`) is not dropped at once:
the bridge queries the credits again every 15 s and sends it as soon as there are enough.
Only after `command_timeout` (default `1m`) the command is dropped and the old state is restored in Home Assistant.
The CUL refills about one credit per second; a message with wakeup preamble costs about 100.
The **Duty Cycle** sensor shows the used part of the CUL's credit maximum in % (0 % = full budget).

Week profile messages are a bulk transfer: they are never discarded for lack of credits, and setpoint, mode or config commands sent in the meantime go first. They are only sent while the credits are above `duty_cycle_min_credits` plus `week_profile_reserve_percent` (default 20 %) of the CUL's credit maximum, so a direct change can still be sent at once. The maximum depends on the firmware: culfw saves up 900 credits (200 + 180 = 380 with the defaults), a-culfw 3600 (200 + 720 = 920). The bridge reads it from the CUL's version line and raises it when a credit report shows more.
If a week profile message still waits after 60 minutes, the app shows a persistent notification in Home Assistant (it keeps waiting); the notification is removed when the profile was sent. This uses the Home Assistant API of the Supervisor (`homeassistant_api`); a bridge running outside Home Assistant only logs it.

## TX Flow Diagram

```mermaid
sequenceDiagram
    participant MQTT as MQTT Handler
    participant TM as TransmissionManager
    participant VM as VerificationManager
    participant Transport as CULTransport
    participant CUL as CULDevice
    participant Thermo as Thermostat

    Note over MQTT, VM: 1. Command Initiation
    MQTT->>TM: Enqueue(deviceID, cmd)
    MQTT->>VM: Start Verification Timer (tx_check_period)

    Note over TM, Thermo: 2. Transmission (Fire & Forget)
    TM->>TM: Check credits (X query)
    loop Insufficient credits or CUL busy
        TM->>TM: Wait and query again (every 15 s)
    end
    alt Still waiting after command_timeout (not for week profiles)
        TM-->>MQTT: Drop command, Restore State (Rollback)
    else Credits OK
        TM->>Transport: TX command (Zs...)
        Transport->>CUL: Send (USB serial or TCP)
        
        opt LOVF Response (TX buffer overflow)
            CUL-->>Transport: "LOVF"
            Note right of Transport: Log Warning Only
        end

    end

    Note over TM, Thermo: 3. Async Verification
    loop Every received packet
        Thermo-->>CUL: Status / Ack
        CUL-->>Transport: RX Data
        Transport-->>TM: Parse and Update State
        TM->>VM: CheckVerification(receivedTemp)
        
        alt Match Target
            VM->>VM: Success! Stop Timer
        else Mismatch
            VM->>VM: Keep Waiting
        end
    end

    opt Timer Timeout (Verification Failed)
        VM->>TM: Trigger Resend (Retry)
    end
```

## Protocol Details

This bridge implements the following filter of message types.

**Disclaimer**: The MAX! protocol is not public and the following information is based on reverse engineering done by AI. So I can't really say for sure if this is correct.

### Supported Message Types

-   **Wall Thermostat State (`0x70`)**:
    -   **Description**: The primary status message from Wall Mounted Thermostats.
    -   **Why**: Contains the authoritative Mode, Valid Setpoint, and Battery status for the room.
-   **Wall Thermostat Control (`0x42` / `0x40`)**:
    -   **Type 0x42**: Sent when adjustments are made directly on the device (e.g., turning the wheel).
    -   **Type 0x40**: Set Temperature/Mode packet. When received from a device, it indicates a manual change (button press/wheel turn).
    -   **Why**: Accepted by the bridge to provide immediate feedback on manual changes in Home Assistant.
-   **Acknowledgements (`0x02`)**:
    -   **Description**: Acks with a payload length $\ge$ 4 bytes.
    -   **Why**: Provides immediate confirmation of Mode and Setpoint changes. Packets with length $\ge$ 6 bytes also contain the Actual Temperature.
-   **Radiator Thermostat State (`0x60`)**:
    -   **Description**: Periodic status updates from radiator valves.
    -   **Why**: Accepted to monitor Battery State and confirm receipt of commands sent directly to valves.
    -   **Valve position**: Byte 1 of the payload is the valve opening in % (FHEM `valveposition`). It is published retained on `max/<id>/valve` and exposed as sensor *Valve Position*. Acks (`0x02`) from a radiator thermostat carry the same layout and update the value too; for wall thermostats this byte is the display flag and is ignored. A device counts as radiator thermostat once a `0x60` was received since the bridge started.
    -   **Note**: Radiator thermostats only send their state when something changes (valve moves, setpoint changes), so the value can stay unchanged for a long time.
-   **RF error bit**: Bit 6 of the status byte (`0x02`/`0x60`/`0x70`) is published as `rf_error` in `max/<id>/state` and exposed as diagnostic binary sensor *RF Error*.

-   **Shutter Contact State (`0x30`)**:
    -   **Description**: Sent by window/door contacts on every change. One payload byte: bits 0-1 ≠ 0 → open, bit 6 RF error, bit 7 battery low (FHEM `10_MAX.pm`).
    -   **Why**: Published as `{"window": "open|closed", "battery": "ok|low", "rf_error": false}` retained on `max/<id>/state`; discovery creates the binary sensors *Window*, *Battery* and *RF Error* (no climate/config entities).
    -   **Repeats**: The contact sends the same message (same counter) to the gateway and to every linked thermostat; repeats within 10 s are processed once.
    -   **Pairing**: As for thermostats (`max/bridge/pair`). Link the contact with the thermostat(s) in both directions (see README, partner type 4), so the thermostat applies its window-open temperature.

-   **Push Button State (`0x50`)**:
    -   **Description**: Sent by the MAX! eco push button on every press, no cyclic status. Two payload bytes: byte 0 bit 6 RF error, bit 7 battery low; byte 1 = `1` comfort (sun) button, `0` eco (moon) button (FHEM `10_MAX.pm`).
    -   **Event**: Each press is published as `{"event_type": "comfort"}` or `{"event_type": "eco"}` on `max/<id>/event` (not retained) for the event entity *Button*. Use it as trigger in automations (trigger `state` on the event entity, condition on the attribute `event_type`).
    -   **State**: `{"button": "comfort|eco", "battery": "ok|low", "rf_error": false}` retained on `max/<id>/state`; discovery creates the binary sensors *Battery* and *RF Error* (no climate/config entities).
    -   **Nothing switched**: The bridge sends nothing to thermostats because of a press. Thermostats react only if the button is linked with them (partner type 5).
    -   **Repeats**: A repeat with the same counter within 10 s is processed once.
    -   **Pairing**: As for thermostats (`max/bridge/pair`), then press both buttons of the push button for more than 3 seconds. Before it is paired, the button sends to the broadcast address and is ignored as unknown device.

### Ignored Message Types

-   **Short Acknowledgements (`0x02`)**:
    -   **Description**: Acks with payload length &lt; 4 bytes (no full thermostat state).
    -   **Reason**: Still used to **confirm pending config TX** (Ack tracker); climate state is not updated from short Acks.

## Device Configuration

After pairing, devices expose Home Assistant MQTT discovery entities with `entity_category: config`. Values are retained on `max/<id>/config`.

### Push / Ack confirmation (no polling)

CUL delivers device Acks as soon as the thermostat answers. Flow:

1. HA writes a config Number/Select (or climate preset)
2. Bridge sends the radio command and optimistically updates retained MQTT state
3. Device Ack (`0x02`) with the message counter of the command confirms; bridge re-publishes authoritative state
4. Without an Ack the message is sent again up to 3 times; after the last try the previous values are restored (safety net: at the latest 2 minutes plus `command_timeout` after the change)

**Was it acknowledged?** Config values are shown at once, before the device acknowledged them. The climate attribute `config_status` shows the state of the last change of each kind of config: `{"valve": {"state": "acknowledged", "field": "boost_duration", "at": "2026-11-10T06:23:39.898+01:00"}, "temperatures": {...}}`. Kinds: `temperatures` (`0x11`), `valve` (`0x12`), `group`, `display`. States: `pending` (sent, waiting for the Ack), `acknowledged`, `not_acknowledged` (sent, no Ack; previous values restored), `not_sent` (the bridge could not send it, e.g. duty cycle; previous values restored). A failed change also has `reason` and `detail` (see "Why it failed" above). To wait in Home Assistant until a change arrived, compare `at` (with milliseconds) with the time the change was sent (`sent_at: "{{ now().isoformat() }}"` right before sending), e.g. before starting a boost with a new boost valve position:

```yaml
- wait_template: >-
    {% set s = (state_attr('climate.bedroom', 'config_status') or {}).get('valve', {}) %}
    {{ s.get('state') in ['acknowledged', 'not_acknowledged', 'not_sent'] and as_datetime(s.get('at')) >= as_datetime(sent_at) }}
  timeout: "00:01:00"
```

The state is not kept across a restart of the app.

There is no “query all config” over CUL: MAX! devices cannot be asked for their settings.

### Unknown config values (import first)

The temperature group (`0x11`: comfort, eco, max, min, measurement offset, window open temperature and duration) and the valve group (`0x12`: boost duration and valve position, decalcification day and hour, max valve setting, valve offset) are always sent complete.
As long as the bridge does not know a device's real values, the config entities show *unknown*, and changing a single value is refused (error in the log) – it would overwrite the device's other settings with defaults.
The presets eco and comfort are refused for the same reason.

Tell the bridge the real values once, e.g. from your MAX! Cube or FHEM, with a complete group (or both):

```bash
# store only, nothing is sent to the device
mosquitto_pub -t "max/0A1B2C/config/import" -m '{"comfort_temp": 21, "eco_temp": 17, "max_temp": 30.5, "min_temp": 4.5, "measurement_offset": 0, "window_open_temp": 12, "window_open_duration": 15, "boost_duration": 5, "boost_valve_position": 80, "decalc_day": "Sat", "decalc_hour": 12, "max_valve_setting": 100, "valve_offset": 0}'
```

`max/<id>/config/set` takes the same JSON, stores it and sends it to the device (for new devices, or to reset all values at once).
`window_open_duration` is in minutes (steps of 5), `decalc_day` is `Sat` … `Fri`.

> **Important**: Don't change many config values in a short time — duty-cycle credits will block TX.

### Climate presets

Presets on the climate entity, as in the MAX! Cube integration (HVAC modes remain `auto` / `heat` / `off`):

| Preset | Sends | Shown when |
|---|---|---|
| `comfort`, `eco`, `Window Open` | that temperature from the device config, mode kept (auto: until the next switch point; from boost/vacation: manual, see `keep_mode_after_boost` for a boost) | the setpoint equals it |
| `On` | 30.5 °C (valve fully open), mode kept | the setpoint is 30.5 °C |
| `boost` | boost mode (`0x40` with temperature 0) | the device is in boost |
| `none` | in boost: back to the mode and setpoint from before the boost (from auto: week program, see `keep_mode_after_boost`); otherwise auto (week program) | none of the above |

`comfort`, `eco` and `Window Open` need known config values ([import](#unknown-config-values-import-first)); `Window Open` is also what a linked shutter contact sets when the window opens.

**Setpoint during a boost (`keep_mode_after_boost`):** by default a new setpoint sent during a boost switches the thermostat to manual mode, where it stays until `auto` is chosen. With `keep_mode_after_boost: true` a new setpoint ends the boost and the thermostat returns to the mode from before it: auto keeps the setpoint until the next switch point, manual keeps it for good. Manual mode only comes from choosing it (`heat`, or on the device), also during a boost. If the mode from before the boost is not known, the bridge uses auto. The climate attribute `mode_before_boost` (`auto` or `heat`) shows during a boost what applies after it; the climate entity itself shows `heat` then.

**End of a boost:** a boost that runs out on the thermostat keeps a setpoint that was set in auto mode before it. A boost ended from Home Assistant with preset `none` returns to the week program; with `keep_mode_after_boost: true` it keeps that setpoint too, as long as no switch point has passed since the boost started and the bridge knows the [week profile](#week-profile-0x10); otherwise the week program applies.

### Vacation mode

Holds a temperature until a date/time; afterwards the thermostat returns to auto (week program) by itself, without the bridge.

| Topic | Payload | Effect |
|-------|---------|--------|
| `max/<id>/vacation/set` | `{"temperature": 12, "until": "2026-11-02 18:00"}` | Vacation mode, 12 °C until 2 Nov 2026 18:00 |
| `max/<id>/vacation/set` | `{"until": "2026-11-02 18:00"}` | Same with the device's eco temperature (only when it is known, see [Unknown config values](#unknown-config-values-import-first)) |
| `max/<id>/vacation/set` | `off` | End early: auto with the week program temperature |

- `until` is local time as `YYYY-MM-DD HH:MM` (also `T` as separator and seconds, as Home Assistant `input_datetime` states). The device only knows full and half hours: minutes are rounded down to `:00`/`:30`. It must be in the future.
- `temperature`: 4.5–30.5 °C, step 0.5.
- The device needs the correct time (time sync, see above).
- In vacation mode `max/<id>/state` contains `"mode": "vacation"` and `"until": "2026-11-02 18:00"`; the climate entity shows HVAC mode `off` and the "Vacation Until" sensor the end date. A new setpoint, preset or HVAC mode from Home Assistant also ends vacation mode.

Example Home Assistant script action:

```yaml
action: mqtt.publish
data:
  topic: max/0A1B2C/vacation/set
  payload: '{"temperature": 12, "until": "{{ states(''input_datetime.vacation_end'') }}"}'
```

### ConfigTemperatures (`0x11`)

| Entity | Range | Notes |
|--------|-------|--------|
| Eco / Comfort Temperature | 4.5–30.5 °C | Stored preset values |
| Min / Max Temperature | 4.5–30.5 °C | Device limits |
| Measurement Offset | −3.5–+3.5 °C | Calibration |
| Window Open Temperature | 4.5–30.5 °C | 4.5 = Off (disable) |
| Window Open Duration | 0–60 min (step 5) | Drop detection window |

### ConfigValve (`0x12`, radiator thermostats)

| Entity | Notes |
|--------|--------|
| Boost Duration | 0, 5, 10, 15, 20, 25, 30, 60 min |
| Boost Valve Position | 0–100% (step 5) |
| Decalcification Day / Hour | Sat–Fri, 0–23 |
| Max Valve Setting / Valve Offset | 0–100% |

### Other

- **Display Mode** (wall thermostats only): Setpoint vs Actual (`0x82`). Radiator thermostats have no such setting; the bridge offers the select only for wall thermostats, removes it from radiator thermostats and ignores `display_mode/set` for them
- **Group ID**: 0–255 (`0x22` / remove at 0)
- **Disassociate Partner**: text `PARTNER` or `PARTNER:type` (`0x21`)
- **Factory Reset**: button (`0xF0`) — destructive
- **Forget Device**: button → `max/<id>/forget/set` (any payload, not retained). The bridge removes the device from its memory and from `devices.json` and clears its retained topics (`max/<id>/state`, `attributes`, `config`, `valve`, `programme`, `week_profile/…` and every Home Assistant discovery topic of the device), so its entities disappear from Home Assistant and do not come back after a restart. Nothing is sent to the device: a device that still talks to the gateway, or is paired again, is created again. To remove a real device for good, press Factory Reset first (and Disassociate it at its link partners). For a device without entities (e.g. a phantom from garbled lines): `mosquitto_pub -t max/<id>/forget/set -m 1`. The log shows "Device forgotten" with the number of cleared discovery topics; if it shows an error instead (devices.json not writable, a topic not confirmed by the broker), press the button again
- **Week Profile Monday … Sunday**: one text entity per day in FHEM syntax, see [Week profile](#week-profile-0x10)
- **Bridge Pairing**: button on the bridge device → `max/bridge/pair`

### Week profile (`0x10`)

Each day has up to 13 control points "temperature until time"; the last one ends at 24:00.
MAX! devices cannot be asked for their week profile, so the bridge shows the last one it sent or imported (unknown until then).
A newly paired thermostat without a saved or imported profile therefore has no `programme` attribute: send a complete week once with `programme/set` (example in the [README](https://github.com/dktzde/max2mqtt/blob/main/max2mqtt/README.md#pairing-and-linking)). Do not use `programme/import` for this unless the thermostat really has that profile: imported days count as known and are not sent when unchanged.

| Topic | Payload | Effect |
|---|---|---|
| `max/<id>/week_profile/<day>/set` | `17,06:00,21,22:00,17` (FHEM syntax: temperature, until, …, last temperature until 24:00) | send one day |
| `max/<id>/programme/set` | `{"day":"monday","slots":[{"temp":17,"until":"06:00"},{"temp":21,"until":"22:00"},{"temp":17,"until":"24:00"}]}` (like the MAX! Cube integration's `set_programme` service), or a whole week `{"monday":[…],"tuesday":[…]}` | send |
| `max/<id>/programme/import` | whole or part of a week in the same format | store only, nothing is sent (e.g. the profile your MAX! Cube showed) |
| `max/<id>/week_profile/set` | `{"Mon":{"time":["06:00","22:00","24:00"],"temp":[17,21,17]}}` (older format, `time` = until) | send |

`<day>` is `monday` … `sunday`. Days that did not change are not sent again.
A day with up to 7 control points takes one radio message, more take two. Messages wait for duty cycle credits if needed.
Each message waits for the device's Ack before the next one is sent (at most 5 s, usually about 2 s) and is sent again up to 3 times without one. If a day is still not acknowledged, the bridge forgets it (unknown, so the next `programme/set` sends it again instead of skipping it as unchanged) and shows a persistent notification in Home Assistant.
**Day groups:** when Monday to Friday get the same control points in one command, they go out as one message with day number 8, the same for Saturday and Sunday with day number 7, so a whole week takes 2 messages instead of 7; the same control points on all seven days go out as one message with day number 9 (Monday to Sunday). A radiator thermostat does the same itself when its week program is edited on the device: it sends the program to its linked thermostats as two messages, day 8 (Monday to Friday) and day 7 (Saturday/Sunday), or as one message with day 9 after Mo-So was edited; found by listening with a CUL, not documented by FHEM or the Cube protocol. If a device does not acknowledge a group message, the bridge forgets those days and sends single days to that device until the app restarts.
State: `max/<id>/week_profile/<day>` (FHEM syntax, shown by the text entities) and `max/<id>/programme` (whole week, MAX! Cube format).
**Was it acknowledged?** The climate attribute `programme_status` shows, for each day sent since the app started, `pending` (sent, waiting for the device), `acknowledged` (the device acknowledged every message of that day) or `not_acknowledged` (no Ack after 3 tries), each with the time it was set: `{"monday": {"state": "acknowledged", "at": "2026-11-05T09:41:43+01:00"}}`. Days that were only imported or skipped as unchanged keep their previous state. The state is not kept across a restart of the app.

### After a restart

The bridge keeps its device data in `/data/devices.json` (the app's persistent folder): last state (mode, setpoint, actual temperature), valve position, room/group ID, device type, config values and whether they are known, and the week profile.
It is written at most every 30 s when something changed, and on shutdown. Standalone (Docker): set `DEVICE_DATA_FILE` to a persistent path.
Only a device the bridge has never heard of starts as `heat` (manual) until its first status message.

### Debug logging

Set `log_level: debug` in the app options (or `LOG_LEVEL=debug`). That enables:

- Raw CUL RX lines and credit reports
- Full MAX packet headers (`dst`, `group`, `flag`, `cnt`, raw hex)
- SetTemperature encoding (`mode_bits`, `payload_byte`, `gateway_id`, wake-up decision)
- TX packet field breakdown and pending Ack tracking

Keep `info` for normal operation; debug is verbose.

### SetTemperature / mode not applying

1. **`gateway_id` must match the address used when devices were paired** (FHEM `CUL_MAX` / previous cube). RX works regardless; TX is only accepted from the paired master. Check logs: `Queueing TX` shows the source embedded in `hex` (bytes after type `40`).
2. After RX, the bridge learns each device’s **room group ID** and sends SetTemperature with flag `0x04` when group ≠ 0.
3. Radiator valves sleep: the bridge sends **WakeUp** before SetTemperature if the device has been quiet. Prefer commanding after you see a `Parsed Packet` from that device.
4. Look for `CUL TX` / `TxMgr: TX dispatched`, then either `Short Ack applied pending setpoint` or `Parsed Packet` from the device. Verification failure with **no** Ack lines means the radio/master address did not reach the device.
5. Switch to `log_level: debug`, reproduce one setpoint change, and capture the `SetTemp encoding` / `TX packet fields` / `RX` lines.

`fakeSCaddr` / `fakeWTaddr` are FHEM-only CUL_MAX attributes (virtual shutter contact / wall thermostat). max2mqtt does not use them for SetTemperature.

## App Configuration


### Mode after a boost (`keep_mode_after_boost`)

Default `false`: a setpoint sent during a boost switches to manual mode, as in versions up to 1.10.0. `true`: the thermostat keeps auto or manual mode from before the boost, see [Climate presets](#climate-presets). Standalone Docker: environment variable `KEEP_MODE_AFTER_BOOST=true`.

### Automatic pairing (`auto_pairing`)

A device that looks for a gateway is normally answered only while the pairing window is open (`max/bridge/pair`, 60 s).

| Value | Answered without the window |
|---|---|
| `off` (default) | nothing |
| `known` | devices the bridge already knows (e.g. a thermostat after a factory reset) and devices that ask for this gateway |
| `all` | as `known`, plus every new device that is not looking for another gateway |

With `all`, a neighbour's MAX! device is paired too if it is in pairing mode within range. A device that asks for another gateway needs a factory reset first.

With `known` and `all` the bridge also sends the stored [week profile](#week-profile-0x10) as soon as the device acknowledged the pairing (also when it was paired with the window open). A factory reset deletes the device's other settings too: Home Assistant still shows the last known temperatures and valve settings, so send them again, link window contacts and wall thermostats again, set the group ID if you use one, and select `auto`. The log shows "Device paired" and "Sending the stored week profile after pairing"; the attribute `programme_status` shows whether the days were acknowledged.

Standalone Docker: environment variable `AUTO_PAIRING=known`.

### Firmware and serial number

A device sends its firmware version and serial number only when it looks for a gateway, and cannot be asked for them. The bridge keeps them from then on and shows them on the Home Assistant device page and, for thermostats, as the climate attributes `firmware` and `serial`. For a device that is already paired: start pairing on it once (thermostat: hold boost). This works with every value of `auto_pairing`; the device page follows with the next status message of the device.

### Unknown devices (`accept_unknown_devices`)

A device the bridge does not know yet (not in `/data/devices.json`, not heard since the start) is created only from a telegram addressed to the gateway (`gateway_id`), or after it was paired with the bridge (`max/bridge/pair`). Its telegrams to other devices or to the broadcast address are ignored and logged once (`Ignored telegrams from an unknown device`). This keeps garbled radio lines and the neighbour's thermostats out of Home Assistant. Set `accept_unknown_devices: true` to create every device heard, as before (e.g. thermostats that are only linked to each other and never paired).
### Watchdog and restart

There is no watchdog endpoint configured in the app nor there is a healtcheck configured in Dockerfile. So, we only rely on the containers Exited state, which signals that the main process (PID 1) of the container has died. If you want to automatically restart the app in such case, then activate the Watchdog button on the app's Info page.

A CUL that hangs without closing the connection is handled inside the bridge (see the transport section above: reconnect after 2.5 minutes without a line).

### Finding your Serial Port

On Linux, it is recommended to use the persistent `by-id` path so the device remains found even after reboots or unplugging.

Run this command:
```bash
ls -l /dev/serial/by-id/
```

You should see something like:
`usb-busware.de_CUL868-if00 -> ../../ttyACM0`
Or for a Nano CUL:
`usb-SHK_NANO_CUL_868-if00-port0 -> ../../ttyUSB0`

Use the full path in your config:
`/dev/serial/by-id/usb-SHK_NANO_CUL_868-if00-port0`

### Network CUL (TCP)

If your CUL is reachable over the network (CUN/CUNO, ESP/ser2net bridge, etc.), set `serial_port` to a URL instead of a device path.

**App options example:**

```yaml
serial_port: "tcp://192.168.1.50:2323"
baud_rate: 38400
mqtt_broker: "tcp://homeassistant.local:1883"
gateway_id: "123456"
log_level: "info"
```

**URL rules:**

- Prefer `tcp://host:port` (e.g. `tcp://192.168.1.50:2323`). Port is required.
- `telnet://host:port` works as an alias (same raw TCP dial; no Telnet IAC negotiation).
- Host may be an IP or DNS name reachable from the Home Assistant host / app network.
- `baud_rate` is ignored for network CULs; leave the default.
- Do **not** map USB devices under the app's hardware settings when using TCP.

**Successful connect** appears in the log as:

```text
Opened CUL TCP connection addr=<host>:<port>
```

followed by init commands `V`, `Zr`, `Za<gateway_id>` and `X` (same as USB).

## Troubleshooting

### Garbled CUL lines

The log shows `Garbled CUL line dropped: no MAX! telegram has this length` when the CUL delivers a line that cannot be a MAX! telegram: its length byte is above 0x19 (the longest telegram is a week profile part with 7 points) or does not fit the bytes that follow (one extra RSSI byte is allowed). A MAX! Cube with a-culfw did this when several devices sent at the same time: several telegrams glued into one line with the length byte 0x1A-0x1D, or one telegram split over two lines. Single lines are harmless (a lost Ack is sent again). After 5 within 2 minutes the bridge reconnects to the CUL and shows the persistent notification `max2mqtt_cul_garbled`; if it comes back, unplug the CUL (power) for a few seconds. It is removed after 10 minutes without a garbled line.

### Cannot open CUL / reconnect loop

- **USB:** Confirm the device path exists inside the app (`/dev/serial/by-id/...`) and that the app has access to the stick.
- **TCP:** Confirm another host can open `host:port` (firewall, correct port — often `2323`). Check the log for `Failed to connect to CUL over TCP` or `Invalid CUL network URL`.
- The bridge retries every few seconds after a failed open or a dropped connection.

### LOVF Error

If you see a LOVF error in the logs, it means that the CUL stick is full and cannot accept any more commands. The bridge only logs a warning and does not restore any former state nor does it stop sending commands. This is an indicator to better increase the credit threshold configuration parameter "duty_cycle_min_credits". 

## Standalone Docker Deployment

```bash
# Build the image
docker build -t max2mqtt .

# USB CUL
docker run -d \
  --device=/dev/ttyACM0 \
  -e MQTT_BROKER=tcp://192.168.1.10:1883 \
  -e SERIAL_PORT=/dev/ttyACM0 \
  max2mqtt

# Network CUL (no --device needed)
docker run -d \
  -e MQTT_BROKER=tcp://192.168.1.10:1883 \
  -e SERIAL_PORT=tcp://192.168.1.50:2323 \
  max2mqtt
```
For a USB CUL, `--device /dev/ttyACM0` must match `SERIAL_PORT` so the container can access the host serial device.
For a network CUL, set `SERIAL_PORT=tcp://host:port` and omit `--device`.
Also see the configuration section in Readme for the full list of environment variables.

## Development

The project is written in Go. To build locally:

```bash
go mod download
go build -o max2mqtt .
```

### Cross-Compilation for Linux

If you are building on macOS/Windows for a Linux host (e.g., Raspberry Pi or Debian Server):

**For Standard Linux (AMD64/x86_64):**
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o max2mqtt-linux-amd64 .
```

**For Raspberry Pi 3/4/5 (64-bit ARM / aarch64):**
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-w -s" -o max2mqtt-linux-arm64 .
```

**For Older Raspberry Pi / 32-bit OS (ARMv7 / armv7l):**
```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-w -s" -o max2mqtt-linux-armv7 .
```

## Testing

The `test` directory contains configuration files and scripts to help verify the reliability of the bridge, specifically for thermostat operations within Home Assistant.

### Thermostat Setpoint Test

A comprehensive test script is provided to verify that "Set Temperature" commands are correctly applied to your thermostats over a longer period. This is useful for checking connection reliability and the bridge's verification logic.

The test setup consists of two parts:

#### 1. Input Helpers (`test/input_helpers.yaml`)

This file defines the necessary helpers to track the test state and statistics.
Add the contents of `test/input_helpers.yaml` to your Home Assistant `configuration.yaml` file:
*Note: You must restart Home Assistant after adding these helpers.*

#### 2. Test Script (`test/thermostat_test_script.yaml`)

This script runs the actual test logic. It performs the following actions:
-   Runs for a configurable duration (default: 1 hour).
-   In each cycle, it sets a random temperature (between 16°C and 25°C) for two configured thermostats.
-   Waits for a propagation delay (default: 120s) to allow the command to reach the device and the device to report back its new state.
-   Verifies if the reported temperature matches the setpoint.
-   Increments success/failure counters and sends notifications on failure or completion.

#### Setup Instructions

1.  Open `test/thermostat_test_script.yaml`.
2.  **Configure the variables** at the top of the file:
    -   `thermostat_1` and `thermostat_2`: Replace with your actual thermostat entity IDs (e.g., `climate.wall_thermostat_living_room`).
    -   `wait_seconds`: Adjust if you need more or less time for propagation.
3.  Copy the entire content into your Home Assistant `scripts.yaml` file (or append it if you already have scripts).
4.  Reload Scripts in Home Assistant (Developer Tools -> YAML -> Scripts).

#### Running the Test

trigger the script `script.thermostat_setpoint_test` via Developer Tools > Services or create a button in your dashboard.

#### Monitoring

-   You can watch the counters `counter.thermostat_test_success` and `counter.thermostat_test_failure` in real-time.
-   The `input_boolean.thermostat_test_running` will be `on` while the test is active.
-   You will receive a persistent notification in Home Assistant upon test completion or if a specific check fails.
