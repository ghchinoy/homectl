package mcpeval

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/mcp"
)

// MockSonosSpeaker simulates a stateful Sonos UPnP SOAP speaker on loopback.
type MockSonosSpeaker struct {
	mu             sync.Mutex
	Server         *httptest.Server
	Volume         int
	TransportState string
	RecordedSOAPs  []string
}

// NewMockSonosSpeaker starts a local mock Sonos UPnP SOAP server.
func NewMockSonosSpeaker() *MockSonosSpeaker {
	m := &MockSonosSpeaker{
		Volume:         25,
		TransportState: "PLAYING",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/MediaRenderer/RenderingControl/Control", m.handleRenderingControl)
	mux.HandleFunc("/MediaRenderer/AVTransport/Control", m.handleAVTransport)
	mux.HandleFunc("/MediaServer/ContentDirectory/Control", m.handleContentDirectory)
	mux.HandleFunc("/ZoneGroupTopology/Control", m.handleZoneGroupTopology)
	mux.HandleFunc("/MusicServices/Control", m.handleMusicServices)

	m.Server = httptest.NewServer(mux)
	return m
}

// Addr returns host:port suitable for modules/sonos.NewClient.
func (m *MockSonosSpeaker) Addr() string {
	return strings.TrimPrefix(m.Server.URL, "http://")
}

// CurrentVolume returns the current volume safely.
func (m *MockSonosSpeaker) CurrentVolume() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Volume
}

// SetCurrentVolume resets the mock volume between eval scenarios.
func (m *MockSonosSpeaker) SetCurrentVolume(v int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Volume = v
}

// Close shuts down the mock Sonos server.
func (m *MockSonosSpeaker) Close() {
	m.Server.Close()
}

func parseSOAPAction(r *http.Request) string {
	raw := strings.Trim(r.Header.Get("SOAPACTION"), `"`)
	if idx := strings.LastIndex(raw, "#"); idx != -1 {
		return raw[idx+1:]
	}
	return raw
}

func readBody(r *http.Request) string {
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	return string(b)
}

func xmlElem(body, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	start := strings.Index(body, openTag)
	if start == -1 {
		return ""
	}
	start += len(openTag)
	end := strings.Index(body[start:], closeTag)
	if end == -1 {
		return ""
	}
	return body[start : start+end]
}

func escapeXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (m *MockSonosSpeaker) record(action string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.RecordedSOAPs = append(m.RecordedSOAPs, action)
}

func (m *MockSonosSpeaker) handleRenderingControl(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	body := readBody(r)
	m.record("RenderingControl#" + action)
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")

	switch action {
	case "GetVolume":
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetVolumeResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"><CurrentVolume>%d</CurrentVolume></u:GetVolumeResponse></s:Body></s:Envelope>`, m.CurrentVolume())
	case "SetVolume":
		if raw := xmlElem(body, "DesiredVolume"); raw != "" {
			if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				m.SetCurrentVolume(v)
			}
		}
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetVolumeResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"/></s:Body></s:Envelope>`)
	default:
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"/></s:Body></s:Envelope>`, action)
	}
}

func (m *MockSonosSpeaker) handleAVTransport(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	_ = readBody(r)
	m.record("AVTransport#" + action)
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")

	switch action {
	case "GetTransportInfo":
		m.mu.Lock()
		st := m.TransportState
		m.mu.Unlock()
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetTransportInfoResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><CurrentTransportState>%s</CurrentTransportState><CurrentTransportStatus>OK</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed></u:GetTransportInfoResponse></s:Body></s:Envelope>`, st)
	case "GetPositionInfo":
		didl := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="-1"><dc:title>So What</dc:title><dc:creator>Miles Davis</dc:creator><upnp:album>Kind of Blue</upnp:album></item></DIDL-Lite>`
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetPositionInfoResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><Track>1</Track><TrackDuration>0:09:22</TrackDuration><TrackMetaData>%s</TrackMetaData><TrackURI>x-sonos-http:track1.flac</TrackURI><RelTime>0:01:30</RelTime></u:GetPositionInfoResponse></s:Body></s:Envelope>`, escapeXML(didl))
	case "GetMediaInfo":
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetMediaInfoResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><NrTracks>5</NrTracks><CurrentURI>x-rincon-queue:RINCON_ARC000000001#0</CurrentURI></u:GetMediaInfoResponse></s:Body></s:Envelope>`)
	case "GetTransportSettings":
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetTransportSettingsResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><PlayMode>NORMAL</PlayMode></u:GetTransportSettingsResponse></s:Body></s:Envelope>`)
	case "GetCrossfadeMode":
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetCrossfadeModeResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><CrossfadeMode>0</CrossfadeMode></u:GetCrossfadeModeResponse></s:Body></s:Envelope>`)
	case "Pause":
		m.mu.Lock()
		m.TransportState = "PAUSED_PLAYBACK"
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:PauseResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "Play":
		m.mu.Lock()
		m.TransportState = "PLAYING"
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:PlayResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	default:
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`, action)
	}
}

func (m *MockSonosSpeaker) handleContentDirectory(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	_ = readBody(r)
	m.record("ContentDirectory#" + action)
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	emptyDIDL := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"></DIDL-Lite>`
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:BrowseResponse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><Result>%s</Result><NumberReturned>0</NumberReturned><TotalMatches>0</TotalMatches></u:BrowseResponse></s:Body></s:Envelope>`, escapeXML(emptyDIDL))
}

func (m *MockSonosSpeaker) handleZoneGroupTopology(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	m.record("ZoneGroupTopology#" + action)
	topo := fmt.Sprintf(`<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="RINCON_ARC000000001" ID="RINCON_ARC000000001:1"><ZoneGroupMember UUID="RINCON_ARC000000001" Location="http://%s/xml/device_description.xml" ZoneName="Living Room"/></ZoneGroup></ZoneGroups></ZoneGroupState>`, m.Addr())
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetZoneGroupStateResponse xmlns:u="urn:schemas-upnp-org:service:ZoneGroupTopology:1"><ZoneGroupState>%s</ZoneGroupState></u:GetZoneGroupStateResponse></s:Body></s:Envelope>`, escapeXML(topo))
}

