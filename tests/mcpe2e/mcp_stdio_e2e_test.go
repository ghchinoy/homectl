package mcpe2e

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ghchinoy/homectl/modules/sonos"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	buildOnce       sync.Once
	builtBinDir     string
	builtBinErr     error
	sonosBinPath    string
	roborockBinPath string
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() failed: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// ensureBinaries compiles the real mcp-sonos and mcp-roborock binaries once per test run
// so stdio E2E tests always exercise current source without relying on pre-built ./bin/.
func ensureBinaries(t *testing.T) (string, string) {
	t.Helper()
	root := repoRoot(t)
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "homectl-mcpe2e-bin-*")
		if err != nil {
			builtBinErr = err
			return
		}
		builtBinDir = dir
		sonosBinPath = filepath.Join(dir, "mcp-sonos")
		roborockBinPath = filepath.Join(dir, "mcp-roborock")

		for _, target := range []struct {
			out string
			pkg string
		}{
			{sonosBinPath, "./cmd/mcp-sonos"},
			{roborockBinPath, "./cmd/mcp-roborock"},
		} {
			cmd := exec.Command("go", "build", "-o", target.out, target.pkg)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				builtBinErr = &exec.Error{Name: target.pkg, Err: err}
				_ = out
				return
			}
		}
	})
	if builtBinErr != nil {
		t.Fatalf("failed to build MCP binaries: %v", builtBinErr)
	}
	return sonosBinPath, roborockBinPath
}

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinDir != "" {
		_ = os.RemoveAll(builtBinDir)
	}
	os.Exit(code)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func connectStdioMCP(t *testing.T, binPath string, extraEnv []string) (*mcp.ClientSession, *lockedBuffer, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)

	cmd := exec.Command(binPath)
	cmd.Env = append(os.Environ(), extraEnv...)
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr

	transport := &mcp.CommandTransport{Command: cmd}
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "homectl-mcpe2e-harness",
		Version: "1.0.0",
	}, nil)

	start := time.Now()
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		cancel()
		t.Fatalf("Connect(%s) over stdio failed: %v (stderr: %s)", filepath.Base(binPath), err, stderr.String())
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("%s cold-start handshake took %v, want <= 3s", filepath.Base(binPath), elapsed)
	}

	cleanup := func() {
		_ = session.Close()
		cancel()
	}
	return session, stderr, cleanup
}

