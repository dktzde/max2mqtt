## 1.12.0

<sub>2026-12-26</sub>

- **Pairing without opening the window, new option `auto_pairing`** (default `off`, nothing changes): `known` answers a device the bridge already knows, e.g. a thermostat after a factory reset, and a device that asks for this gateway, at any time. FHEM does the same. `all` answers every device that is not looking for another gateway, also new ones. So starting the pairing on the device is enough. The pairing button (`max/bridge/pair`) keeps working with every value
- **Week profile sent again after pairing** (with `known` or `all`): when a device acknowledged the pairing, the bridge sends the stored week profile, because a factory reset deletes it in the device. Days without an Ack stay stored and are sent again at the next pairing. After a reset the bridge also forgets the device's room (group ID), which the device lost too. Temperatures, valve settings, links and the mode are not restored: set them again and select `auto`
- **Firmware version and serial number:** shown on the Home Assistant device page and as climate attributes `firmware` and `serial`. A device sends them only when it looks for a gateway, so for paired devices they appear after starting pairing on the device once

## 1.11.1

<sub>2026-12-24</sub>

- **Boost behaviour of 1.11.0 is now an option, off by default:** `keep_mode_after_boost`. Without it the bridge does what it did up to 1.10.0: a setpoint sent during a boost switches the thermostat to manual mode, preset `none` returns from auto mode to the week program. Existing automations therefore keep working without a change. With `true` the bridge behaves as described under 1.11.0, including the attribute `mode_before_boost`

## 1.11.0

<sub>2026-12-23</sub>

- **Setpoint during a boost keeps the mode:** a new setpoint (or the presets `comfort`, `eco`, `Window Open`, `On`) sent during a boost no longer switches the thermostat to manual mode for good. It returns to the mode from before the boost: auto with the new setpoint until the next switch point, or manual if it was manual before. Choosing `heat` during a boost still switches to manual, also when the setpoint follows immediately. If the mode from before the boost is not known, the bridge uses auto. A setpoint in vacation mode still switches to manual
- **Preset `none` keeps a changed setpoint:** ending a boost from Home Assistant returned to the week program temperature even when another setpoint had been set in auto mode before the boost. The bridge now sends that setpoint again, unless a switch point has passed or the week profile is not known. A boost that runs out on the thermostat already kept it
- **Week profile not acknowledged before a restart:** the bridge remembers these days. Setting the same points again now sends them instead of skipping them as unchanged
- **New climate attribute `mode_before_boost`** (`auto` or `heat`), only during a boost: what applies after it. The climate entity shows `heat` during every boost

## 1.10.0

<sub>2026-12-14</sub>

- **Eco push button as entity:** the MAX! eco push button (PushButtonState `0x50`) is no longer ignored. Each press appears as event entity *Button* with the event types `comfort` and `eco` (`max/<id>/event`, not retained), for automations; battery and RF error appear as binary sensors, plus "Forget Device". The bridge sends nothing to thermostats because of a press. Pair it like a thermostat (`max/bridge/pair`, then both buttons for more than 3 seconds)
- **Discovery after an MQTT reconnect:** shutter contacts and push buttons publish their Home Assistant discovery again with their next message after the bridge reconnected to MQTT. A discovery sent while the connection was down was lost before, and the entities stayed missing until the next start

## 1.9.4

<sub>2026-12-13</sub>

- **AppArmor profile enforced:** the app's own AppArmor profile from 1.9.3 now blocks what it does not allow, instead of only logging it (complain mode ended). The rules stay the same as Docker's default profile (docker-default of Docker 29), so the app may do exactly what it could do before. Blocked actions appear in the host journal as `apparmor="DENIED"`

## 1.9.3

<sub>2026-12-07</sub>

- **Own AppArmor profile, in complain mode:** the app brings its own AppArmor profile (`apparmor.txt`) instead of Docker's default profile. Its rules are the same as Docker's default profile (docker-default of Docker 29), so the app may do exactly what it could do before. For a test phase the profile runs in complain mode: what it would block is only logged in the host journal (`apparmor="ALLOWED"`).

