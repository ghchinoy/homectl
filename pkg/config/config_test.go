package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetPath(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	if got, want := ConfigDir(), filepath.Join(tempDir, "homectl"); got != want {
		t.Fatalf("ConfigDir(XDG_CONFIG_HOME=%q) = %q, want %q", tempDir, got, want)
	}
	p := Path("test.json")
	if got := filepath.Base(p); got != "test.json" {
		t.Errorf("Path(%q) base = %q, want %q", "test.json", got, "test.json")
	}
}

func TestNicknamesSaveAndLoad(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	if err := EnsureDir(); err != nil {
		t.Fatalf("config.EnsureDir() = %v, want nil", err)
	}

	testNicknames := map[string]string{
		"192.168.1.100": "Living Room Sonos",
		"/zone/1":       "Kitchen Pendant",
	}

	if err := SaveNicknames(testNicknames); err != nil {
		t.Fatalf("SaveNicknames(%v) = %v, want nil", testNicknames, err)
	}

	loaded := LoadNicknames()
	if len(loaded) != 2 {
		t.Fatalf("len(LoadNicknames()) = %d, want 2", len(loaded))
	}

	if got := loaded["192.168.1.100"]; got != "Living Room Sonos" {
		t.Errorf("config.LoadNicknames()[192.168.1.100] = %q, want %q", got, "Living Room Sonos")
	}
	if got := loaded["/zone/1"]; got != "Kitchen Pendant" {
		t.Errorf("config.LoadNicknames()[/zone/1] = %q, want %q", got, "Kitchen Pendant")
	}
}

func TestLoadConfigWithAPIHost(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	if err := EnsureDir(); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}

	configJSON := `{
		"callback_ip": "192.168.1.100",
		"camera_auth": "user:pass",
		"api_host": "100.85.12.34"
	}`
	if err := os.WriteFile(Path("config.json"), []byte(configJSON), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cfg := LoadConfig()
	if cfg.APIHost != "100.85.12.34" {
		t.Errorf("config.LoadConfig().APIHost = %q, want %q", cfg.APIHost, "100.85.12.34")
	}
	if cfg.CallbackIP != "192.168.1.100" {
		t.Errorf("config.LoadConfig().CallbackIP = %q, want %q", cfg.CallbackIP, "192.168.1.100")
	}
}

func TestLoadConfigLutronGroupsAndPriorityZones(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	if err := EnsureDir(); err != nil {
		t.Fatalf("EnsureDir(%q) failed: %v", tempDir, err)
	}

	configJSON := `{
		"lutron_groups": [
			{
				"id": "media-room",
				"name": "Media Room",
				"zones": ["/zone/1", "/zone/2/status", "/zone/1"],
				"priority": true
			},
			{
				"name": "Living Area",
				"zones": ["/zone/3", "/zone/4"]
			}
		],
		"lutron_priority_zones": ["/zone/1", "/zone/5/status", "/zone/1"]
	}`
	if err := os.WriteFile(Path("config.json"), []byte(configJSON), 0644); err != nil {
		t.Fatalf("os.WriteFile(config.json) failed: %v", err)
	}

	cfg := LoadConfig()
	groups := cfg.NormalizedLutronGroups()
	if len(groups) != 2 {
		t.Fatalf("NormalizedLutronGroups() len = %d, want 2", len(groups))
	}
	if groups[0].ID != "media-room" || len(groups[0].Zones) != 2 || groups[0].Zones[1] != "/zone/2" || !groups[0].Priority {
		t.Errorf("NormalizedLutronGroups()[0] = %+v, want id=media-room zones=[/zone/1 /zone/2] priority=true", groups[0])
	}
	if groups[1].ID != "living-area" {
		t.Errorf("NormalizedLutronGroups()[1].ID = %q, want %q", groups[1].ID, "living-area")
	}

	found, ok := cfg.FindLutronGroup("MEDIA ROOM")
	if !ok || found.ID != "media-room" {
		t.Errorf("FindLutronGroup(%q) = (%+v, %v), want id=media-room", "MEDIA ROOM", found, ok)
	}
	if _, ok := cfg.FindLutronGroup("nonexistent"); ok {
		t.Errorf("FindLutronGroup(%q) = true, want false", "nonexistent")
	}

	prio := cfg.NormalizedLutronPriorityZones()
	if len(prio) != 2 || prio[0] != "/zone/1" || prio[1] != "/zone/5" {
		t.Errorf("NormalizedLutronPriorityZones() = %v, want [/zone/1 /zone/5]", prio)
	}
	prioSet := cfg.LutronPriorityZoneSet()
	if !prioSet["/zone/1"] || !prioSet["/zone/5"] || prioSet["/zone/3"] {
		t.Errorf("LutronPriorityZoneSet() = %v, want /zone/1 and /zone/5 true", prioSet)
	}
}

