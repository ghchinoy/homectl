---
title: Security Cameras (RTSP & ONVIF)
description: Discover IP cameras and stream live video feeds transcoded on the fly.
---

`homectl` provides discovery and streaming capabilities for local security cameras (including Hikvision, Dahua, Axis, Amcrest, Alarm.com, and generic RTSP IP cameras).

## Discovery Pipeline

Security cameras often suppress broadcast announcements or use proprietary discovery protocols. `homectl` uses a dual-engine approach in `pkg/camera/discovery.go`:

1. **mDNS & WS-Discovery Probing:**
   Scans for `_rtsp._tcp`, `_axis-video._tcp`, `_http._tcp`, and ONVIF WS-Discovery probe messages (`239.255.255.250:3702`).
2. **Throttled RTSP Port Probing:**
   Iterates through private subnet hosts (`10.x.x.x`, `172.16-31.x.x`, `192.168.x.x`) with a 50-worker concurrency semaphore testing TCP port `554`.

```bash
./homectl discover
```

---

## Authentication & Stream Path Configuration

RTSP camera streams typically require authentication, and many IP cameras expose their video feed on a vendor-specific path (for example `/live/ch0`, `/stream1`, or `/h264Preview_01_main`) rather than the bare root `/`. Configure global credentials and optional per-camera stream overrides in `~/.config/homectl/config.json`:

```json
{
  "camera_auth": "admin:MySecurePassword123",
  "camera_streams": {
    "192.168.1.200": "/live/ch0",
    "192.168.1.201": "rtsp://192.168.1.201:8554/stream1"
  }
}
```

* **Relative path override** (e.g. `"/live/ch0"`): appends the path and query string to `rtsp://<ip>:554` and automatically injects `camera_auth` if set.
* **Full `rtsp://` / `rtsps://` URL override**: allows custom ports or per-camera credentials while enforcing that the URL host matches the requested camera IP (preventing SSRF).

When configured, RTSP URLs are constructed with embedded authentication:
```text
rtsp://admin:MySecurePassword123@192.168.1.200:554/live/ch0
```

---

## On-Demand Transcoding & Streaming

Web browsers cannot render raw RTSP H.264 streams directly without plugins or WebRTC gateways. `homectl` provides an on-demand transcoding proxy via FFmpeg.

### Stream Endpoint
`GET /api/security/stream?ip=192.168.1.200`

When a browser connects:
1. The Go server resolves the camera RTSP URL (applying `camera_streams` and `camera_auth`) and spawns a context-bounded `ffmpeg` process with an explicit multipart boundary tag:
   ```bash
   ffmpeg -hide_banner -loglevel error -rtsp_transport tcp \
     -i rtsp://user:pass@192.168.1.200:554/live/ch0 \
     -f mpjpeg -boundary_tag ffmpeg -q:v 3 -vcodec mjpeg pipe:1
   ```
2. Before writing `200 OK`, the server waits for the first frame byte from FFmpeg. If FFmpeg exits immediately (for example `401 Unauthorized`, `404 Not Found`, or connection refused), the endpoint returns `502 Bad Gateway` with credentials redacted so the Web UI surfaces **Stream unavailable** immediately rather than hanging.
3. Once frames begin flowing, the server flushes each chunk with reverse-proxy-safe MJPEG headers:
   ```http
   Content-Type: multipart/x-mixed-replace; boundary=ffmpeg
   Cache-Control: no-cache, no-store, must-revalidate
   Pragma: no-cache
   X-Accel-Buffering: no
   ```
4. When the browser tab closes or the user stops streaming in the Web UI, the request context is cancelled, automatically terminating the `ffmpeg` subprocess to avoid CPU leaks.

---

## Web UI Camera Card

In the Web UI, each camera renders as an isolated `<camera-card>`:
* **Stream Offline by default:** Prevents unnecessary network bandwidth consumption.
* **Enable Live Stream:** Dynamically injects the `/api/security/stream?ip=...` endpoint into an `<img>` tag.
* **Direct RTSP Link:** Provides a one-click `rtsp://<ip>:554` link to open the full-resolution stream in VLC or external media players.