## 1.9.2

<sub>2026-11-18</sub>

- **Display Mode only for wall thermostats:** the select "Display Mode" (Setpoint/Actual, command `0x82`) is offered only for wall thermostats. Radiator thermostats always show the setpoint; the command does nothing there (Cube protocol, S-Message command 82: "Command only works on wall thermostats"). Earlier versions offered it for every device; the bridge now removes it from radiator thermostats (clears the retained discovery once per start) and ignores `display_mode/set` for them. A device whose type is not known yet keeps its entity until the type is known. Found on 2026-11-18 by the maintainer: the original MAX! software has this setting only for wall thermostats

## 1.9.1

<sub>2026-11-18</sub>

- **Notifications name the device:** the notifications about a device (command not acknowledged or not sent, week profile not acknowledged, week profile waiting) show the name Home Assistant gives it, with the radio address in brackets, e.g. "MAX! device Living room (0A1B2C)", and the name at the end of the title. The bridge reads the names through the Home Assistant template API: the entity with the attribute `device_rf_address` (thermostats), otherwise the device name set by the user, otherwise the shortest entity name of the device. It keeps them for 10 minutes; without a name the notification shows the address as before. Asked for on 2026-11-18: the address alone did not say which thermostat was meant

## 1.9.0

<sub>2026-11-18</sub>

- **Notification of an unacknowledged command removed after a restart too:** the first acknowledged command of each device after the start of the add-on removes `max2mqtt_command_unacked_<id>`. Before, the bridge forgot on a restart that it had shown the notification, and it stayed until dismissed by hand. Found on 2026-11-18 after the update to 1.8.0
- **Forget a device:** new button "Forget Device" (`max/<id>/forget/set`): the bridge removes the device from its memory and from `devices.json` and clears its retained MQTT topics, including all Home Assistant discovery topics, so it does not come back after a restart. Nothing is sent to the device (Factory Reset does that). Asked for on 2026-11-18 to remove the phantom devices that garbled CUL lines had created

## 1.8.0

<sub>2026-11-17</sub>

- **Error messages say why a command failed:** the notification title, the log and the climate attributes tell a device that did not answer (`no_ack`: "MAX! command not acknowledged (no answer from the device)") from a command the bridge could not send (`duty_cycle`: "MAX! command not sent (duty cycle limit)", with credits and wait; also `cul_busy`, `cul_not_ready`, `queue_timeout`, `queue_full`). Found on 2026-11-17: a boost renewed every four minutes used up the 1 % airtime, three later commands were dropped, and the notification read like a device that did not answer
- **`config_status`** entries of a failed change have `reason` and `detail`; a change that was never sent has the new state `not_sent` (before: `not_acknowledged`). Automations that wait for `acknowledged`/`not_acknowledged` should also accept `not_sent`
- **New climate attribute `command_status`:** state of the last SetTemperature command (setpoint, mode, preset, boost, vacation): `pending`, `acknowledged`, `not_acknowledged` or `not_sent`, with `command`, `at` and, after a failure, `reason` and `detail`
- **Garbled CUL lines are dropped:** a line whose length byte is above 0x19 (no MAX! telegram is longer than a week profile part with 7 points) or does not fit the bytes that follow (one RSSI byte allowed) is logged as "Garbled CUL line dropped" and ignored. After 5 such lines within 2 minutes the bridge reconnects to the CUL and shows the notification `max2mqtt_cul_garbled` ("unplug the CUL for a few seconds if it comes back"), removed after 10 minutes without one. Found on 2026-11-17 on a MAX! Cube with a-culfw: when several thermostats answered at the same time (Acks, time requests at :07, telegrams to link partners), it delivered several telegrams glued into one line with the length byte 0x1A-0x1D, 36 lines that day, from 17:07 to 17:15 nearly every line; the bridge could not match the Acks and created devices from fragments of real addresses
- **New devices only from trusted telegrams:** a device the bridge does not know yet is created only from a telegram addressed to the gateway (devices paired with the bridge or with the Cube whose address is `gateway_id`) or after it was paired with the bridge. Telegrams of unknown devices to other devices or to the broadcast address are ignored (logged once per device). Found on 2026-11-17: garbled CUL lines created seven climate entities from fragments of real addresses. New option `accept_unknown_devices` (default `false`): `true` creates every device heard, as before (e.g. thermostats linked only to each other)
- **No WakeUp before SetTemperature:** setpoint, mode, presets (including boost) and vacation go out without a WakeUp telegram first, like FHEM. The CUL sends every telegram with a 1 s wakeup preamble, which reaches a sleeping thermostat by itself; tested on 2026-11-17 on two radiator thermostats quiet for 5.5 and 43 minutes, both acknowledged within about 1 s. Each WakeUp cost as much airtime as the command (about 100 credits); a boost renewed every four minutes used up most of the duty cycle. Config, link, group and display commands still send a WakeUp first

