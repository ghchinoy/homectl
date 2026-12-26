---
title: Configuration & Nicknames
description: Storage paths, configuration files, and custom device nicknames.
---

`homectl` complies strictly with the XDG Base Directory specification. All persistent configuration, cache files, and certificates reside in:

```text
~/.config/homectl/
```
*(or `$XDG_CONFIG_HOME/homectl/` if the environment variable is set).*

---

## Configuration File (`config.json`)

Location: `~/.config/homectl/config.json`

```json
{
  "api_host": "127.0.0.1",
  "callback_ip": "192.168.1.100",
  "lutron_bridge": "192.168.1.50",
  "lutron_groups": [
    {
      "id": "media-room",
      "name": "Media Room",
      "zones": ["/zone/1", "/zone/2", "/zone/3"],
      "priority": true
    }
  ],
  "lutron_priority_zones": ["/zone/1", "/zone/4"],
  "sonos_default_service": "Spotify",
  "camera_auth": "admin:MyCameraPassword",
  "camera_streams": {
    "192.168.1.200": "/live/ch0"
  },
  "qolsys_host": "192.168.1.30",
  "qolsys_token": "123456"
}
```

### Options

| Key | Type | Description |
| :--- | :--- | :--- |
| `api_host` | string | **Optional.** Host or IP address for `homectl serve` to bind to (e.g. `"127.0.0.1"`, `"0.0.0.0"`, or a Tailscale IP `"100.x.y.z"`). Defaults to `"0.0.0.0"`. |
| `callback_ip` | string | **Optional.** The local IP address of your host machine. IoT devices (like Sonos speakers) send inbound HTTP `NOTIFY` events to this IP. Essential when running `homectl` in multi-homed or containerized environments. |
| `lutron_bridge` | string | **Optional.** Static IP address of the Lutron Smart Bridge (overridden by `HOMECTL_LUTRON_BRIDGE` or `--bridge`). |
| `lutron_groups` | array | **Optional.** Named Lutron zone groups (`{id, name, zones, priority?}`) surfaced across REST API (`/api/lutron/groups`, `/api/lutron/group`), CLI (`lutron list groups`, `lutron set group`), Web UI, and TUI. |
| `lutron_priority_zones` | array | **Optional.** Ordered list of Lutron zone HREFs (e.g. `["/zone/1", "/zone/4"]`) tagged as priority lights and sorted first in Web UI and TUI. |
| `sonos_default_service` | string | **Optional.** Preferred music streaming service name or ID (e.g. `"Spotify"`, `"Apple Music"`) highlighted by `sonos services` and `sonos_list_services`. |
| `camera_auth` | string | **Optional.** Global `username:password` credentials automatically prepended to discovered RTSP camera URLs when streaming. |
| `camera_streams` | object | **Optional.** Map of camera IPv4 address to RTSP stream path (e.g. `"/live/ch0"`) or full `rtsp://` / `rtsps://` URL (must match the camera IP) used by `/api/security/stream`. |
| `qolsys_host` | string | **Optional.** Static IP address of the Qolsys IQ Panel (overridden by `HOMECTL_QOLSYS_HOST` or `--host`). |
| `qolsys_token` | string | **Optional.** 6-digit Control4 / 3rd-party integration token for the Qolsys IQ Panel (overridden by `HOMECTL_QOLSYS_TOKEN` or `--token`). |

---

## Device Nicknames (`nicknames.json`)

Location: `~/.config/homectl/nicknames.json`

`homectl` allows overriding manufacturer hardware names with user-friendly custom names without altering bridge or speaker configurations:

```json
{
  "/zone/1": "Kitchen Island Pendant",
  "/zone/2": "Living Room Ceiling Spots",
  "192.168.1.120": "Family Room Sonos",
  "192.168.1.200": "Driveway Camera"
}
```

### Mapping Keys:
* **Lutron Devices & Areas:** Use the zone/area resource href (`/zone/1`, `/area/3`).
* **Sonos, Cast, & Cameras:** Use the device IPv4 address (`192.168.1.120`).

Nicknames can be set:
1. Interactively in the TUI by pressing **`e`**.
2. By editing `nicknames.json` directly.

---

## Discovery Caches

* **`lutron_cache.json`**: Caches bridge name and IP address discovered via mDNS.
* **`sonos_cache.json`**: Caches speaker names, IPs, models, Rincon IDs, software generation (`Generation`: `"S1"` | `"S2"`), and renderer status (`IsRenderer`: `bool`).

These cache files permit instant TUI and CLI startup without waiting for network discovery loops.