// TestMCPContractAndTokenBudget enforces homectl's cross-server MCP governance rules
// over real stdio subprocesses: tool-count ceiling (<=12), SEP-2106 object input schemas,
// non-empty descriptions, tool annotations, enum introspection, and prompt token budget.
func TestMCPContractAndTokenBudget(t *testing.T) {
	sonosBin, roborockBin := ensureBinaries(t)

	cases := []struct {
		name          string
		binPath       string
		wantToolCount int
		maxTokens     int
		expectedEnums map[string]map[string][]string
	}{
		{
			name:          "mcp-sonos",
			binPath:       sonosBin,
			wantToolCount: 12,
			maxTokens:     2500, // ~1500 target + enum metadata headroom
			expectedEnums: map[string]map[string][]string{
				"sonos_control": {
					"action": {"play", "pause", "stop", "next", "previous", "prev", "seek_track", "seek_time", "join", "leave", "unjoin"},
				},
				"sonos_queue_edit": {
					"action":      {"remove", "clear", "reorder", "shuffle", "repeat", "crossfade"},
					"repeat_mode": {"off", "all", "one"},
				},
			},
		},
		{
			name:          "mcp-roborock",
			binPath:       roborockBin,
			wantToolCount: 6,
			maxTokens:     1500, // input-schema + description prompt footprint
			expectedEnums: map[string]map[string][]string{
				"roborock_control": {
					"action": {"start", "pause", "stop", "dock", "find", "clean_rooms", "fan_power", "water_mode", "request_map"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			xdg := t.TempDir()
			session, stderr, cleanup := connectStdioMCP(t, tc.binPath, []string{
				"XDG_CONFIG_HOME=" + xdg,
			})
			defer cleanup()

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			listRes, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatalf("session.ListTools(%s) failed: %v (stderr: %s)", tc.name, err, stderr.String())
			}

			if len(listRes.Tools) > 12 {
				t.Errorf("%s exposes %d tools, exceeds AGENTS.md 12-tool cap", tc.name, len(listRes.Tools))
			}
			if len(listRes.Tools) != tc.wantToolCount {
				t.Errorf("%s tool count: got: %d, want: %d", tc.name, len(listRes.Tools), tc.wantToolCount)
			}

			// Measure prompt-facing tool declaration footprint (name, description, inputSchema)
			// separately from outputSchema so typed SEP-2106 output schemas don't penalize input budget.
			type promptTool struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				InputSchema any    `json:"inputSchema"`
			}
			promptTools := make([]promptTool, 0, len(listRes.Tools))
			for _, tool := range listRes.Tools {
				promptTools = append(promptTools, promptTool{
					Name:        tool.Name,
					Description: tool.Description,
					InputSchema: tool.InputSchema,
				})
			}
			rawTools, err := json.Marshal(promptTools)
			if err != nil {
				t.Fatalf("json.Marshal(promptTools) failed: %v", err)
			}
			estTokens := len(rawTools) / 4
			t.Logf("%s: %d tools, prompt schema footprint %d bytes (~%d est. tokens)", tc.name, len(listRes.Tools), len(rawTools), estTokens)
			if estTokens > tc.maxTokens {
				t.Errorf("%s estimated prompt schema tokens: got: %d, want <= %d", tc.name, estTokens, tc.maxTokens)
			}

			toolsByName := make(map[string]*mcp.Tool, len(listRes.Tools))
			for _, tool := range listRes.Tools {
				toolsByName[tool.Name] = tool
				if strings.TrimSpace(tool.Description) == "" {
					t.Errorf("tool %q has empty description", tool.Name)
				}
				if tool.Annotations == nil {
					t.Errorf("tool %q missing ToolAnnotations", tool.Name)
				}
				schemaBytes, err := json.Marshal(tool.InputSchema)
				if err != nil {
					t.Fatalf("marshal InputSchema for %q: %v", tool.Name, err)
				}
				var sch struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(schemaBytes, &sch); err != nil {
					t.Fatalf("unmarshal InputSchema for %q: %v", tool.Name, err)
				}
				if sch.Type != "object" {
					t.Errorf("tool %q InputSchema.type: got: %q, want: %q", tool.Name, sch.Type, "object")
				}
			}

			for toolName, propEnums := range tc.expectedEnums {
				tool, ok := toolsByName[toolName]
				if !ok {
					t.Fatalf("session.ListTools(%s) missing tool %q", tc.name, toolName)
				}
				rawSchema, _ := json.Marshal(tool.InputSchema)
				var parsed struct {
					Properties map[string]struct {
						Enum []string `json:"enum"`
					} `json:"properties"`
				}
				_ = json.Unmarshal(rawSchema, &parsed)
				for prop, want := range propEnums {
					got := parsed.Properties[prop].Enum
					if len(got) != len(want) {
						t.Errorf("%s.%s enum: got: %v, want: %v", toolName, prop, got, want)
						continue
					}
					for i := range want {
						if got[i] != want[i] {
							t.Errorf("%s.%s enum[%d]: got: %q, want: %q", toolName, prop, i, got[i], want[i])
						}
					}
				}
			}
		})
	}
}

