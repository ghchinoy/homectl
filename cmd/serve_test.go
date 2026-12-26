package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ghchinoy/homectl/modules/core"
	"github.com/ghchinoy/homectl/modules/sonos"
	"github.com/ghchinoy/homectl/pkg/config"
	"github.com/ghchinoy/homectl/pkg/leap"
)

type mockLutronAPI struct {
	devices   []leap.Device
	statuses  []leap.ZoneStatus
	lastHref  string
	lastLevel float64
	setCalls  map[string]float64
	allLevel  float64
}

func (m *mockLutronAPI) GetDevices() ([]leap.Device, error) {
	return m.devices, nil
}

func (m *mockLutronAPI) GetAllZoneStatuses() ([]leap.ZoneStatus, error) {
	return m.statuses, nil
}

func (m *mockLutronAPI) SetLevel(zoneHref string, level float64) error {
	m.lastHref = zoneHref
	m.lastLevel = level
	if m.setCalls == nil {
		m.setCalls = make(map[string]float64)
	}
	m.setCalls[zoneHref] = level
	return nil
}

func (m *mockLutronAPI) SetAllLevels(level float64) error {
	m.allLevel = level
	return nil
}

func TestAPIMux_LutronAndSecurityGuards(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	_ = config.EnsureDir()
	_ = config.SaveNicknames(map[string]string{
		"/zone/1":      "Living Room Dimmer",
		"192.168.1.50": "Sonos Bridge",
	})

	memStore := core.NewMemoryStorage()
	sonos.SetDefaultStorage(memStore)
	_ = sonos.SaveCache([]sonos.Device{
		{
			Name:        "Bridge",
			IP:          "192.168.1.50",
			RinconID:    "RINCON_BRIDGE",
			ModelName:   "Sonos Bridge",
			ModelNumber: "ZB100",
			Generation:  sonos.GenerationS1,
			IsRenderer:  false,
		},
	})

	mockLutron := &mockLutronAPI{
		devices: []leap.Device{
			{
				Href:       "/device/1",
				Name:       "Dimmer 1",
				DeviceType: "WallDimmer",
				LocalZones: []leap.ZoneLink{{Href: "/zone/1"}},
			},
		},
		statuses: []leap.ZoneStatus{
			{Href: "/zone/1/status", Level: 65},
		},
	}

	mux := newAPIMux(mockLutron, t.TempDir(), false)

	t.Run("lutron_devices_enriches_nicknames", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/lutron/devices", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/lutron/devices status = %d, want %d", rec.Code, http.StatusOK)
		}
		var got []leap.Device
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("json.Unmarshal(devices) failed: %v", err)
		}
		if len(got) != 1 || got[0].Nickname != "Living Room Dimmer" {
			t.Errorf("GET /api/lutron/devices = %+v, want Nickname=Living Room Dimmer", got)
		}
	})

	t.Run("debug_endpoint_disabled_by_default", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/debug/lutron", nil)
		mux.ServeHTTP(rec, req)
		// Falls through to FileServer returning 404 when --debug is false
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET /api/debug/lutron (debug=false) status = %d, want %d", rec.Code, http.StatusNotFound)
		}

		debugMux := newAPIMux(mockLutron, t.TempDir(), true)
		debugRec := httptest.NewRecorder()
		debugMux.ServeHTTP(debugRec, req)
		if debugRec.Code != http.StatusOK {
			t.Errorf("GET /api/debug/lutron (debug=true) status = %d, want %d", debugRec.Code, http.StatusOK)
		}
	})

	t.Run("cross_origin_post_blocked_across_all_mutating_routes", func(t *testing.T) {
		mutatingRoutes := []string{
			"/api/lutron/set",
			"/api/lutron/all",
			"/api/sonos/control",
			"/api/sonos/play-favorite",
			"/api/sonos/play-stream",
			"/api/sonos/queue-add",
			"/api/cast/control",
		}
		for _, route := range mutatingRoutes {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:8080"+route, strings.NewReader(`{}`))
			req.Host = "192.168.1.10:8080"
			req.Header.Set("Origin", "https://attacker.example.com")
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("POST %s (cross-origin) status = %d, want %d", route, rec.Code, http.StatusForbidden)
			}
		}
	})

	t.Run("same_origin_lutron_mutations_succeed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:8080/api/lutron/set", strings.NewReader(`{"href":"/zone/1","level":80}`))
		req.Host = "192.168.1.10:8080"
		req.Header.Set("Origin", "http://192.168.1.10:8080")
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/lutron/set status = %d, want %d", rec.Code, http.StatusOK)
		}
		if mockLutron.lastHref != "/zone/1" || mockLutron.lastLevel != 80 {
			t.Errorf("SetLevel(/zone/1, 80) = (%q, %.0f), want (/zone/1, 80)", mockLutron.lastHref, mockLutron.lastLevel)
		}
	})

	t.Run("oversized_post_body_rejected_with_413", func(t *testing.T) {
		huge := `{"href":"/zone/1","pad":"` + strings.Repeat("x", maxAPIJSONBodyBytes+2048) + `"}`
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/lutron/set", strings.NewReader(huge))
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("POST /api/lutron/set (oversized) status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
		}
	})

	t.Run("invalid_device_ips_rejected_with_400", func(t *testing.T) {
		getRoutes := []string{
			"/api/sonos/favorites?ip=127.0.0.1",
			"/api/sonos/services?ip=speaker.local",
			"/api/sonos/queue?ip=169.254.169.254",
			"/api/cast/status?ip=192.168.1.50:8009",
			"/api/security/stream?ip=127.0.0.1",
		}
		for _, target := range getRoutes {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, target, nil)
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("GET %s status = %d, want %d", target, rec.Code, http.StatusBadRequest)
			}
		}

		postCases := []struct {
			route string
			body  string
		}{
			{route: "/api/sonos/control", body: `{"ip":"127.0.0.1","action":"play"}`},
			{route: "/api/sonos/play-favorite", body: `{"ip":"speaker.local","favorite_id":"FV:2/1"}`},
			{route: "/api/sonos/play-stream", body: `{"ip":"169.254.169.254","url":"https://example.com/a.mp3"}`},
			{route: "/api/sonos/queue-add", body: `{"ip":"0.0.0.0","uri":"x-file-cifs://nas/a.mp3"}`},
			{route: "/api/cast/control", body: `{"ip":"localhost","action":"pause"}`},
			{route: "/api/roborock/control", body: `{"id":"","action":"dock"}`},
			{route: "/api/roborock/control", body: `{"id":"144001","action":""}`},
		}
		for _, pc := range postCases {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, pc.route, strings.NewReader(pc.body))
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("POST %s (%s) status = %d, want %d", pc.route, pc.body, rec.Code, http.StatusBadRequest)
			}
		}
	})

	t.Run("sonos_status_skips_non_renderer_bridge", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/sonos/status", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/sonos/status status = %d, want %d", rec.Code, http.StatusOK)
		}
		var got map[string]map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("json.Unmarshal(sonos/status) failed: %v", err)
		}
		bridgeEntry, ok := got["192.168.1.50"]
		if !ok || bridgeEntry["status"] != "BRIDGE" || bridgeEntry["is_renderer"] != false {
			t.Errorf("GET /api/sonos/status[192.168.1.50] = %+v, want status=BRIDGE is_renderer=false", bridgeEntry)
		}
	})
}