func TestResolveCameraRTSPURL(t *testing.T) {
	tests := []struct {
		name    string
		cfg     AppConfig
		ip      string
		want    string
		wantErr bool
	}{
		{
			name: "bare_ip_no_auth",
			cfg:  AppConfig{},
			ip:   "192.168.1.200",
			want: "rtsp://192.168.1.200:554",
		},
		{
			name: "global_camera_auth",
			cfg:  AppConfig{CameraAuth: "admin:s3cr3t"},
			ip:   "192.168.1.200",
			want: "rtsp://admin:s3cr3t@192.168.1.200:554",
		},
		{
			name: "global_camera_auth_special_chars_encoded",
			cfg:  AppConfig{CameraAuth: "admin:p@ss:word"},
			ip:   "192.168.1.200",
			want: "rtsp://admin:p%40ss%3Aword@192.168.1.200:554",
		},
		{
			name: "relative_path_with_leading_slash",
			cfg: AppConfig{
				CameraAuth:    "admin:pass",
				CameraStreams: map[string]string{"192.168.1.200": "/live/ch0?subtype=1"},
			},
			ip:   "192.168.1.200",
			want: "rtsp://admin:pass@192.168.1.200:554/live/ch0?subtype=1",
		},
		{
			name: "relative_path_without_leading_slash",
			cfg: AppConfig{
				CameraStreams: map[string]string{"192.168.1.200": "h264Preview_01_main"},
			},
			ip:   "192.168.1.200",
			want: "rtsp://192.168.1.200:554/h264Preview_01_main",
		},
		{
			name: "full_rtsp_url_inherits_global_auth_when_missing",
			cfg: AppConfig{
				CameraAuth:    "admin:globalpass",
				CameraStreams: map[string]string{"192.168.1.200": "rtsp://192.168.1.200:8554/stream1"},
			},
			ip:   "192.168.1.200",
			want: "rtsp://admin:globalpass@192.168.1.200:8554/stream1",
		},
		{
			name: "full_rtsp_url_preserves_per_camera_credentials",
			cfg: AppConfig{
				CameraAuth:    "admin:globalpass",
				CameraStreams: map[string]string{"192.168.1.200": "rtsps://camuser:campass@192.168.1.200:322/live"},
			},
			ip:   "192.168.1.200",
			want: "rtsps://camuser:campass@192.168.1.200:322/live",
		},
		{
			name: "ssrf_host_mismatch_rejected",
			cfg: AppConfig{
				CameraStreams: map[string]string{"192.168.1.200": "rtsp://192.168.1.99:554/stream1"},
			},
			ip:      "192.168.1.200",
			wantErr: true,
		},
		{
			name: "non_rtsp_scheme_rejected",
			cfg: AppConfig{
				CameraStreams: map[string]string{"192.168.1.200": "http://192.168.1.200/video"},
			},
			ip:      "192.168.1.200",
			wantErr: true,
		},
		{
			name: "protocol_relative_path_rejected",
			cfg: AppConfig{
				CameraStreams: map[string]string{"192.168.1.200": "//10.0.0.5/stream"},
			},
			ip:      "192.168.1.200",
			wantErr: true,
		},
		{
			name:    "invalid_ip_rejected",
			cfg:     AppConfig{},
			ip:      "camera.local",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.cfg.ResolveCameraRTSPURL(tc.ip)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolveCameraRTSPURL(%q) = (%q, nil), want error", tc.ip, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveCameraRTSPURL(%q) unexpected error: %v", tc.ip, err)
			}
			if got != tc.want {
				t.Errorf("ResolveCameraRTSPURL(%q) = %q, want %q", tc.ip, got, tc.want)
			}
		})
	}
}

func TestRedactURLCredentials(t *testing.T) {
	in := "[rtsp @ 0x1] rtsp://admin:SuperSecret@192.168.1.200:554/live/ch0: Server returned 401 Unauthorized"
	got := RedactURLCredentials(in)
	want := "[rtsp @ 0x1] rtsp://***@192.168.1.200:554/live/ch0: Server returned 401 Unauthorized"
	if got != want {
		t.Errorf("RedactURLCredentials(%q) = %q, want %q", in, got, want)
	}
}