func (m *MockSonosSpeaker) handleMusicServices(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	m.record("MusicServices#" + action)
	svcList := `<Services><Service Id="9" Name="Spotify" Version="1.1" Uri="https://spotify.example/smapi" SecureUri="https://spotify.example/smapi" Capabilities="513"/></Services>`
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:ListAvailableServicesResponse xmlns:u="urn:schemas-upnp-org:service:MusicServices:1"><AvailableServiceDescriptorList>%s</AvailableServiceDescriptorList></u:ListAvailableServicesResponse></s:Body></s:Envelope>`, escapeXML(svcList))
}

// MockRoborockControl simulates the homectl roborock local control HTTP API.
type MockRoborockControl struct {
	mu              sync.Mutex
	Server          *httptest.Server
	ControlRequests []map[string]any
}

// NewMockRoborockControl starts a local mock Roborock control HTTP server.
func NewMockRoborockControl() *MockRoborockControl {
	m := &MockRoborockControl{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/roborock/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"devices": []map[string]any{{
				"did":        "144001",
				"duid":       "duid-144",
				"name":       "Hallway Vacuum",
				"model":      "roborock.vacuum.a144",
				"connected":  true,
				"battery":    88,
				"state_name": "charging",
			}},
		})
	})
	mux.HandleFunc("/api/roborock/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     r.URL.Query().Get("id"),
			"status": []map[string]any{{"battery": 88, "state": 8, "fan_power": 102}},
		})
	})
	mux.HandleFunc("/api/roborock/rooms", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    r.URL.Query().Get("id"),
			"rooms": []map[string]any{{"segment_id": 16, "name": "Kitchen"}, {"segment_id": 17, "name": "Living Room"}},
		})
	})
	mux.HandleFunc("/api/roborock/telemetry", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count":  1,
			"events": []map[string]any{{"kind": "mqtt_dps", "did": "144001", "summary": "121=8 122=88"}},
		})
	})
	mux.HandleFunc("/api/roborock/camera", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count":   1,
			"cameras": []map[string]any{{"did": "144001", "model": "roborock.vacuum.a144", "turn_running": true}},
		})
	})
	mux.HandleFunc("/api/roborock/control", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload)
		m.mu.Lock()
		m.ControlRequests = append(m.ControlRequests, payload)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"dry_run": payload["dry_run"],
			"id":      payload["id"],
			"action":  payload["action"],
		})
	})

	m.Server = httptest.NewServer(mux)
	return m
}

// RecordedControls returns a copy of control requests received.
func (m *MockRoborockControl) RecordedControls() []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]map[string]any, len(m.ControlRequests))
	copy(out, m.ControlRequests)
	return out
}

// Close shuts down the mock Roborock control server.
func (m *MockRoborockControl) Close() {
	m.Server.Close()
}

// EvalEnv holds the compiled MCP binaries, local mock servers, isolated XDG dir,
// and connected Genkit MCPHost.
type EvalEnv struct {
	RepoRoot string
	TempDir  string
	Sonos    *MockSonosSpeaker
	Roborock *MockRoborockControl
	Host     *mcp.MCPHost
}

// StartEvalEnv builds mcp-sonos and mcp-roborock from repoRoot, starts local mock device
// servers, seeds an isolated XDG config dir, and connects a Genkit MCPHost to both servers.
func StartEvalEnv(ctx context.Context, g *genkit.Genkit, repoRoot string) (*EvalEnv, error) {
	tmpDir, err := os.MkdirTemp("", "homectl-genkit-eval-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}

	sonosBin := filepath.Join(tmpDir, "mcp-sonos")
	roborockBin := filepath.Join(tmpDir, "mcp-roborock")
	for _, target := range []struct {
		out string
		pkg string
	}{
		{sonosBin, "./cmd/mcp-sonos"},
		{roborockBin, "./cmd/mcp-roborock"},
	} {
		cmd := exec.CommandContext(ctx, "go", "build", "-o", target.out, target.pkg)
		cmd.Dir = repoRoot
		// Ensure the root repo build uses the root go.work, not GOWORK=off from evals/mcp.
		cmd.Env = filterEnv(os.Environ(), "GOWORK")
		if out, err := cmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, fmt.Errorf("build %s: %w: %s", target.pkg, err, string(out))
		}
	}

	sonosMock := NewMockSonosSpeaker()
	roborockMock := NewMockRoborockControl()

	xdgDir := filepath.Join(tmpDir, "xdg")
	cfgDir := filepath.Join(xdgDir, "homectl")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		sonosMock.Close()
		roborockMock.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("create xdg dir: %w", err)
	}

	cachePayload := []map[string]any{
		{
			"Name":        "Living Room",
			"IP":          sonosMock.Addr(),
			"RinconID":    "RINCON_ARC000000001",
			"ModelName":   "Sonos Arc",
			"ModelNumber": "S19",
			"Generation":  "S2",
			"IsRenderer":  true,
		},
		{
			"Name":        "Study",
			"IP":          "192.168.1.150",
			"RinconID":    "RINCON_S1PLAY500003",
			"ModelName":   "Sonos Play:5 (Gen 1)",
			"ModelNumber": "S5",
			"Generation":  "S1",
			"IsRenderer":  true,
		},
		{
			"Name":        "Network Bridge",
			"IP":          "192.168.1.160",
			"RinconID":    "RINCON_BRIDGE000004",
			"ModelName":   "Sonos Bridge",
			"ModelNumber": "ZB100",
			"Generation":  "S1",
			"IsRenderer":  false,
		},
	}
	cacheBytes, err := json.MarshalIndent(cachePayload, "", "  ")
	if err != nil {
		sonosMock.Close()
		roborockMock.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "sonos_cache.json"), cacheBytes, 0644); err != nil {
		sonosMock.Close()
		roborockMock.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}

	host, err := mcp.NewMCPHost(g, mcp.MCPHostOptions{
		Name:    "homectl-genkit-eval-host",
		Version: "1.0.0",
		MCPServers: []mcp.MCPServerConfig{
			{
				Name: "sonos",
				Config: mcp.MCPClientOptions{
					Name: "sonos",
					Stdio: &mcp.StdioConfig{
						Command: sonosBin,
						Env: []string{
							"XDG_CONFIG_HOME=" + xdgDir,
							"HOMECTL_SONOS_DISABLE_DISCOVERY=1",
						},
					},
				},
			},
			{
				Name: "roborock",
				Config: mcp.MCPClientOptions{
					Name: "roborock",
					Stdio: &mcp.StdioConfig{
						Command: roborockBin,
						Env: []string{
							"XDG_CONFIG_HOME=" + xdgDir,
							"HOMECTL_ROBOROCK_CONTROL_URL=" + roborockMock.Server.URL,
						},
					},
				},
			},
		},
	})
	if err != nil {
		sonosMock.Close()
		roborockMock.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("NewMCPHost: %w", err)
	}

	return &EvalEnv{
		RepoRoot: repoRoot,
		TempDir:  tmpDir,
		Sonos:    sonosMock,
		Roborock: roborockMock,
		Host:     host,
	}, nil
}

// Close disconnects MCP servers and cleans up mock servers and temp files.
func (e *EvalEnv) Close(ctx context.Context) {
	if e.Host != nil {
		_ = e.Host.Disconnect(ctx, "sonos")
		_ = e.Host.Disconnect(ctx, "roborock")
	}
	if e.Sonos != nil {
		e.Sonos.Close()
	}
	if e.Roborock != nil {
		e.Roborock.Close()
	}
	if e.TempDir != "" {
		_ = os.RemoveAll(e.TempDir)
	}
}

func filterEnv(env []string, dropKey string) []string {
	prefix := dropKey + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}
