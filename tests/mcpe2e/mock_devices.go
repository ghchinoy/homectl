// Package mcpe2e provides deterministic stdio subprocess end-to-end and contract
// tests for homectl's compiled MCP server binaries against local mock device servers.
package mcpe2e

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"

	"github.com/ghchinoy/homectl/modules/roborock"
)

// MockSonosSpeaker simulates a Sonos speaker's UPnP SOAP HTTP endpoints on loopback
// so the real compiled mcp-sonos binary can execute full SOAP/XML round-trips.
type MockSonosSpeaker struct {
	mu             sync.Mutex
	Server         *httptest.Server
	Volume         int
	TransportState string
	PlayMode       string
	Crossfade      bool
	EmptyQueue     bool
	EmptyFavorites bool
	TopologyXML    string
	RecordedSOAPs  []string
}

// NewMockSonosSpeaker starts a stateful local UPnP SOAP mock speaker.
func NewMockSonosSpeaker() *MockSonosSpeaker {
	m := &MockSonosSpeaker{
		Volume:         25,
		TransportState: "PLAYING",
		PlayMode:       "NORMAL",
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

// Addr returns the host:port address (e.g. "127.0.0.1:54321") usable directly with
// modules/sonos.NewClient because hostPort preserves explicit ports.
func (m *MockSonosSpeaker) Addr() string {
	return strings.TrimPrefix(m.Server.URL, "http://")
}

// Close shuts down the mock HTTP server.
func (m *MockSonosSpeaker) Close() {
	m.Server.Close()
}

// Actions returns a snapshot of recorded SOAPAction names.
func (m *MockSonosSpeaker) Actions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.RecordedSOAPs))
	copy(out, m.RecordedSOAPs)
	return out
}

func (m *MockSonosSpeaker) record(action string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.RecordedSOAPs = append(m.RecordedSOAPs, action)
}

func parseSOAPAction(r *http.Request) string {
	raw := strings.Trim(r.Header.Get("SOAPACTION"), `"`)
	if idx := strings.LastIndex(raw, "#"); idx != -1 {
		return raw[idx+1:]
	}
	return raw
}

func readBodyString(r *http.Request) string {
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	return string(b)
}

func extractXMLElement(body, tag string) string {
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

func (m *MockSonosSpeaker) handleRenderingControl(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	body := readBodyString(r)
	m.record("RenderingControl#" + action)

	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	switch action {
	case "GetVolume":
		m.mu.Lock()
		vol := m.Volume
		m.mu.Unlock()
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetVolumeResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"><CurrentVolume>%d</CurrentVolume></u:GetVolumeResponse></s:Body></s:Envelope>`, vol)
	case "SetVolume":
		if raw := extractXMLElement(body, "DesiredVolume"); raw != "" {
			if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				m.mu.Lock()
				m.Volume = v
				m.mu.Unlock()
			}
		}
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetVolumeResponse xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"/></s:Body></s:Envelope>`)
	default:
		http.Error(w, "unsupported RenderingControl action: "+action, http.StatusInternalServerError)
	}
}

func (m *MockSonosSpeaker) handleAVTransport(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	body := readBodyString(r)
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
		m.mu.Lock()
		pm := m.PlayMode
		m.mu.Unlock()
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetTransportSettingsResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><PlayMode>%s</PlayMode></u:GetTransportSettingsResponse></s:Body></s:Envelope>`, pm)
	case "GetCrossfadeMode":
		m.mu.Lock()
		cf := 0
		if m.Crossfade {
			cf = 1
		}
		m.mu.Unlock()
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetCrossfadeModeResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><CrossfadeMode>%d</CrossfadeMode></u:GetCrossfadeModeResponse></s:Body></s:Envelope>`, cf)
	case "Play":
		m.mu.Lock()
		m.TransportState = "PLAYING"
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:PlayResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "Pause":
		m.mu.Lock()
		m.TransportState = "PAUSED_PLAYBACK"
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:PauseResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "Stop":
		m.mu.Lock()
		m.TransportState = "STOPPED"
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:StopResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "RemoveAllTracksFromQueue":
		m.mu.Lock()
		m.EmptyQueue = true
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:RemoveAllTracksFromQueueResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "SetPlayMode":
		if pm := extractXMLElement(body, "NewPlayMode"); pm != "" {
			m.mu.Lock()
			m.PlayMode = pm
			m.mu.Unlock()
		}
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetPlayModeResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	case "SetCrossfadeMode":
		cf := strings.TrimSpace(extractXMLElement(body, "CrossfadeMode"))
		m.mu.Lock()
		m.Crossfade = cf == "1" || strings.EqualFold(cf, "true")
		m.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:SetCrossfadeModeResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`)
	default:
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"/></s:Body></s:Envelope>`, action)
	}
}

