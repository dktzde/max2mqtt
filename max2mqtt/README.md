# MAX! to MQTT Bridge for Home Assistant

Connects MAX! thermostats and window contacts to Home Assistant through a CUL (USB stick or network, e.g. a MAX! Cube flashed with a-culfw) and MQTT.
It replaces the MAX! Cube integration: same climate attributes and presets, no Cube firmware needed.

## Why this app

I have used about 10 MAX! thermostats for many years.
The MAX! Cube was never stable, even with a daily restart by a timer switch.
So I flashed it with a-culfw: now it is a network CUL, and this app talks to the devices directly.
It builds on the work of [pwurbs](https://github.com/pwurbs/max2mqtt) and [Dad-Ju](https://github.com/Dad-Ju/max2mqtt); this fork adds Cube compatibility, Ack and resend for every command, vacation mode, week profiles and more.
I test every version on my own devices before it becomes a full release.

## Start here: gateway_id

MAX! devices only accept commands from the gateway address they were paired with. Set `gateway_id` **before the first start** (6 hex digits, e.g. `0A1B2C`):

| Your situation | `gateway_id` |
|---|---|
| Replacing a **MAX! Cube** | The Cube's RF address – **no re-pairing needed** |
| Coming from **FHEM** (`CUL_MAX`) | The address of your `CUL_MAX` device |
| New installation | Any unused 6-digit hex value (e.g. `123456`), then pair all devices |

### Replacing a MAX! Cube without re-pairing

1. **Find the Cube's RF address:**
   - **From the Cube:** stop the Cube integration (the Cube accepts only one TCP client), run `nc <cube-ip> 62910`. The first line is `H:<serial>,<rf-address>,…`, e.g. `H:KEQ0123456,0a1b2c,…` → `0A1B2C` (not the `KEQ…` serial on the label).
   - **From the radio (Cube already off):** start the bridge with `log_level: debug`, turn a thermostat wheel. `Parsed Packet detail` shows `dst=<address>` – that is the Cube's address (ignore `000000`).
2. **Switch the Cube off for good** – or flash it with a-culfw and use it as the CUL (see the [repository README](https://github.com/dktzde/max2mqtt#start-here-gateway_id)). Note the address before flashing.
3. Set `gateway_id`, start the app.
4. **Check:** window contacts stop repeating, a setpoint from Home Assistant shows `Short Ack applied pending setpoint` in the log.

Week programs, eco/comfort temperatures and associations stay in the devices. To see them in Home Assistant, import them once: [Migrating from the MAX! Cube integration](https://github.com/dktzde/max2mqtt/blob/main/max2mqtt/DOCS.md#migrating-from-the-max-cube-integration).

## Installation

1. **Settings** > **Apps** > **Install app** > menu > **Repositories**: add `https://github.com/dktzde/max2mqtt`.
2. Install **MAX! to MQTT Bridge**, set the options (`gateway_id` first), start it.

```yaml
serial_port: "tcp://192.168.1.50:2323"   # network CUL; USB: /dev/serial/by-id/...
mqtt_broker: "tcp://homeassistant.local:1883"
gateway_id: "0A1B2C"
```

For a network CUL the log shows `Opened CUL TCP connection`; `baud_rate` is only used for USB.

## Features

- **Climate** per thermostat: setpoint, actual temperature, auto/heat/off, heating/idle, presets comfort/eco/Window Open/On/boost, attributes like the Cube integration (`valve_position`, `programme`, `comfort_temp`, …).
- **Every command waits for the device's Ack** and is sent again without one; a Home Assistant notification names the device if it still fails.
- **Config entities** for temperatures, valve, display, group, week profile (per day or Mon–Fri/Sat–Sun at once), forget device, factory reset.
- **Vacation mode:** hold a temperature until a date/time (`max/<id>/vacation/set`, see Documentation).
  - ⚠️ **A new setpoint during vacation mode ends the vacation and leaves the thermostat in manual mode for good.** The bridge does not correct this automatically, because it cannot know what you want: go on with the vacation at the new temperature, or end it and return to the week program. Say it explicitly instead:
    - other temperature, vacation goes on: send `max/<id>/vacation/set` again with the new temperature and the end date
    - end the vacation: send `off` to `max/<id>/vacation/set` or choose `auto` (week program)
- **Setpoint during a boost:** switches to manual mode. With the option `keep_mode_after_boost` auto stays auto (new setpoint until the next switch point) and manual stays manual.
- **Sensors:** valve position, battery, RF error, window contacts, duty cycle and TX credits.
- **Eco push button:** each press is an event (`comfort`/`eco`) for automations; battery and RF error. The bridge does not switch thermostats because of a press.
- **Duty cycle (1 %)** respected via the CUL credits; week profiles never block direct commands.
- **Availability:** entities show unavailable when the bridge loses MQTT or the CUL; a silent CUL is reconnected.
- Week profile as a curve in the dashboard: [max-week-profile-card](https://github.com/dktzde/max-week-profile-card) (pre-release).

**Not covered:** RSSI, Cube polling, fakeWT/fakeSC.

## Options

| Option | Default | Description |
|---|---|---|
| `serial_port` | `/dev/serial/by-id/usb-SHK_NANO_CUL_868-if00-port0` | USB path or `tcp://host:port` |
| `baud_rate` | `38400` | USB only |
| `mqtt_broker`, `mqtt_user`, `mqtt_pass` | `tcp://homeassistant.local:1883` | MQTT broker |
| `gateway_id` | `123456` | see "Start here" above |
| `log_level` | `info` | debug/info/warning/error |
| `duty_cycle_min_credits` | `200` | no sending below these credits |
| `command_timeout` | `1m` | max wait for credits (week profiles never discarded) |
| `week_profile_reserve_percent` | `20` | credit share kept free for direct commands |
| `max_cul_queue` | `5` | max commands in the CUL buffer |
| `tx_check_period` | `1m` | wait for confirmation before resending a setpoint |
| `accept_unknown_devices` | `false` | also create devices not paired with this gateway |
| `keep_mode_after_boost` | `false` | a setpoint during a boost keeps the mode from before it instead of switching to manual (see Documentation) |
| `auto_pairing` | `off` | `known`: devices the bridge knows pair without the pairing window; `all`: new devices too. Both send the stored week profile after pairing |

## Pairing and linking

- **Pair:** put the device in pairing mode (hold boost), then press the **Pairing** button of the bridge device (or publish `on` to `max/bridge/pair`). Open for 60 s. With the option `auto_pairing` (`known` or `all`) the second step is not needed.
- **If pairing fails** (the display shows `F4`): open the 60 s window again and retry. As a last resort, factory-reset the thermostat first (this deletes its settings and week profile); mine needed it.
- **After pairing, send a week profile once.** MAX! devices cannot be asked for their week profile, so a thermostat has no `programme` attribute until the bridge has sent or imported one, and cards that edit it have nothing to show. This replaces the week profile in the thermostat. Example, 17 °C all week (normally one radio message):
  topic `max/<id>/programme/set`, payload `{"monday":[{"temp":17,"until":"24:00"}],"tuesday":[{"temp":17,"until":"24:00"}],"wednesday":[{"temp":17,"until":"24:00"}],"thursday":[{"temp":17,"until":"24:00"}],"friday":[{"temp":17,"until":"24:00"}],"saturday":[{"temp":17,"until":"24:00"}],"sunday":[{"temp":17,"until":"24:00"}]}`
  The attribute `programme_status` shows whether the thermostat acknowledged it. Then edit it as you like. The profile only runs in mode `auto`, so select `auto` afterwards.
- **Link** (both directions!): publish `<partner>:<type>` to `max/<id>/associate`. Types: 1 radiator thermostat, 2 radiator thermostat plus, 3 wall thermostat, 4 window contact, 5 push button.
  Example radiator `0A1B2C` + wall thermostat `0D3E4F`: `max/0A1B2C/associate` → `0D3E4F:3` and `max/0D3E4F/associate` → `0A1B2C:1`.

More details: **Documentation** tab. Version history: [CHANGELOG](https://github.com/dktzde/max2mqtt/blob/main/max2mqtt/CHANGELOG.md).