## 1.7.2

<sub>2026-11-14</sub>

- **Dependencies updated, no change in behaviour:** go.bug.st/serial 1.6.4 → 1.8.0 (since 1.7.0 it uses `golang.org/x/sys/unix` instead of `creack/goselect`), golang.org/x/net 0.62.0, x/sys 0.50.0, x/sync 0.25.0; Go 1.26 builder (`golang:1.26-alpine`, `go 1.26.0` in `go.mod`), runtime image Alpine 3.24. paho.mqtt.golang 1.5.1 was already the latest
- Dependabot checks the Go modules and Docker images every six months (`.github/dependabot.yml`)
- Tested with a CUL over TCP; a USB CUL (serial port) is affected by the serial update and was not tested

## 1.7.1

<sub>2026-11-14</sub>

- **Reconnect a CUL that stops answering:** when the bridge receives no line from the CUL for 2.5 minutes (it answers the credit poll every minute), it closes the connection and opens it again. A credit query before a command that times out after at least 75 s without a line does the same at once; the command waits up to 20 s for the new connection and goes out after it. Found on 2026-11-14: a MAX! Cube with a-culfw sent nothing for 11 minutes while the TCP connection stayed open; a config change was sent 3 times without an Ack and given up, until the connection dropped by itself
- On the device since 2026-11-14 11:36

## 1.7.0

<sub>2026-11-10</sub>

- **Commands wait for the device's Ack and are sent again without one:** setpoint, mode, presets (including boost), vacation, config, links, group ID and display mode messages now wait for the device's Ack (at most 5 s) before the next message goes out, and are sent again up to 3 times, like FHEM. Before, only week profile messages did this; a lost command stayed lost, and Home Assistant showed the new state until the device reported again. After the last try Home Assistant shows the state from before the command again, config values are restored at once, and a persistent notification `max2mqtt_command_unacked_<id>` appears (removed after the next acknowledged command to that device). The same applies to a command dropped for lack of duty cycle credits. Found on 2026-11-10: a boost sent right after a config change was not acknowledged and never sent again
- **WakeUp first:** config, link, group and display messages now wake the device first like setpoints, once per command. Before, the WakeUp of the next command went out after a config message, while the device was answering it, and was lost
- **New climate attribute `config_status`:** per kind of config (`temperatures`, `valve`, `group`, `display`) `pending`, `acknowledged` or `not_acknowledged`, the changed field and the time, so an automation can wait until the device really took a change (config values are shown at once, before the Ack)
- **Config changes tracked per kind:** `config/set` with temperatures and valve values used to lose track of the temperature change (no confirmation, no rollback), and a rollback of the valve change restored nothing; a rollback now restores only the kind of config it belongs to
- **Note:** commands to several thermostats in a row now take a little longer, because each one waits up to 5 s for its Ack (usually about 2 s) before the next goes out

## 1.6.3

<sub>2026-11-08</sub>

