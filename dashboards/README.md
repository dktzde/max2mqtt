# Example dashboard: thermostats, expert settings, batteries

The dashboard I use for my MAX! thermostats, with example names. It is not part of the app: copy the files by hand.

- **Thermostats:** actual, valve and setpoint per room, auto/manual, boost, popups for vacation, one-time boost, valve history and week programme.
- **Expert:** collect device settings of all thermostats and send them together, below a duty cycle limit.
- **Batteries:** all batteries in one list, the weakest first.

## Setup

1. Install with HACS: [Bubble Card](https://github.com/Clooos/Bubble-Card), [Plotly Graph Card](https://github.com/dbuezas/lovelace-plotly-graph-card), [MAX! Week Profile Card](https://github.com/dktzde/max-week-profile-card).
2. Copy `www/*.js` to `/config/www/` and add both as dashboard resources (`/local/max-thermostats-card.js`, `/local/max-expert-card.js`, type JavaScript module).
3. Copy `packages/*.yaml` to `/config/packages/` and `themes/max_dark.yaml` to `/config/themes/` ([packages](https://www.home-assistant.io/docs/configuration/packages/) and [themes](https://www.home-assistant.io/integrations/frontend/) must be enabled in `configuration.yaml`).
4. In `packages/` and `dashboard.yaml`, replace the example rooms (`climate.max_living_room` …) and radio addresses (`0a1b2c` …) with yours, also check the entity IDs of battery, RF error and duty cycle.
5. Check the configuration, restart Home Assistant, set the duty cycle limit in the popup "Expert" and paste `dashboard.yaml` into the raw configuration editor of a new dashboard.

The dashboard controls real heating valves: try it with one thermostat first.