// TestMCPSonosStdioE2E launches the real compiled mcp-sonos binary over stdio against a
// local stateful mock UPnP speaker and verifies end-to-end SOAP, cache, safety guardrails,
// non-null empty arrays, and DHCP cache IP refresh.
func TestMCPSonosStdioE2E(t *testing.T) {
	sonosBin, _ := ensureBinaries(t)
	speaker := NewMockSonosSpeaker()
	defer speaker.Close()

	xdg := t.TempDir()
	cacheDir := filepath.Join(xdg, "homectl")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s) failed: %v", cacheDir, err)
	}

	// Seed sonos_cache.json with an S2 Arc pointing to our loopback mock speaker,
	// an S1 Play:5, a non-rendering S1 Bridge, and a speaker with a stale IP to test refresh.
	seedCache := []sonos.Device{
		{
			Name:        "Living Room",
			IP:          speaker.Addr(),
			RinconID:    "RINCON_ARC000000001",
			ModelName:   "Sonos Arc",
			ModelNumber: "S19",
			Generation:  "S2",
			IsRenderer:  true,
		},
		{
			Name:        "Move 2",
			IP:          "192.168.1.120", // stale IP; topology will report 192.168.1.44
			RinconID:    "RINCON_MOVE20000002",
			ModelName:   "Sonos Move 2",
			ModelNumber: "S44",
			Generation:  "S2",
			IsRenderer:  true,
		},
		{
			Name:        "Study",
			IP:          "192.168.1.150",
			RinconID:    "RINCON_S1PLAY500003",
			ModelName:   "Sonos Play:5 (Gen 1)",
			ModelNumber: "S5",
			Generation:  "S1",
			IsRenderer:  true,
		},
		{
			Name:        "Network Bridge",
			IP:          "192.168.1.160",
			RinconID:    "RINCON_BRIDGE000004",
			ModelName:   "Sonos Bridge",
			ModelNumber: "ZB100",
			Generation:  "S1",
			IsRenderer:  false,
		},
	}
	cacheBytes, err := json.MarshalIndent(seedCache, "", "  ")
	if err != nil {
		t.Fatalf("marshal seed cache: %v", err)
	}
	cachePath := filepath.Join(cacheDir, "sonos_cache.json")
	if err := os.WriteFile(cachePath, cacheBytes, 0644); err != nil {
		t.Fatalf("write seed cache: %v", err)
	}

	// Topology reports Move 2 moved to 192.168.1.44.
	speaker.TopologyXML = `<ZoneGroupState><ZoneGroups>` +
		`<ZoneGroup Coordinator="RINCON_ARC000000001" ID="RINCON_ARC000000001:1">` +
		`<ZoneGroupMember UUID="RINCON_ARC000000001" Location="http://` + speaker.Addr() + `/xml/device_description.xml" ZoneName="Living Room"/>` +
		`</ZoneGroup>` +
		`<ZoneGroup Coordinator="RINCON_MOVE20000002" ID="RINCON_MOVE20000002:1">` +
		`<ZoneGroupMember UUID="RINCON_MOVE20000002" Location="http://192.168.1.44:1400/xml/device_description.xml" ZoneName="Move 2"/>` +
		`</ZoneGroup>` +
		`</ZoneGroups></ZoneGroupState>`

	session, stderr, cleanup := connectStdioMCP(t, sonosBin, []string{
		"XDG_CONFIG_HOME=" + xdg,
		"HOMECTL_SONOS_DISABLE_DISCOVERY=1",
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// 1. sonos_list_speakers (cached)
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_list_speakers",
		Arguments: map[string]any{"refresh": false},
	})
	if err != nil || res.IsError {
		t.Fatalf("sonos_list_speakers failed: err=%v res=%+v stderr=%s", err, res, stderr.String())
	}
	if !strings.Contains(res.Content[1].(*mcp.TextContent).Text, `"count":4`) {
		t.Errorf("sonos_list_speakers payload = %s, want count:4", res.Content[1].(*mcp.TextContent).Text)
	}

	// 2. sonos_get_now_playing (real SOAP round-trips against mock UPnP speaker)
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_get_now_playing",
		Arguments: map[string]any{"ip": speaker.Addr()},
	})
	if err != nil || res.IsError {
		t.Fatalf("sonos_get_now_playing failed: err=%v res=%+v", err, res)
	}
	npJSON := res.Content[1].(*mcp.TextContent).Text
	if !strings.Contains(npJSON, `"title":"So What"`) || !strings.Contains(npJSON, `"artist":"Miles Davis"`) {
		t.Errorf("sonos_get_now_playing payload = %s, want So What / Miles Davis", npJSON)
	}

	// 3. sonos_set_volume with relative delta (+5: 25 -> 30)
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_set_volume",
		Arguments: map[string]any{"ip": speaker.Addr(), "delta": 5},
	})
	if err != nil || res.IsError {
		t.Fatalf("sonos_set_volume failed: err=%v res=%+v", err, res)
	}
	if speaker.Volume != 30 {
		t.Errorf("mock speaker volume: got: %d, want: 30", speaker.Volume)
	}

	// 4. sonos_control(pause) updates mock transport state over SOAP
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_control",
		Arguments: map[string]any{"ip": speaker.Addr(), "action": "pause"},
	})
	if err != nil || res.IsError {
		t.Fatalf("sonos_control(pause) failed: err=%v res=%+v", err, res)
	}
	if speaker.TransportState != "PAUSED_PLAYBACK" {
		t.Errorf("mock speaker transport state: got: %q, want: %q", speaker.TransportState, "PAUSED_PLAYBACK")
	}

	// 5. Safety guardrails: Bridge playback blocked & S1/S2 cross-gen join blocked
	bridgeRes, bridgeErr := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_control",
		Arguments: map[string]any{"ip": "192.168.1.160", "action": "play"},
	})
	if bridgeErr == nil && (bridgeRes == nil || !bridgeRes.IsError) {
		t.Errorf("sonos_control(play on Bridge) succeeded, want non-renderer rejection")
	}

	crossGenRes, crossGenErr := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_control",
		Arguments: map[string]any{"ip": speaker.Addr(), "action": "join", "target": "Study"},
	})
	if crossGenErr == nil && (crossGenRes == nil || !crossGenRes.IsError) {
		t.Errorf("sonos_control(join S2->S1) succeeded, want cross-generation rejection")
	}

	// 6. Empty queue & empty favorites serialize [] (not null)
	speaker.EmptyQueue = true
	speaker.EmptyFavorites = true

	qRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_get_queue",
		Arguments: map[string]any{"ip": speaker.Addr()},
	})
	if err != nil || qRes.IsError {
		t.Fatalf("sonos_get_queue failed: err=%v res=%+v", err, qRes)
	}
	qPayload := qRes.Content[1].(*mcp.TextContent).Text
	if !strings.Contains(qPayload, `"items":[]`) || strings.Contains(qPayload, `"items":null`) {
		t.Errorf("sonos_get_queue empty payload = %s, want \"items\":[]", qPayload)
	}

	fRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_list_favorites",
		Arguments: map[string]any{"ip": speaker.Addr()},
	})
	if err != nil || fRes.IsError {
		t.Fatalf("sonos_list_favorites failed: err=%v res=%+v", err, fRes)
	}
	fPayload := fRes.Content[1].(*mcp.TextContent).Text
	if !strings.Contains(fPayload, `"favorites":[]`) || strings.Contains(fPayload, `"favorites":null`) {
		t.Errorf("sonos_list_favorites empty payload = %s, want \"favorites\":[]", fPayload)
	}

	// 7. Dry-run queue edit sends zero RemoveAllTracksFromQueue SOAP requests
	beforeActions := len(speaker.Actions())
	dryRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_queue_edit",
		Arguments: map[string]any{"ip": speaker.Addr(), "action": "clear", "dry_run": true},
	})
	if err != nil || dryRes.IsError {
		t.Fatalf("sonos_queue_edit(dry_run) failed: err=%v res=%+v", err, dryRes)
	}
	if len(speaker.Actions()) != beforeActions {
		t.Errorf("sonos_queue_edit(dry_run) issued SOAP requests: got: %d new, want: 0", len(speaker.Actions())-beforeActions)
	}

	// 8. sonos_get_topology refreshes drifted IP for RINCON_MOVE20000002 in sonos_cache.json
	topoRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "sonos_get_topology",
		Arguments: map[string]any{"ip": speaker.Addr()},
	})
	if err != nil || topoRes.IsError {
		t.Fatalf("sonos_get_topology failed: err=%v res=%+v", err, topoRes)
	}
	updatedRaw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", cachePath, err)
	}
	var updatedDevices []sonos.Device
	if err := json.Unmarshal(updatedRaw, &updatedDevices); err != nil {
		t.Fatalf("Unmarshal updated cache failed: %v", err)
	}
	var move2IP string
	for _, d := range updatedDevices {
		if d.RinconID == "RINCON_MOVE20000002" {
			move2IP = d.IP
		}
	}
	if move2IP != "192.168.1.44" {
		t.Errorf("refreshed cached Move 2 IP: got: %q, want: %q", move2IP, "192.168.1.44")
	}
}