- **Actual temperature unknown in vacation mode:** in vacation mode a thermostat sends the end date of the vacation instead of a measurement, so the last measured temperature stayed in Home Assistant for the whole vacation and looked current. It is now reported as unknown until the device sends a new measurement after the vacation

## 1.6.2

<sub>2026-11-05</sub>

- **Week profile acknowledgement in Home Assistant:** the new climate attribute `programme_status` shows for each day sent whether the device acknowledged it: `pending`, `acknowledged` (all messages of the day acknowledged) or `not_acknowledged` (no Ack after 3 tries), each with its time. Before, a successful transfer could only be seen in the add-on log

## 1.6.1

<sub>2026-11-02</sub>

- **Week profile day group Monday to Sunday:** the same control points on all seven days go out as one message (day number 9) instead of two. Found the same way as 1.6.0: a radiator thermostat sent its program as one day-9 message to its linked thermostats after Mo-So was edited on the device

## 1.6.0

<sub>2026-11-02</sub>

- **Week profile day groups:** Monday to Friday with the same control points go out as one week profile message (day number 8), Saturday and Sunday as one (day number 7), so a whole week takes 2 messages instead of 7 and costs much less duty cycle. Radiator thermostats use these numbers themselves when their program is edited on the device and they pass it on to linked thermostats (found by listening with a CUL on 2026-11-02). A device that does not acknowledge a group message gets single days again

## 1.5.2

<sub>2026-11-01</sub>

- **Week profile waits for the device's Ack:** each week profile message waits for the device's Ack before the next one goes out (at most 5 s, usually about 2 s) and is sent again up to 3 times without one. Before, the messages went out about one second apart; the thermostat was still answering the previous one, so every second day could be lost without anyone noticing
- A day the device did not acknowledge after 3 tries is forgotten (unknown), so the next `programme/set` sends it again instead of skipping it as unchanged, and Home Assistant shows a persistent notification

## 1.5.1

<sub>2026-11-01</sub>

- **Acks are matched by message counter:** a config change (e.g. measurement offset) or a setpoint is confirmed only by the device's Ack for that telegram, addressed to the gateway (as FHEM does). Before, any Ack from the device confirmed the pending change, e.g. the Ack for the previous week profile day, the Ack for the WakeUp before a SetTemperature, or an Ack to a linked device, so a change that never reached the device was shown as confirmed. Now such a change goes back to the previous value after the 30 s Ack timeout

## 1.5.0

<sub>2026-11-01</sub>

- **Duty cycle with a-culfw:** the bridge reads the CUL's credit maximum from its version line (culfw 900, a-culfw 3600, e.g. a MAX! Cube flashed with a-culfw) and raises it when a credit report shows more. Before, the maximum was fixed at 900, so the Duty Cycle sensor showed 0 % on a-culfw most of the time
- The credit maximum starts again at 900 on every new CUL connection and is then set from that CUL's version line, also for standard culfw (`V 1.67 CUL868`), so a maximum of an earlier stick cannot stay
- **Week profile reserve** follows the same maximum: with a-culfw and the defaults, week profile messages wait for 920 credits (200 + 20 % of 3600) instead of 380

## 1.4.3

<sub>2026-10-28</sub>

- **Week profile messages are never discarded** for lack of duty cycle credits (before: after 120 minutes); the "discarded" notification is gone, the notification after 60 minutes stays
- **Credit reserve for direct commands:** week profile messages are only sent while the credits are above `duty_cycle_min_credits` plus `week_profile_reserve_percent` (new option, default 20 %) of the CUL's maximum of 900 credits, i.e. 380 with the defaults, so setpoint, mode and config changes can still be sent at once

## 1.4.2

<sub>2026-10-28</sub>

- Week profile messages wait up to 120 minutes (before: 60) for duty cycle credits
- **Home Assistant notification** when a week profile message still waits after 60 minutes (it keeps waiting); removed when the profile was sent, replaced by a "discarded" notification after 120 minutes. The add-on now asks for `homeassistant_api` (Home Assistant shows the new permission on update)

## 1.4.1

<sub>2026-10-28</sub>