func TestResolveUIHandler_EmbeddedFallbackAndDiskPrecedence(t *testing.T) {
	embedded := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>embedded-homectl</title>")},
	}

	t.Run("falls back to embedded FS when default uiDir lacks index.html", func(t *testing.T) {
		missingDir := filepath.Join(t.TempDir(), "nonexistent-ui")
		handler, source := resolveUIHandler(missingDir, false, embedded)
		if source != "embedded://ui/dist" {
			t.Fatalf("resolveUIHandler(missing, flagChanged=false) source = %q, want %q", source, "embedded://ui/dist")
		}
		mux := newAPIMuxWithUI(&mockLutronAPI{}, handler, false)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "embedded-homectl") {
			t.Errorf("GET / (embedded) = (%d, %q), want (200, contains embedded-homectl)", rec.Code, rec.Body.String())
		}
	})

	t.Run("serves disk directory when index.html is present on disk", func(t *testing.T) {
		diskDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(diskDir, "index.html"), []byte("<!doctype html><title>disk-homectl</title>"), 0644); err != nil {
			t.Fatalf("os.WriteFile(index.html) failed: %v", err)
		}
		handler, source := resolveUIHandler(diskDir, false, embedded)
		if source == "embedded://ui/dist" {
			t.Fatalf("resolveUIHandler(diskDir, flagChanged=false) source = %q, want disk path", source)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "disk-homectl") {
			t.Errorf("GET / (disk) = (%d, %q), want (200, contains disk-homectl)", rec.Code, rec.Body.String())
		}
	})

	t.Run("honors explicit --ui flag even when directory is empty", func(t *testing.T) {
		explicitDir := t.TempDir()
		_, source := resolveUIHandler(explicitDir, true, embedded)
		if source == "embedded://ui/dist" {
			t.Errorf("resolveUIHandler(explicitDir, flagChanged=true) source = %q, want explicit disk path", source)
		}
	})
}