// TestMCPRoborockStdioE2E launches the real compiled mcp-roborock binary over stdio against
// a local mock Roborock control API server and exercises all 6 tools end-to-end.
func TestMCPRoborockStdioE2E(t *testing.T) {
	_, roborockBin := ensureBinaries(t)
	ctrl := NewMockRoborockControl()
	defer ctrl.Close()

	xdg := t.TempDir()
	session, stderr, cleanup := connectStdioMCP(t, roborockBin, []string{
		"XDG_CONFIG_HOME=" + xdg,
		"HOMECTL_ROBOROCK_CONTROL_URL=" + ctrl.Server.URL,
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	calls := []struct {
		name    string
		args    map[string]any
		wantSub string
	}{
		{"roborock_list_devices", map[string]any{}, `"Hallway Vacuum"`},
		{"roborock_get_status", map[string]any{"id": "144001"}, `"battery":88`},
		{"roborock_get_rooms", map[string]any{"id": "144001"}, `"Kitchen"`},
		{"roborock_get_telemetry", map[string]any{"limit": 10}, `"mqtt_dps"`},
		{"roborock_camera_info", map[string]any{}, `"144001"`},
		{"roborock_control", map[string]any{"id": "144001", "action": "dock", "dry_run": true}, `"dry_run":true`},
	}

	for _, tc := range calls {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      tc.name,
			Arguments: tc.args,
		})
		if err != nil || res.IsError {
			t.Fatalf("CallTool(%s) failed: err=%v res=%+v stderr=%s", tc.name, err, res, stderr.String())
		}
		var combined strings.Builder
		for _, c := range res.Content {
			if tcContent, ok := c.(*mcp.TextContent); ok {
				combined.WriteString(tcContent.Text)
			}
		}
		if !strings.Contains(combined.String(), tc.wantSub) {
			t.Errorf("CallTool(%s) output = %s, want substring %s", tc.name, combined.String(), tc.wantSub)
		}
	}
}