- Week profile messages wait up to 60 minutes (before: 30) for duty cycle credits before they are discarded

## 1.4.0

<sub>2026-10-28</sub>

This release makes the bridge a drop-in replacement for the MAX! Cube integration in Home Assistant (apart from the service `maxcube.set_programme`, which becomes the MQTT topic `max/<id>/programme/set` with the same data).

- **Device data survives restarts** in `/data/devices.json`: state (mode, setpoint), valve position, room/group ID, device type, config values (and whether they are known), week profile. Before, a setpoint change after a restart switched an auto thermostat to manual
- **Climate attributes like the MAX! Cube integration** on `max/<id>/attributes`: `valve_position`, `programme`, `comfort_temp`, `eco_temp`, `window_open_temp`, `window_open_duration` (minutes), `temp_offset`, `boost_value`, `boost_duration`, `decalc_day`, `decalc_time`, `max_valve`, `valve_offset`, `room`, `device_rf_address`
- **`hvac_action`** of radiator thermostats follows the valve (heating while open), as in the Cube integration
- **Presets like the MAX! Cube integration:** `comfort`, `eco`, `Window Open`, `On` (30.5 °C), `boost`, derived from the setpoint; temperature presets keep the mode; `none` ends a boost (back to the mode and setpoint before it) or switches to auto (week program). Max temperature 30.5 °C

## 1.3.7

<sub>2026-10-28</sub>

- **Unknown config values:** the bridge cannot read a device's settings. Until it knows them, the config entities show *unknown*, and changing a single value is refused instead of overwriting the device's other settings with defaults (temperature group `0x11`, valve group `0x12`). New topics `max/<id>/config/import` (store the real values, e.g. from a MAX! Cube, without sending) and `max/<id>/config/set` (store and send). Presets eco/comfort, and vacation without a temperature, need known values
- **Week profile:** the second message of a day is only sent when the day has more than 7 control points (as FHEM does); unchanged days are skipped; one text entity per day in FHEM syntax (`17,06:00,21,22:00,17`) replaces the JSON text entity that could not hold a week (255 characters); new topics `max/<id>/programme/set` (MAX! Cube `set_programme` format) and `max/<id>/programme/import` (store only); the profile is published on `max/<id>/programme` and `max/<id>/week_profile/<day>`
- Remove a build output committed by mistake in 1.3.6

## 1.3.6

<sub>2026-10-28</sub>

- **Wait for duty cycle credits:** a command that finds too few credits (or a busy CUL queue) is no longer dropped at once; the bridge queries again every 15 s and sends it when there are enough, until `command_timeout`. Week profile messages wait up to 30 minutes as a bulk transfer and let setpoint, mode and config commands go first
- **Availability:** `max/bridge/status` (`online`/`offline`, MQTT last will, lost CUL connection, shutdown); all entities use it and become unavailable instead of showing old values
- **Duty cycle sensors:** "Duty Cycle" (%) and "TX Credits" on the bridge device, from the CUL credit report polled every minute

## 1.3.5

<sub>2026-10-28</sub>

- **Preset after boost:** the climate preset follows the device status: a boost that ends on the device (or an eco/comfort setpoint changed at the wheel) resets the preset to `none` instead of keeping `boost` until the next command from Home Assistant
- **Boost setpoint:** boost is sent with temperature 0 (as FHEM does) and the cached setpoint is kept, so `heat`, preset `none` or `auto` after a boost from Home Assistant no longer set 30 °C
- **Actual temperature 0:** status messages without a new measurement (actual temperature 0, or the rare values below 1 °C) keep the last measured value instead of showing 0 °C and `heating`
- **Auto mode:** HVAC mode `auto` follows the week program (sent with temperature 0, like FHEM and the MAX! Cube) instead of holding the current setpoint until the next switch point

## 1.3.4

<sub>2026-10-26</sub>