func TestAPIMux_LutronGroupsAndPriorityTagging(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.EnsureDir(); err != nil {
		t.Fatalf("config.EnsureDir() failed: %v", err)
	}
	cfgJSON := `{
		"lutron_groups": [
			{
				"id": "media-room",
				"name": "Media Room",
				"zones": ["/zone/1", "/zone/2"],
				"priority": true
			}
		],
		"lutron_priority_zones": ["/zone/1"]
	}`
	if err := os.WriteFile(config.Path("config.json"), []byte(cfgJSON), 0644); err != nil {
		t.Fatalf("os.WriteFile(config.json) failed: %v", err)
	}

	mockLutron := &mockLutronAPI{
		devices: []leap.Device{
			{Href: "/device/1", Name: "Main Dimmer", DeviceType: "WallDimmer", LocalZones: []leap.ZoneLink{{Href: "/zone/1"}}},
			{Href: "/device/2", Name: "Sconce Dimmer", DeviceType: "WallDimmer", LocalZones: []leap.ZoneLink{{Href: "/zone/2"}}},
		},
		statuses: []leap.ZoneStatus{
			{Href: "/zone/1/status", Level: 80},
			{Href: "/zone/2/status", Level: 40},
		},
	}

	mux := newAPIMux(mockLutron, t.TempDir(), false)

	t.Run("devices_include_priority_tag", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/lutron/devices", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/lutron/devices status = %d, want 200", rec.Code)
		}
		var devs []struct {
			Name     string `json:"Name"`
			Priority bool   `json:"Priority"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &devs); err != nil {
			t.Fatalf("json.Unmarshal(lutron/devices) failed: %v", err)
		}
		if len(devs) != 2 || !devs[0].Priority || devs[1].Priority {
			t.Errorf("GET /api/lutron/devices priorities = %+v, want [true, false]", devs)
		}
	})

	t.Run("get_groups_returns_aggregate_levels_and_priority_zones", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/lutron/groups", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/lutron/groups status = %d, want 200", rec.Code)
		}
		var body struct {
			Count  int `json:"count"`
			Groups []struct {
				ID         string             `json:"id"`
				Name       string             `json:"name"`
				Zones      []string           `json:"zones"`
				Priority   bool               `json:"priority"`
				Level      float64            `json:"level"`
				AnyOn      bool               `json:"any_on"`
				OnCount    int                `json:"on_count"`
				ZoneLevels map[string]float64 `json:"zone_levels"`
			} `json:"groups"`
			PriorityZones []string `json:"priority_zones"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("json.Unmarshal(lutron/groups) failed: %v", err)
		}
		if body.Count != 1 || len(body.Groups) != 1 {
			t.Fatalf("GET /api/lutron/groups count = %d, want 1", body.Count)
		}
		g := body.Groups[0]
		if g.ID != "media-room" || g.Level != 60 || !g.AnyOn || g.OnCount != 2 || !g.Priority {
			t.Errorf("GET /api/lutron/groups[0] = %+v, want id=media-room level=60 any_on=true on_count=2 priority=true", g)
		}
		if len(body.PriorityZones) != 1 || body.PriorityZones[0] != "/zone/1" {
			t.Errorf("GET /api/lutron/groups priority_zones = %v, want [/zone/1]", body.PriorityZones)
		}
	})

	t.Run("post_group_sets_all_member_zones", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/lutron/group", strings.NewReader(`{"id":"media-room","level":35}`))
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/lutron/group status = %d body=%s, want 200", rec.Code, rec.Body.String())
		}
		if mockLutron.setCalls["/zone/1"] != 35 || mockLutron.setCalls["/zone/2"] != 35 {
			t.Errorf("POST /api/lutron/group SetLevel calls = %v, want /zone/1=35 and /zone/2=35", mockLutron.setCalls)
		}
	})

	t.Run("post_group_validation_and_origin_guards", func(t *testing.T) {
		cases := []struct {
			name   string
			body   string
			origin string
			want   int
		}{
			{name: "unknown_group", body: `{"id":"unknown","level":50}`, want: http.StatusNotFound},
			{name: "missing_id", body: `{"id":"","level":50}`, want: http.StatusBadRequest},
			{name: "level_out_of_range", body: `{"id":"media-room","level":120}`, want: http.StatusBadRequest},
			{name: "cross_origin_blocked", body: `{"id":"media-room","level":50}`, origin: "https://evil.example", want: http.StatusForbidden},
		}
		for _, tc := range cases {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/lutron/group", strings.NewReader(tc.body))
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("POST /api/lutron/group (%s) status = %d, want %d", tc.name, rec.Code, tc.want)
			}
		}
	})
}

func TestSecurityStreamHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_SECURITY_STREAM_HELPER") != "1" {
		return
	}
	var mode, rtspURL string
	for i, arg := range os.Args {
		if arg == "--" && i+2 < len(os.Args) {
			mode = os.Args[i+1]
			rtspURL = os.Args[i+2]
			break
		}
	}
	switch mode {
	case "ok":
		fmt.Fprint(os.Stdout, "--ffmpeg\r\nContent-Type: image/jpeg\r\nContent-Length: 4\r\n\r\nJPEG\r\n")
		os.Exit(0)
	case "auth_fail":
		fmt.Fprintf(os.Stderr, "[rtsp @ 0x1] method DESCRIBE failed: 401 Unauthorized for %s\n", rtspURL)
		os.Exit(1)
	default:
		os.Exit(2)
	}
}

func TestAPIMux_SecurityStreamProxy(t *testing.T) {
	origCmd := newCameraStreamCmd
	t.Cleanup(func() { newCameraStreamCmd = origCmd })

	helperCmd := func(mode string, capturedURL *string) func(context.Context, string) *exec.Cmd {
		return func(ctx context.Context, rtspURL string) *exec.Cmd {
			if capturedURL != nil {
				*capturedURL = rtspURL
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestSecurityStreamHelperProcess", "--", mode, rtspURL)
			cmd.Env = append(os.Environ(), "GO_WANT_SECURITY_STREAM_HELPER=1")
			return cmd
		}
	}

	t.Run("streams_mjpeg_with_matching_boundary_and_proxy_headers", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if err := config.EnsureDir(); err != nil {
			t.Fatalf("config.EnsureDir() failed: %v", err)
		}
		cfgJSON := `{
			"camera_auth": "admin:topsecret",
			"camera_streams": {
				"192.168.1.200": "/live/ch0"
			}
		}`
		if err := os.WriteFile(config.Path("config.json"), []byte(cfgJSON), 0644); err != nil {
			t.Fatalf("os.WriteFile(config.json) failed: %v", err)
		}

		var gotURL string
		newCameraStreamCmd = helperCmd("ok", &gotURL)

		mux := newAPIMux(&mockLutronAPI{}, t.TempDir(), false)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/security/stream?ip=192.168.1.200", nil)
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/security/stream status = %d body=%q, want %d", rec.Code, rec.Body.String(), http.StatusOK)
		}
		if gotURL != "rtsp://admin:topsecret@192.168.1.200:554/live/ch0" {
			t.Errorf("resolved RTSP URL = %q, want %q", gotURL, "rtsp://admin:topsecret@192.168.1.200:554/live/ch0")
		}
		if got, want := rec.Header().Get("Content-Type"), "multipart/x-mixed-replace; boundary=ffmpeg"; got != want {
			t.Errorf("Content-Type = %q, want %q", got, want)
		}
		if got, want := rec.Header().Get("X-Accel-Buffering"), "no"; got != want {
			t.Errorf("X-Accel-Buffering = %q, want %q", got, want)
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-cache") {
			t.Errorf("Cache-Control = %q, want contains no-cache", got)
		}
		if !rec.Flushed {
			t.Errorf("GET /api/security/stream Flushed = false, want true")
		}
		if !strings.HasPrefix(rec.Body.String(), "--ffmpeg\r\n") {
			t.Errorf("GET /api/security/stream body = %q, want prefix --ffmpeg", rec.Body.String())
		}
	})

	t.Run("immediate_ffmpeg_failure_returns_502_with_redacted_credentials", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if err := config.EnsureDir(); err != nil {
			t.Fatalf("config.EnsureDir() failed: %v", err)
		}
		cfgJSON := `{"camera_auth": "admin:S3cr3tPass!"}`
		if err := os.WriteFile(config.Path("config.json"), []byte(cfgJSON), 0644); err != nil {
			t.Fatalf("os.WriteFile(config.json) failed: %v", err)
		}

		newCameraStreamCmd = helperCmd("auth_fail", nil)

		mux := newAPIMux(&mockLutronAPI{}, t.TempDir(), false)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/security/stream?ip=192.168.1.200", nil)
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("GET /api/security/stream (auth_fail) status = %d, want %d", rec.Code, http.StatusBadGateway)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "401 Unauthorized") {
			t.Errorf("GET /api/security/stream (auth_fail) body = %q, want contains 401 Unauthorized", body)
		}
		if strings.Contains(body, "S3cr3tPass") || strings.Contains(body, "admin:S3cr3tPass") {
			t.Errorf("GET /api/security/stream (auth_fail) leaked credentials in body: %q", body)
		}
	})

	t.Run("ssrf_host_mismatch_in_camera_streams_rejected_with_400", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if err := config.EnsureDir(); err != nil {
			t.Fatalf("config.EnsureDir() failed: %v", err)
		}
		cfgJSON := `{"camera_streams": {"192.168.1.200": "rtsp://10.0.0.5:554/stream"}}`
		if err := os.WriteFile(config.Path("config.json"), []byte(cfgJSON), 0644); err != nil {
			t.Fatalf("os.WriteFile(config.json) failed: %v", err)
		}

		called := false
		newCameraStreamCmd = func(ctx context.Context, rtspURL string) *exec.Cmd {
			called = true
			return origCmd(ctx, rtspURL)
		}

		mux := newAPIMux(&mockLutronAPI{}, t.TempDir(), false)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/security/stream?ip=192.168.1.200", nil)
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET /api/security/stream (host mismatch) status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if called {
			t.Errorf("GET /api/security/stream (host mismatch) invoked ffmpeg, want blocked before exec")
		}
	})
}