func (m *MockSonosSpeaker) handleContentDirectory(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	body := readBodyString(r)
	m.record("ContentDirectory#" + action)

	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	objID := extractXMLElement(body, "ObjectID")
	m.mu.Lock()
	emptyQ := m.EmptyQueue
	emptyF := m.EmptyFavorites
	m.mu.Unlock()

	if objID == "FV:2" && !emptyF {
		didl := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="FV:2/1"><dc:title>Morning Jazz</dc:title><r:type>instantPlay</r:type><r:description>Sonos Radio</r:description><res>x-sonosapi-stream:s12345</res></item></DIDL-Lite>`
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:BrowseResponse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><Result>%s</Result><NumberReturned>1</NumberReturned><TotalMatches>1</TotalMatches></u:BrowseResponse></s:Body></s:Envelope>`, escapeXML(didl))
		return
	}
	if objID == "Q:0" && !emptyQ {
		didl := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="Q:0/1"><dc:title>So What</dc:title><dc:creator>Miles Davis</dc:creator><upnp:album>Kind of Blue</upnp:album><res duration="0:09:22">x-sonos-http:track1.flac</res></item></DIDL-Lite>`
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:BrowseResponse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><Result>%s</Result><NumberReturned>1</NumberReturned><TotalMatches>1</TotalMatches></u:BrowseResponse></s:Body></s:Envelope>`, escapeXML(didl))
		return
	}

	emptyDIDL := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"></DIDL-Lite>`
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:BrowseResponse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><Result>%s</Result><NumberReturned>0</NumberReturned><TotalMatches>0</TotalMatches></u:BrowseResponse></s:Body></s:Envelope>`, escapeXML(emptyDIDL))
}

func (m *MockSonosSpeaker) handleZoneGroupTopology(w http.ResponseWriter, r *http.Request) {
	action := parseSOAPAction(r)
	m.record("ZoneGroupTopology#" + action)

	m.mu.Lock()
	topo := m.TopologyXML
	m.mu.Unlock()
	if topo == "" {
		topo = fmt.Sprintf(`<ZoneGroupState><ZoneGroups><ZoneGroup Coordinator="RINCON_ARC000000001" ID="RINCON_ARC000000001:1"><ZoneGroupMember UUID="RINCON_ARC000000001" Location="http://%s/xml/device_description.xml" ZoneName="Living Room"/></ZoneGroup></ZoneGroups></ZoneGroupState>`, m.Addr())
	}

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

// NewMockRoborockControl starts a local mock Roborock control API server.
func NewMockRoborockControl() *MockRoborockControl {
	m := &MockRoborockControl{}
	mux := http.NewServeMux()
	bat := 88

	mux.HandleFunc("/api/roborock/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"devices": []roborock.VacuumTelemetry{{
				DID:       "144001",
				DUID:      "duid-144",
				Name:      "Hallway Vacuum",
				Model:     "roborock.vacuum.a144",
				Connected: true,
				Battery:   &bat,
				StateName: "charging",
			}},
		})
	})
	mux.HandleFunc("/api/roborock/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     r.URL.Query().Get("id"),
			"status": json.RawMessage(`[{"battery":88,"state":8,"fan_power":102}]`),
		})
	})
	mux.HandleFunc("/api/roborock/rooms", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    r.URL.Query().Get("id"),
			"count": 2,
			"rooms": []map[string]any{
				{"segment_id": 16, "name": "Kitchen"},
				{"segment_id": 17, "name": "Living Room"},
			},
		})
	})
	mux.HandleFunc("/api/roborock/telemetry", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"events": []roborock.TelemetryEvent{{
				Kind:    "mqtt_dps",
				DID:     "144001",
				Summary: "121=8 122=88",
			}},
		})
	})
	mux.HandleFunc("/api/roborock/camera", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"cameras": []roborock.CameraInfo{{
				DID:             "144001",
				Model:           "roborock.vacuum.a144",
				BootstrapSource: roborock.CameraBootstrapCountryDomain,
				TURNMode:        roborock.TURNModeEmbedded,
				TURNRunning:     true,
			}},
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

// Close shuts down the mock Roborock control server.
func (m *MockRoborockControl) Close() {
	m.Server.Close()
}