- **Vacation mode** for radiator and wall thermostats: `max/<id>/vacation/set` with `{"temperature": 12, "until": "2026-11-02 18:00"}` holds the temperature until that date/time, then the device returns to auto by itself (`temperature` optional, default: the device's eco temperature; `off` ends it early). SetTemperature `0x40` with the three "until" bytes, as in FHEM `10_MAX.pm`
- Decode the vacation end date from status messages (`0x60`/`0x70`/Acks/`0x40`): `until` in `max/<id>/state` and a "Vacation Until" sensor. In vacation mode bytes 3-5 are no longer read as the actual temperature

## 1.3.3

<sub>2026-10-25</sub>

- Set culfw auto-ack address (`Za<gateway_id>`) on CUL init, so devices get an Ack for messages sent to the gateway; ignore the CUL's own auto-Acks
- Valve position sensor (0-100 %) for radiator thermostats from ThermostatState (`0x60`) and their Acks, retained on `max/<id>/valve`
- RF error diagnostic binary sensor from status bit 6 (`rf_error` in `max/<id>/state`)
- Shutter contacts (`0x30`): window, battery and RF error binary sensors via MQTT discovery

---

**Versions 1.2.0 to 1.3.2 (October 2026) are by [Dad-Ju/max2mqtt](https://github.com/Dad-Ju/max2mqtt).** This fork ([dktzde/max2mqtt](https://github.com/dktzde/max2mqtt), since 2026-10-24) continues from 1.3.3. Dates are taken from the git history.

## 1.3.2

<sub>2026-10-16</sub>

- Apply expected setpoint on short device Ack (FHEM AckSetTemperature) — verification no longer requires a full status payload
- Send WakeUp (`0xF1`) before SetTemperature/mode when the device has been quiet
- Richer `log_level: debug` output for CUL RX/TX, SetTemp encoding, packet headers, and Ack tracking (credit polls stay debug-only)

## 1.3.1

<sub>2026-10-16</sub>

- Fix SetTemperature/mode TX: use learned room `groupId` with flag `0x04` (FHEM/Cube behaviour)
- Do not drop TX when credit query times out; send with warning instead of silently restoring HA state
- Normalize device addresses to uppercase for MQTT commands

## 1.3.0

<sub>2026-10-16</sub>

### Features
- Full device configuration via HA MQTT discovery (`entity_category: config`)
- **ConfigTemperatures (`0x11`)**: eco/comfort/min/max, measurement offset, window-open temp & duration; retained state on `max/<id>/config`
- **ConfigValve (`0x12`)**: boost duration/position, decalc day/hour, max valve, valve offset (radiator thermostats)
- **Climate presets**: eco, comfort, boost (HA `preset_modes`)
- **Linking / safety**: disassociate partner, group ID, factory-reset button, bridge pair button
- **Week profile (`0x10`)**: JSON via text entity (advanced; prefer HA schedules for daily use)

### Behaviour
- Ack/push confirmation over CUL (no polling); optimistic MQTT update, authoritative republish on device Ack
- Ack timeout (~30s) restores previous retained config values
- Short Acks confirm config TX; longer Acks/status still update climate state

### Docs
- README/DOCS: configuration entities, push/Ack flow, week-profile JSON format

## 1.2.0

<sub>2026-10-15</sub>

- **Network CUL (TCP):** `serial_port` accepts `tcp://host:port` or `telnet://host:port` (raw TCP; baud rate ignored)
- USB serial path unchanged; reconnect loop works for both transports
- Docs: Network CUL section in DOCS.md / README; Dockerfile strips Windows CRLF on `run.sh`

---

**Versions 1.0.0 and 1.1.0 (December 2025 to January 2026) are the original add-on by [pwurbs/max2mqtt](https://github.com/pwurbs/max2mqtt).** Dad-Ju's fork continues from 1.2.0.

## 1.1.0

<sub>2025-12-20 to 2026-01-15 (changes kept this version number)</sub>

- Managing the duty cycle
- Improved RX packet management
- Now managing radiator thermostats too
- Added TX validation

## 1.0.0

<sub>before 2025-12-20 (not in the public git history)</sub>

- Initial release