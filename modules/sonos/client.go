// Package sonos provides UPnP/SOAP control and GENA event handling for Sonos speakers.
package sonos

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ghchinoy/homectl/modules/core"
	"github.com/grandcat/zeroconf"
)

// DiscoveryProvider implements core.DiscoveryProvider for Sonos
type DiscoveryProvider struct{}

func (p *DiscoveryProvider) Name() string { return "sonos" }

func (p *DiscoveryProvider) Discover(ctx context.Context) ([]core.Device, error) {
	deadline, ok := ctx.Deadline()
	timeout := 5 * time.Second
	if ok {
		timeout = time.Until(deadline)
	}

	sonosDevices, err := Discover(timeout)
	if err != nil {
		return nil, err
	}

	var devices []core.Device
	for _, s := range sonosDevices {
		devices = append(devices, core.Device{
			ID:       s.RinconID,
			Name:     s.Name,
			IP:       s.IP,
			Provider: "sonos",
			Type:     "Speaker",
			Model:    fmt.Sprintf("%s (%s)", s.ModelName, s.ModelNumber),
		})
	}
	return devices, nil
}

// Generation indicates the Sonos software generation (S1 or S2).
const (
	GenerationS1 = "S1"
	GenerationS2 = "S2"
)

// Device represents a discovered Sonos device
type Device struct {
	Name        string `json:"Name"`
	IP          string `json:"IP"`
	RinconID    string `json:"RinconID"`
	ModelName   string `json:"ModelName"`
	ModelNumber string `json:"ModelNumber"`
	Generation  string `json:"Generation,omitempty"`
	IsRenderer  bool   `json:"IsRenderer"`
}

// DeviceDetails represents the metadata extracted from a Sonos UPnP device description.
type DeviceDetails struct {
	Name        string
	RinconID    string
	ModelName   string
	ModelNumber string
	Generation  string
	IsRenderer  bool
}

// S1/S2 hardware classification and non-renderer bridge detection heuristics are
// inspired by prior art from frankensonos (https://github.com/dickelstoneworth/frankensonos).

// IsS1OnlyModel reports whether the model number can only ever run S1 firmware.
func IsS1OnlyModel(modelNumber string) bool {
	switch strings.ToUpper(strings.TrimSpace(modelNumber)) {
	case "ZP80", "ZP90", "ZP100", "ZP120",
		"ZB100", "BR100",
		"CR100", "CR200",
		"WD100",
		"S5":
		return true
	default:
		return false
	}
}

// IsNonRendererModel reports whether the hardware is a bridge, controller, or dock
// without audio playback capability.
func IsNonRendererModel(modelNumber string) bool {
	switch strings.ToUpper(strings.TrimSpace(modelNumber)) {
	case "ZB100", "BR100", "CR100", "CR200", "WD100":
		return true
	default:
		return false
	}
}

// ClassifyGeneration determines whether a Sonos device is S1 or S2 based on swGen and model number.
func ClassifyGeneration(swGen string, modelNumber string) string {
	switch strings.TrimSpace(swGen) {
	case "1":
		return GenerationS1
	case "2":
		return GenerationS2
	}
	if IsS1OnlyModel(modelNumber) {
		return GenerationS1
	}
	return GenerationS2
}

// selectBestIP selects the most appropriate IP address from mDNS service addresses.
// It prioritizes IPv4 addresses and rejects link-local (fe80::) or loopback IPv6 addresses.
func selectBestIP(ipv4 []net.IP, ipv6 []net.IP) string {
	for _, ip := range ipv4 {
		if ip.To4() != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			return ip.String()
		}
	}
	for _, ip := range ipv6 {
		if ip != nil && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsLoopback() && !ip.IsUnspecified() {
			return ip.String()
		}
	}
	return ""
}

// Discover performs mDNS discovery to find Sonos devices.
func Discover(timeout time.Duration) ([]Device, error) {
	return DiscoverContext(context.TODO(), timeout)
}

// DiscoverContext performs mDNS discovery to find Sonos devices using the provided parent context.
func DiscoverContext(parent context.Context, timeout time.Duration) ([]Device, error) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, err
	}

	entries := make(chan *zeroconf.ServiceEntry)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	err = resolver.Browse(ctx, "_sonos._tcp", "local.", entries)
	if err != nil {
		return nil, err
	}

	var devices []Device
	foundIPs := make(map[string]bool)

	for entry := range entries {
		ip := selectBestIP(entry.AddrIPv4, entry.AddrIPv6)
		if ip == "" || foundIPs[ip] {
			continue
		}

		details, err := FetchDeviceDetails(ip)
		if err != nil {
			name := entry.Instance
			if atIdx := strings.Index(name, "@"); atIdx != -1 {
				name = name[atIdx+1:]
			}
			details = DeviceDetails{
				Name:       name,
				Generation: GenerationS2,
				IsRenderer: true,
			}
		}

		devices = append(devices, Device{
			IP:          ip,
			Name:        details.Name,
			RinconID:    details.RinconID,
			ModelName:   details.ModelName,
			ModelNumber: details.ModelNumber,
			Generation:  details.Generation,
			IsRenderer:  details.IsRenderer,
		})
		foundIPs[ip] = true
	}

	// Fallback: If mDNS found zero devices, query via UPnP SSDP M-SEARCH (e.g. for macOS or segmented LANs)
	if len(devices) == 0 {
		ssdpTimeout := timeout
		if ssdpTimeout > 2*time.Second {
			ssdpTimeout = 2 * time.Second
		}
		if ssdpIPs, err := DiscoverSSDP(ssdpTimeout); err == nil {
			for _, ip := range ssdpIPs {
				if foundIPs[ip] {
					continue
				}
				details, err := FetchDeviceDetails(ip)
				if err != nil {
					details = DeviceDetails{
						Name:       fmt.Sprintf("Sonos %s", ip),
						Generation: GenerationS2,
						IsRenderer: true,
					}
				}
				devices = append(devices, Device{
					IP:          ip,
					Name:        details.Name,
					RinconID:    details.RinconID,
					ModelName:   details.ModelName,
					ModelNumber: details.ModelNumber,
					Generation:  details.Generation,
					IsRenderer:  details.IsRenderer,
				})
				foundIPs[ip] = true
			}
		}
	}

	sort.Slice(devices, func(i, j int) bool {
		return devices[i].Name < devices[j].Name
	})

	return devices, nil
}

// parseSSDPLocation extracts the host or IP address from an SSDP response LOCATION header.
func parseSSDPLocation(resp string) string {
	lines := strings.Split(resp, "\r\n")
	for _, line := range lines {
		if idx := strings.Index(line, ":"); idx != -1 {
			header := strings.TrimSpace(line[:idx])
			if strings.EqualFold(header, "LOCATION") {
				val := strings.TrimSpace(line[idx+1:])
				val = strings.TrimPrefix(val, "http://")
				val = strings.TrimPrefix(val, "https://")
				if colonIdx := strings.Index(val, ":"); colonIdx != -1 {
					return val[:colonIdx]
				}
				if slashIdx := strings.Index(val, "/"); slashIdx != -1 {
					return val[:slashIdx]
				}
				return val
			}
		}
	}
	return ""
}

// DiscoverSSDP searches for Sonos devices using UPnP SSDP M-SEARCH (multicast UDP on 239.255.255.250:1900).
func DiscoverSSDP(timeout time.Duration) ([]string, error) {
	ssdpAddr, err := net.ResolveUDPAddr("udp4", "239.255.255.250:1900")
	if err != nil {
		return nil, err
	}

	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	msg := "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\n" +
		"ST: urn:schemas-upnp-org:device:ZonePlayer:1\r\n" +
		"\r\n"

	if _, err := conn.WriteTo([]byte(msg), ssdpAddr); err != nil {
		return nil, err
	}

	_ = conn.SetReadDeadline(time.Now().Add(timeout))

	var ips []string
	seen := make(map[string]bool)
	buf := make([]byte, 4096)

	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			break // timeout or closed
		}

		raw := string(buf[:n])
		ip := parseSSDPLocation(raw)
		if ip == "" {
			if udp, ok := addr.(*net.UDPAddr); ok && udp.IP.To4() != nil {
				ip = udp.IP.String()
			}
		}

		if ip != "" && !seen[ip] {
			parsed := net.ParseIP(ip)
			if parsed != nil && !parsed.IsLoopback() && !parsed.IsUnspecified() {
				seen[ip] = true
				ips = append(ips, ip)
			}
		}
	}

	return ips, nil
}

func cacheFile() string {
	return defaultStorage.Path("sonos_cache.json")
}

// NormalizeDevice backfills Generation and IsRenderer on legacy (pre-48551fc)
// cached Device records where Generation was omitted and IsRenderer unmarshaled
// as false, while preserving explicit non-renderer flags on modern records.
func NormalizeDevice(d Device) Device {
	lowerModelName := strings.ToLower(strings.TrimSpace(d.ModelName))
	knownNonRenderer := IsNonRendererModel(d.ModelNumber) ||
		strings.Contains(lowerModelName, "bridge") ||
		strings.Contains(lowerModelName, "boost")
	if d.Generation == "" {
		d.IsRenderer = !knownNonRenderer
		d.Generation = ClassifyGeneration("", d.ModelNumber)
		return d
	}
	if knownNonRenderer {
		d.IsRenderer = false
	}
	return d
}

// NormalizeDevices returns a normalized copy of a Device slice.
func NormalizeDevices(devices []Device) []Device {
	if len(devices) == 0 {
		return devices
	}
	out := make([]Device, len(devices))
	for i, d := range devices {
		out[i] = NormalizeDevice(d)
	}
	return out
}

// SaveCache merges newly discovered devices with existing ones and persists them.
func SaveCache(newDevices []Device) error {
	existing, _ := LoadCache()
	merged := make(map[string]Device)
	for _, d := range existing {
		if d.RinconID != "" {
			merged[d.RinconID] = NormalizeDevice(d)
		}
	}
	for _, d := range newDevices {
		if d.RinconID != "" {
			merged[d.RinconID] = NormalizeDevice(d)
		}
	}
	var result []Device
	for _, d := range merged {
		result = append(result, d)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	return defaultStorage.WriteFile("sonos_cache.json", data, 0644)
}

// LoadCache retrieves previously discovered devices from local storage and normalizes legacy entries.
func LoadCache() ([]Device, error) {
	data, err := defaultStorage.ReadFile("sonos_cache.json")
	if err != nil {
		return nil, err
	}
	var devices []Device
	if err := json.Unmarshal(data, &devices); err != nil {
		return nil, err
	}
	return NormalizeDevices(devices), nil
}

func hostPort(addr string, defaultPort int) string {
	if strings.Contains(addr, ":") {
		return addr
	}
	return fmt.Sprintf("%s:%d", addr, defaultPort)
}

// ParseDeviceDescription parses raw device_description.xml payload into a DeviceDetails record.
func ParseDeviceDescription(data []byte) (DeviceDetails, error) {
	var desc struct {
		RoomName    string `xml:"device>roomName"`
		DisplayName string `xml:"device>displayName"`
		UDN         string `xml:"device>UDN"`
		ModelName   string `xml:"device>modelName"`
		ModelNumber string `xml:"device>modelNumber"`
		SWGen       string `xml:"device>swGen"`
		Services    []struct {
			ServiceType string `xml:"serviceType"`
		} `xml:"device>serviceList>service"`
		SubDevices []struct {
			DeviceType string `xml:"deviceType"`
			Services   []struct {
				ServiceType string `xml:"serviceType"`
			} `xml:"serviceList>service"`
		} `xml:"device>deviceList>device"`
	}
	if err := xml.Unmarshal(data, &desc); err != nil {
		return DeviceDetails{}, fmt.Errorf("parsing device description XML: %w", err)
	}

	rincon := desc.UDN
	if strings.HasPrefix(rincon, "uuid:") {
		rincon = rincon[5:]
	}

	name := desc.RoomName
	if name == "" {
		name = desc.DisplayName
	}

	isRenderer := !IsNonRendererModel(desc.ModelNumber)
	if len(desc.Services) > 0 || len(desc.SubDevices) > 0 {
		isRenderer = false
		for _, s := range desc.Services {
			if strings.Contains(s.ServiceType, "AVTransport") {
				isRenderer = true
				break
			}
		}
		if !isRenderer {
			for _, sub := range desc.SubDevices {
				if strings.Contains(sub.DeviceType, "MediaRenderer") {
					isRenderer = true
					break
				}
				for _, s := range sub.Services {
					if strings.Contains(s.ServiceType, "AVTransport") {
						isRenderer = true
						break
					}
				}
				if isRenderer {
					break
				}
			}
		}
	}

	if IsNonRendererModel(desc.ModelNumber) {
		isRenderer = false
	}

	generation := ClassifyGeneration(desc.SWGen, desc.ModelNumber)

	return DeviceDetails{
		Name:        name,
		RinconID:    rincon,
		ModelName:   desc.ModelName,
		ModelNumber: desc.ModelNumber,
		Generation:  generation,
		IsRenderer:  isRenderer,
	}, nil
}

const (
	defaultUserAgent     = "homectl/1.0"
	maxSOAPResponseBytes = 4 << 20 // 4 MiB cap on UPnP XML/SOAP responses
)

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeded maximum size of %d bytes", limit)
	}
	return data, nil
}

// FetchDeviceDetails fetches device metadata, Rincon ID, generation (S1/S2), and renderer status from the Sonos XML description.
func FetchDeviceDetails(ip string) (DeviceDetails, error) {
	url := fmt.Sprintf("http://%s/xml/device_description.xml", hostPort(ip, 1400))
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return DeviceDetails{}, fmt.Errorf("creating device description request for %s: %w", ip, err)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return DeviceDetails{}, fmt.Errorf("fetching device description from %s: %w", ip, err)
	}
	defer resp.Body.Close()

	data, err := readBounded(resp.Body, maxSOAPResponseBytes)
	if err != nil {
		return DeviceDetails{}, fmt.Errorf("reading device description from %s: %w", ip, err)
	}

	return ParseDeviceDescription(data)
}

// GetDeviceName fetches the device name, Rincon ID, model name and model number from the Sonos XML description.
// Deprecated: Prefer FetchDeviceDetails to retrieve complete device metadata including generation and renderer status.
func GetDeviceName(ip string) (string, string, string, string, error) {
	details, err := FetchDeviceDetails(ip)
	if err != nil {
		return "", "", "", "", err
	}
	return details.Name, details.RinconID, details.ModelName, details.ModelNumber, nil
}

// Client represents a Sonos UPnP client
type Client struct {
	ip         string
	httpClient *http.Client
	logger     core.Logger
	storage    core.Storage
}

// Option configures a Sonos Client.
type Option func(*Client)

// WithLogger sets the logger for the Client.
func WithLogger(l core.Logger) Option {
	return func(c *Client) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithHTTPClient sets a custom HTTP client (e.g. for mock tests).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithStorage sets the storage provider for the Client.
func WithStorage(s core.Storage) Option {
	return func(c *Client) {
		if s != nil {
			c.storage = s
		}
	}
}

func (c *Client) log() core.Logger {
	if c != nil && c.logger != nil {
		return c.logger
	}
	return defaultLogger
}

func (c *Client) store() core.Storage {
	if c != nil && c.storage != nil {
		return c.storage
	}
	return defaultStorage
}

// NewClient creates a new Sonos client for a specific IP with optional configuration
func NewClient(ip string, opts ...Option) *Client {
	c := &Client{
		ip: ip,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		logger:  defaultLogger,
		storage: defaultStorage,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// SOAPAction executes a SOAP command on the Sonos device
func (c *Client) SOAPAction(controlURL, serviceType, action string, args map[string]string) (io.ReadCloser, error) {
	url := fmt.Sprintf("http://%s%s", hostPort(c.ip, 1400), controlURL)

	body := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <u:%s xmlns:u="%s">
`, action, serviceType)

	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		var escapedValue bytes.Buffer
		xml.EscapeText(&escapedValue, []byte(args[k]))
		body += fmt.Sprintf("      <%s>%s</%s>\n", k, escapedValue.String(), k)
	}

	body += fmt.Sprintf(`    </u:%s>
  </s:Body>
</s:Envelope>`, action)

	req, err := http.NewRequest("POST", url, bytes.NewBufferString(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("User-Agent", defaultUserAgent)
	// The SOAPAction header must be quoted according to UPnP spec
	req.Header.Set("SOAPAction", fmt.Sprintf("\"%s#%s\"", serviceType, action))

	c.log().Printf("SOAP OUT: %s#%s to %s\n", serviceType, action, url)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	defer resp.Body.Close()
	b, err := readBounded(resp.Body, maxSOAPResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("reading SOAP response: %w", err)
	}
	c.log().Printf("SOAP RESP (%d):\n%s\n", resp.StatusCode, string(b))

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SOAP error (%d): %s", resp.StatusCode, string(b))
	}

	return io.NopCloser(bytes.NewBuffer(b)), nil
}

// GetCoordinatorIP returns the IP address of the coordinator for the group this speaker belongs to
func (c *Client) GetCoordinatorIP() (string, error) {
	state, err := c.GetZoneGroupState()
	if err != nil {
		return c.ip, err
	}

	var myRincon string
	_, rincon, _, _, err := GetDeviceName(c.ip)
	if err == nil {
		myRincon = rincon
	}

	for _, g := range state.Groups {
		isMember := false
		for _, m := range g.Members {
			if m.UUID == myRincon || strings.Contains(m.Location, c.ip) {
				isMember = true
				break
			}
		}
		if isMember {
			for _, m := range g.Members {
				if m.UUID == g.Coordinator {
					if u, err := url.Parse(m.Location); err == nil && u.Hostname() != "" {
						if u.Port() != "" && u.Port() != "1400" {
							return u.Host, nil
						}
						return u.Hostname(), nil
					}
					loc := strings.TrimPrefix(m.Location, "http://")
					if idx := strings.Index(loc, ":"); idx != -1 {
						return loc[:idx], nil
					}
					return loc, nil
				}
			}
		}
	}
	return c.ip, nil
}

// SetVolume sets the volume (0-100)
func (c *Client) SetVolume(volume int) error {
	body, err := c.SOAPAction(
		"/MediaRenderer/RenderingControl/Control",
		"urn:schemas-upnp-org:service:RenderingControl:1",
		"SetVolume",
		map[string]string{
			"InstanceID":    "0",
			"Channel":       "Master",
			"DesiredVolume": fmt.Sprintf("%d", volume),
		})
	if err != nil {
		return err
	}
	body.Close()
	return nil
}

// GetVolume retrieves the current volume
func (c *Client) GetVolume() (int, error) {
	body, err := c.SOAPAction(
		"/MediaRenderer/RenderingControl/Control",
		"urn:schemas-upnp-org:service:RenderingControl:1",
		"GetVolume",
		map[string]string{
			"InstanceID": "0",
			"Channel":    "Master",
		})
	if err != nil {
		return 0, err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return 0, fmt.Errorf("reading volume response: %w", err)
	}
	var resp struct {
		CurrentVolume int `xml:"Body>GetVolumeResponse>CurrentVolume"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return 0, fmt.Errorf("unmarshaling volume response: %w", err)
	}
	return resp.CurrentVolume, nil
}

func (c *Client) GetQueueCount() (int, error) {
	body, err := c.SOAPAction(
		"/MediaServer/ContentDirectory/Control",
		"urn:schemas-upnp-org:service:ContentDirectory:1",
		"Browse",
		map[string]string{
			"ObjectID":       "Q:0",
			"BrowseFlag":     "BrowseDirectChildren",
			"Filter":         "*",
			"StartingIndex":  "0",
			"RequestedCount": "1",
			"SortCriteria":   "",
		})
	if err != nil {
		return 0, err
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		return 0, fmt.Errorf("reading queue count response: %w", err)
	}
	var resp struct {
		TotalMatches int `xml:"Body>BrowseResponse>TotalMatches"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return 0, fmt.Errorf("unmarshaling queue count response: %w", err)
	}
	return resp.TotalMatches, nil
}

// Play starts playback, routing to coordinator and handling fallbacks
func (c *Client) Play() error {
	coordIP, _ := c.GetCoordinatorIP()
	client := c
	if coordIP != c.ip {
		client = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	// 1. Try playing what's already there
	body, err := client.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Play",
		map[string]string{
			"InstanceID": "0",
			"Speed":      "1",
		})

	// 2. If it fails with 701 (Transition Not Available), try to load the queue
	if err != nil && strings.Contains(err.Error(), "701") {
		c.log().Println("Play failed with 701, attempting queue restoration fallback...")
		_, rincon, _, _, nameErr := GetDeviceName(client.ip)
		if nameErr == nil {
			count, _ := client.GetQueueCount()
			fallbackURI := "x-sonosapi-radio:sonos:158288?sid=303&flags=0&sn=1"
			if count > 0 {
				fallbackURI = fmt.Sprintf("x-rincon-queue:%s#0", rincon)
			}
			client.SetAVTransportURI(fallbackURI, "")
			time.Sleep(500 * time.Millisecond)
			// Retry Play
			body, err = client.SOAPAction(
				"/MediaRenderer/AVTransport/Control",
				"urn:schemas-upnp-org:service:AVTransport:1",
				"Play",
				map[string]string{
					"InstanceID": "0",
					"Speed":      "1",
				})
		}
	}

	if err != nil {
		return err
	}
	body.Close()
	return nil
}

// Pause pauses playback
func (c *Client) Pause() error {
	coordIP, _ := c.GetCoordinatorIP()
	client := c
	if coordIP != c.ip {
		client = NewClient(coordIP)
	}
	body, err := client.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Pause",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return err
	}
	body.Close()
	return nil
}

// Stop stops playback
func (c *Client) Stop() error {
	coordIP, _ := c.GetCoordinatorIP()
	client := c
	if coordIP != c.ip {
		client = NewClient(coordIP)
	}
	body, err := client.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Stop",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return err
	}
	body.Close()
	return nil
}

// Next skips to the next track, ignoring 711 (end of queue)
func (c *Client) Next() error {
	coordIP, _ := c.GetCoordinatorIP()
	client := c
	if coordIP != c.ip {
		client = NewClient(coordIP)
	}
	body, err := client.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Next",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		if strings.Contains(err.Error(), "711") {
			return nil
		}
		return err
	}
	body.Close()
	return nil
}

// Previous skips to the previous track, ignoring 711 (start of queue)
func (c *Client) Previous() error {
	coordIP, _ := c.GetCoordinatorIP()
	client := c
	if coordIP != c.ip {
		client = NewClient(coordIP)
	}
	body, err := client.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Previous",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		if strings.Contains(err.Error(), "711") {
			return nil
		}
		return err
	}
	body.Close()
	return nil
}

// SeekTrack seeks to a specific 1-based track number in the active playback queue.
func (c *Client) SeekTrack(track int) error {
	if track < 1 {
		return fmt.Errorf("invalid track number %d: track must be >= 1", track)
	}

	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Seek",
		map[string]string{
			"InstanceID": "0",
			"Unit":       "TRACK_NR",
			"Target":     strconv.Itoa(track),
		})
	if err != nil {
		if strings.Contains(err.Error(), "711") || strings.Contains(err.Error(), "701") {
			return nil
		}
		return fmt.Errorf("seek track: %w", err)
	}
	body.Close()
	return nil
}

// SeekTime seeks to a specific relative time offset within the currently playing track.
// target should be in [H:]MM:SS format (e.g. "0:02:30" or "1:15").
func (c *Client) SeekTime(target string) error {
	normTime, err := normalizeSeekTime(target)
	if err != nil {
		return err
	}

	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"Seek",
		map[string]string{
			"InstanceID": "0",
			"Unit":       "REL_TIME",
			"Target":     normTime,
		})
	if err != nil {
		return fmt.Errorf("seek time: %w", err)
	}
	body.Close()
	return nil
}

// normalizeSeekTime validates and formats seek time strings into H:MM:SS.
func normalizeSeekTime(target string) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", fmt.Errorf("seek time cannot be empty")
	}

	parts := strings.Split(trimmed, ":")
	switch len(parts) {
	case 2:
		mm, err := strconv.Atoi(parts[0])
		if err != nil || mm < 0 {
			return "", fmt.Errorf("invalid minutes %q in seek time %q", parts[0], target)
		}
		ss, err := strconv.Atoi(parts[1])
		if err != nil || ss < 0 || ss >= 60 {
			return "", fmt.Errorf("invalid seconds %q in seek time %q (must be 0-59)", parts[1], target)
		}
		return fmt.Sprintf("0:%02d:%02d", mm, ss), nil

	case 3:
		hh, err := strconv.Atoi(parts[0])
		if err != nil || hh < 0 {
			return "", fmt.Errorf("invalid hours %q in seek time %q", parts[0], target)
		}
		mm, err := strconv.Atoi(parts[1])
		if err != nil || mm < 0 || mm >= 60 {
			return "", fmt.Errorf("invalid minutes %q in seek time %q (must be 0-59)", parts[1], target)
		}
		ss, err := strconv.Atoi(parts[2])
		if err != nil || ss < 0 || ss >= 60 {
			return "", fmt.Errorf("invalid seconds %q in seek time %q (must be 0-59)", parts[2], target)
		}
		return fmt.Sprintf("%d:%02d:%02d", hh, mm, ss), nil

	default:
		return "", fmt.Errorf("invalid seek time format %q: expected MM:SS or H:MM:SS", target)
	}
}

// SetAVTransportURI sets the current media URI (e.g. for the queue)
func (c *Client) SetAVTransportURI(uri, metadata string) error {
	body, err := c.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"SetAVTransportURI",
		map[string]string{
			"InstanceID":         "0",
			"CurrentURI":         uri,
			"CurrentURIMetaData": metadata,
		})
	if err != nil {
		return err
	}
	body.Close()
	return nil
}

// Join connects this speaker to another speaker's group via the coordinator's Rincon ID.
func (c *Client) Join(coordinatorRincon string) error {
	coordinatorRincon = strings.TrimPrefix(coordinatorRincon, "uuid:")
	if !strings.HasPrefix(coordinatorRincon, "RINCON_") {
		coordinatorRincon = "RINCON_" + coordinatorRincon
	}
	return c.SetAVTransportURI("x-rincon:"+coordinatorRincon, "")
}

// LeaveGroup ungroups this speaker, making it an independent group coordinator.
func (c *Client) LeaveGroup() error {
	body, err := c.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"BecomeCoordinatorOfStandaloneGroup",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return fmt.Errorf("leave group: %w", err)
	}
	body.Close()
	return nil
}

// Subscribe registers a callback URL for GENA events from a specific service
func (c *Client) Subscribe(serviceURL, callbackURL string, timeout int) (string, error) {
	url := fmt.Sprintf("http://%s%s", hostPort(c.ip, 1400), serviceURL)
	req, _ := http.NewRequest("SUBSCRIBE", url, nil)
	req.Header.Set("CALLBACK", fmt.Sprintf("<%s>", callbackURL))
	req.Header.Set("NT", "upnp:event")
	req.Header.Set("TIMEOUT", fmt.Sprintf("Second-%d", timeout))

	c.log().Printf("SUBSCRIBE: %s to %s (Callback: %s)\n", serviceURL, url, callbackURL)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	c.log().Printf("SUBSCRIBE RESP (%d) from %s\n", resp.StatusCode, c.ip)

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("subscribe error: %d", resp.StatusCode)
	}
	return resp.Header.Get("SID"), nil
}

type TransportInfo struct {
	CurrentTransportState  string
	CurrentTransportStatus string
	CurrentSpeed           string
}

func (c *Client) GetTransportInfo() (TransportInfo, error) {
	body, err := c.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"GetTransportInfo",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return TransportInfo{}, err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return TransportInfo{}, fmt.Errorf("reading transport info response: %w", err)
	}
	var resp struct {
		CurrentTransportState  string `xml:"Body>GetTransportInfoResponse>CurrentTransportState"`
		CurrentTransportStatus string `xml:"Body>GetTransportInfoResponse>CurrentTransportStatus"`
		CurrentSpeed           string `xml:"Body>GetTransportInfoResponse>CurrentSpeed"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return TransportInfo{}, fmt.Errorf("unmarshaling transport info response: %w", err)
	}
	return TransportInfo{
		CurrentTransportState:  resp.CurrentTransportState,
		CurrentTransportStatus: resp.CurrentTransportStatus,
		CurrentSpeed:           resp.CurrentSpeed,
	}, nil
}

type PositionInfo struct {
	Track         int
	TrackDuration string
	TrackMetaData string
	TrackURI      string
	RelTime       string
}

type TrackMetadata struct {
	Title         string `xml:"title"`
	Artist        string `xml:"creator"`
	Album         string `xml:"album"`
	StreamContent string `xml:"streamContent"`
	AudioFormat   string `xml:"res"`
	AlbumArtURI   string `xml:"albumArtURI"`
}

type MediaInfo struct {
	NrTracks        int
	CurrentURI      string
	NextURIMetaData string
}

func (c *Client) GetMediaInfo() (MediaInfo, error) {
	body, err := c.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"GetMediaInfo",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return MediaInfo{}, err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return MediaInfo{}, fmt.Errorf("reading media info response: %w", err)
	}
	var resp struct {
		NrTracks        int    `xml:"Body>GetMediaInfoResponse>NrTracks"`
		CurrentURI      string `xml:"Body>GetMediaInfoResponse>CurrentURI"`
		NextURIMetaData string `xml:"Body>GetMediaInfoResponse>NextURIMetaData"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return MediaInfo{}, fmt.Errorf("unmarshaling media info response: %w", err)
	}
	return MediaInfo{
		NrTracks:        resp.NrTracks,
		CurrentURI:      resp.CurrentURI,
		NextURIMetaData: resp.NextURIMetaData,
	}, nil
}

func (c *Client) GetPositionInfo() (PositionInfo, error) {
	body, err := c.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"GetPositionInfo",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return PositionInfo{}, err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return PositionInfo{}, fmt.Errorf("reading position info response: %w", err)
	}
	var resp struct {
		Track         int    `xml:"Body>GetPositionInfoResponse>Track"`
		TrackDuration string `xml:"Body>GetPositionInfoResponse>TrackDuration"`
		TrackMetaData string `xml:"Body>GetPositionInfoResponse>TrackMetaData"`
		TrackURI      string `xml:"Body>GetPositionInfoResponse>TrackURI"`
		RelTime       string `xml:"Body>GetPositionInfoResponse>RelTime"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return PositionInfo{}, fmt.Errorf("unmarshaling position info response: %w", err)
	}
	return PositionInfo{
		Track:         resp.Track,
		TrackDuration: resp.TrackDuration,
		TrackMetaData: resp.TrackMetaData,
		TrackURI:      resp.TrackURI,
		RelTime:       resp.RelTime,
	}, nil
}

// PlayMode represents the Sonos playback mode combining shuffle and repeat states.
type PlayMode string

const (
	PlayModeNormal           PlayMode = "NORMAL"
	PlayModeRepeatAll        PlayMode = "REPEAT_ALL"
	PlayModeRepeatOne        PlayMode = "REPEAT_ONE"
	PlayModeShuffleNoRepeat  PlayMode = "SHUFFLE_NOREPEAT"
	PlayModeShuffle          PlayMode = "SHUFFLE" // Shuffle + Repeat All
	PlayModeShuffleRepeatOne PlayMode = "SHUFFLE_REPEAT_ONE"
)

// PlayModeSettings represents decomposed shuffle and repeat states.
type PlayModeSettings struct {
	Mode       PlayMode `json:"mode"`
	Shuffle    bool     `json:"shuffle"`
	RepeatMode string   `json:"repeat_mode"` // "off", "all", "one"
}

// ParsePlayMode parses a raw UPnP PlayMode string into structured PlayModeSettings.
func ParsePlayMode(mode string) PlayModeSettings {
	switch PlayMode(strings.ToUpper(strings.TrimSpace(mode))) {
	case PlayModeShuffle:
		return PlayModeSettings{Mode: PlayModeShuffle, Shuffle: true, RepeatMode: "all"}
	case PlayModeShuffleRepeatOne:
		return PlayModeSettings{Mode: PlayModeShuffleRepeatOne, Shuffle: true, RepeatMode: "one"}
	case PlayModeShuffleNoRepeat:
		return PlayModeSettings{Mode: PlayModeShuffleNoRepeat, Shuffle: true, RepeatMode: "off"}
	case PlayModeRepeatAll:
		return PlayModeSettings{Mode: PlayModeRepeatAll, Shuffle: false, RepeatMode: "all"}
	case PlayModeRepeatOne:
		return PlayModeSettings{Mode: PlayModeRepeatOne, Shuffle: false, RepeatMode: "one"}
	case PlayModeNormal:
		fallthrough
	default:
		return PlayModeSettings{Mode: PlayModeNormal, Shuffle: false, RepeatMode: "off"}
	}
}

// BuildPlayMode constructs the UPnP PlayMode string from shuffle and repeat settings.
func BuildPlayMode(shuffle bool, repeatMode string) PlayMode {
	switch strings.ToLower(strings.TrimSpace(repeatMode)) {
	case "one", "single":
		if shuffle {
			return PlayModeShuffleRepeatOne
		}
		return PlayModeRepeatOne
	case "all", "queue":
		if shuffle {
			return PlayModeShuffle
		}
		return PlayModeRepeatAll
	default: // "off", "none", or empty
		if shuffle {
			return PlayModeShuffleNoRepeat
		}
		return PlayModeNormal
	}
}

func isStreamOrRadioURI(uri string) bool {
	u := strings.ToLower(uri)
	return strings.HasPrefix(u, "x-sonosapi-stream:") ||
		strings.HasPrefix(u, "x-sonosapi-radio:") ||
		strings.HasPrefix(u, "tunein:") ||
		strings.HasPrefix(u, "x-rincon-mp3radio:") ||
		strings.HasPrefix(u, "hls-radio:") ||
		strings.HasPrefix(u, "aac:")
}

// GetPlayMode retrieves the current playback mode (shuffle and repeat states) from the group coordinator.
func (c *Client) GetPlayMode() (PlayModeSettings, error) {
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"GetTransportSettings",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return PlayModeSettings{}, fmt.Errorf("get transport settings: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return PlayModeSettings{}, fmt.Errorf("reading transport settings: %w", err)
	}
	var resp struct {
		PlayMode string `xml:"Body>GetTransportSettingsResponse>PlayMode"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return PlayModeSettings{}, fmt.Errorf("unmarshal transport settings: %w", err)
	}

	return ParsePlayMode(resp.PlayMode), nil
}

// SetPlayMode sets the raw UPnP PlayMode on the group coordinator.
func (c *Client) SetPlayMode(mode PlayMode) error {
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	media, err := targetClient.GetMediaInfo()
	if err == nil && isStreamOrRadioURI(media.CurrentURI) {
		return fmt.Errorf("playback mode (shuffle/repeat) cannot be set on live streams or radio: %s", media.CurrentURI)
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"SetPlayMode",
		map[string]string{
			"InstanceID":  "0",
			"NewPlayMode": string(mode),
		})
	if err != nil {
		return fmt.Errorf("set play mode: %w", err)
	}
	body.Close()
	return nil
}

// SetShuffle enables or disables shuffle on the group coordinator while preserving the current repeat mode.
func (c *Client) SetShuffle(enabled bool) error {
	current, err := c.GetPlayMode()
	if err != nil {
		return err
	}
	newMode := BuildPlayMode(enabled, current.RepeatMode)
	return c.SetPlayMode(newMode)
}

// SetRepeat sets the repeat mode ("off", "all", "one") on the group coordinator while preserving the current shuffle state.
func (c *Client) SetRepeat(repeatMode string) error {
	current, err := c.GetPlayMode()
	if err != nil {
		return err
	}
	newMode := BuildPlayMode(current.Shuffle, repeatMode)
	return c.SetPlayMode(newMode)
}

// GetCrossfadeMode retrieves whether crossfade is enabled from the group coordinator.
func (c *Client) GetCrossfadeMode() (bool, error) {
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"GetCrossfadeMode",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return false, fmt.Errorf("get crossfade mode: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return false, fmt.Errorf("reading crossfade mode: %w", err)
	}
	var resp struct {
		CrossfadeMode string `xml:"Body>GetCrossfadeModeResponse>CrossfadeMode"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return false, fmt.Errorf("unmarshal crossfade mode: %w", err)
	}

	return resp.CrossfadeMode == "1" || strings.EqualFold(resp.CrossfadeMode, "true"), nil
}

// SetCrossfadeMode enables or disables crossfade on the group coordinator.
func (c *Client) SetCrossfadeMode(enabled bool) error {
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	val := "0"
	if enabled {
		val = "1"
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"SetCrossfadeMode",
		map[string]string{
			"InstanceID":    "0",
			"CrossfadeMode": val,
		})
	if err != nil {
		return fmt.Errorf("set crossfade mode: %w", err)
	}
	body.Close()
	return nil
}

func (c *Client) GetZoneGroupAttributes() (string, error) {
	body, err := c.SOAPAction(
		"/ZoneGroupTopology/Control",
		"urn:schemas-upnp-org:service:ZoneGroupTopology:1",
		"GetZoneGroupAttributes",
		nil)
	if err != nil {
		return "", err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return "", fmt.Errorf("reading zone group attributes: %w", err)
	}
	var resp struct {
		CurrentZoneGroupName string `xml:"Body>GetZoneGroupAttributesResponse>CurrentZoneGroupName"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return "", fmt.Errorf("unmarshaling zone group attributes: %w", err)
	}
	return resp.CurrentZoneGroupName, nil
}

func (c *Client) GetZoneGroupState() (ZoneGroupState, error) {
	body, err := c.SOAPAction(
		"/ZoneGroupTopology/Control",
		"urn:schemas-upnp-org:service:ZoneGroupTopology:1",
		"GetZoneGroupState",
		nil)
	if err != nil {
		return ZoneGroupState{}, err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return ZoneGroupState{}, fmt.Errorf("reading zone group state: %w", err)
	}
	var resp struct {
		XML string `xml:"Body>GetZoneGroupStateResponse>ZoneGroupState"`
	}
	if err := xml.Unmarshal(data, &resp); err != nil {
		return ZoneGroupState{}, fmt.Errorf("unmarshaling zone group state wrapper: %w", err)
	}
	var state ZoneGroupState
	if err := xml.Unmarshal([]byte(resp.XML), &state); err != nil {
		return ZoneGroupState{}, fmt.Errorf("unmarshaling zone group state XML: %w", err)
	}
	return state, nil
}

type ZoneGroup struct {
	ID          string            `xml:"ID,attr"`
	Coordinator string            `xml:"Coordinator,attr"`
	Members     []ZoneGroupMember `xml:"ZoneGroupMember"`
}

type ZoneGroupMember struct {
	UUID             string `xml:"UUID,attr"`
	Location         string `xml:"Location,attr"`
	RoomName         string `xml:"ZoneName,attr"`
	Invisible        bool   `xml:"Invisible,attr"`
	IsZoneStandAlone bool   `xml:"IsZoneStandAlone,attr"`
	SWGen            string `xml:"SWGen,attr"`
}

type ZoneGroupState struct {
	Groups []ZoneGroup `xml:"ZoneGroups>ZoneGroup"`
}

// ParseTrackMetadata extracts track details from DIDL-Lite or Sonos XML metadata.
func ParseTrackMetadata(xmlStr string) (TrackMetadata, error) {
	if xmlStr == "" || xmlStr == "NOT_IMPLEMENTED" {
		return TrackMetadata{}, nil
	}
	var meta TrackMetadata
	findTag := func(s, tag string) string {
		start := strings.Index(s, "<"+tag+">")
		if start == -1 {
			start = strings.Index(s, ":"+tag+">")
			if start == -1 {
				return ""
			}
		}
		start += len(tag) + 2
		end := strings.Index(s[start:], "</")
		if end == -1 {
			return ""
		}
		return html.UnescapeString(s[start : start+end])
	}
	meta.Title = findTag(xmlStr, "title")
	meta.Artist = findTag(xmlStr, "creator")
	meta.Album = findTag(xmlStr, "album")
	meta.StreamContent = findTag(xmlStr, "streamContent")
	meta.AlbumArtURI = findTag(xmlStr, "albumArtURI")
	resIdx := strings.Index(xmlStr, "<res")
	if resIdx != -1 {
		protoIdx := strings.Index(xmlStr[resIdx:], "protocolInfo=")
		if protoIdx != -1 {
			protoIdx += resIdx + 14
			endProto := strings.Index(xmlStr[protoIdx:], "\"")
			if endProto != -1 {
				meta.AudioFormat = xmlStr[protoIdx : protoIdx+endProto]
			}
		}
	}
	return meta, nil
}

// ParseTrackMetadata delegates to the package-level ParseTrackMetadata function.
func (c *Client) ParseTrackMetadata(xmlStr string) (TrackMetadata, error) {
	return ParseTrackMetadata(xmlStr)
}

// Favorite represents a pinned Sonos favorite item (playlist, album, radio station, etc.).
type Favorite struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Type        string `json:"type"`
	ResourceURI string `json:"resource_uri"`
	Metadata    string `json:"metadata,omitempty"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
	Description string `json:"description,omitempty"`
}

// BrowseFavorites lists all pinned Sonos Favorites from the speaker's ContentDirectory (FV:2).
func (c *Client) BrowseFavorites() ([]Favorite, error) {
	body, err := c.SOAPAction(
		"/MediaServer/ContentDirectory/Control",
		"urn:schemas-upnp-org:service:ContentDirectory:1",
		"Browse",
		map[string]string{
			"ObjectID":       "FV:2",
			"BrowseFlag":     "BrowseDirectChildren",
			"Filter":         "*",
			"StartingIndex":  "0",
			"RequestedCount": "100",
			"SortCriteria":   "",
		})
	if err != nil {
		return nil, fmt.Errorf("browse favorites: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Result string `xml:"Body>BrowseResponse>Result"`
	}
	if err := xml.Unmarshal(data, &resp); err == nil && resp.Result != "" {
		return ParseFavorites(resp.Result)
	}

	resultXML := extractTagContent(string(data), "Result")
	return ParseFavorites(resultXML)
}

// ParseFavorites parses a DIDL-Lite XML string containing Sonos favorites into Favorite structs.
func ParseFavorites(xmlStr string) ([]Favorite, error) {
	if xmlStr == "" {
		return nil, nil
	}

	var favorites []Favorite
	remaining := xmlStr

	for {
		itemStart := strings.Index(remaining, "<item ")
		isContainer := false
		if itemStart == -1 {
			itemStart = strings.Index(remaining, "<container ")
			isContainer = true
		}
		if itemStart == -1 {
			break
		}

		endTag := "</item>"
		if isContainer {
			endTag = "</container>"
		}

		itemEnd := strings.Index(remaining[itemStart:], endTag)
		if itemEnd == -1 {
			break
		}
		itemEnd += itemStart + len(endTag)
		itemXML := remaining[itemStart:itemEnd]
		remaining = remaining[itemEnd:]

		fav := Favorite{
			ID:          extractAttr(itemXML, "id"),
			Title:       extractTagContent(itemXML, "title"),
			Type:        extractTagContent(itemXML, "class"),
			ResourceURI: extractTagContent(itemXML, "res"),
			Metadata:    extractTagContent(itemXML, "resMD"),
			AlbumArtURI: extractTagContent(itemXML, "albumArtURI"),
			Description: extractTagContent(itemXML, "description"),
		}

		if fav.ID != "" && fav.Title != "" {
			favorites = append(favorites, fav)
		}
	}

	return favorites, nil
}

// isContainerFavorite returns true if the favorite represents a container (playlist, album, etc.)
// that must be enqueued into the playback queue rather than set directly as transport URI.
func isContainerFavorite(fav *Favorite) bool {
	if fav == nil {
		return false
	}
	uri := strings.ToLower(fav.ResourceURI)
	if strings.HasPrefix(uri, "x-rincon-cpcontainer:") ||
		strings.HasPrefix(uri, "x-rincon-playlist:") ||
		strings.HasPrefix(uri, "x-file-cifs:") {
		return true
	}
	typ := strings.ToLower(fav.Type)
	return strings.Contains(typ, "container") ||
		strings.Contains(typ, "playlist") ||
		strings.Contains(typ, "album")
}

// PlayFavorite starts playback of a favorite by ID (or title) with mandatory coordinator resolution.
// For container/playlist favorites (e.g. YouTube Music Liked Music, Spotify playlists), it clears the
// queue, enqueues the container with its stored metadata, points the transport to the queue, and begins playback.
func (c *Client) PlayFavorite(idOrTitle string) error {
	favs, err := c.BrowseFavorites()
	if err != nil {
		return fmt.Errorf("failed to browse favorites: %w", err)
	}

	var match *Favorite
	for i := range favs {
		if favs[i].ID == idOrTitle {
			match = &favs[i]
			break
		}
	}
	if match == nil {
		for i := range favs {
			if strings.EqualFold(favs[i].Title, idOrTitle) {
				match = &favs[i]
				break
			}
		}
	}

	if match == nil {
		return fmt.Errorf("favorite %q not found", idOrTitle)
	}

	// Always resolve group coordinator before setting transport URI & playing
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	if isContainerFavorite(match) {
		// 1. Clear existing queue (replace semantics)
		_ = targetClient.RemoveAllTracksFromQueue()

		// 2. Enqueue container with stored metadata
		if _, err := targetClient.AddURIToQueue(match.ResourceURI, match.Metadata, false); err != nil {
			return fmt.Errorf("enqueue favorite container %q: %w", match.Title, err)
		}

		// 3. Point transport to the local queue
		var rincon string
		_, r, _, _, nameErr := GetDeviceName(targetClient.ip)
		if nameErr == nil && r != "" {
			rincon = r
		}
		if rincon == "" {
			if cached, err := LoadCache(); err == nil {
				for _, d := range cached {
					if d.IP == targetClient.ip && d.RinconID != "" {
						rincon = d.RinconID
						break
					}
				}
			}
		}

		queueURI := "x-rincon-queue:0#0"
		if rincon != "" {
			queueURI = fmt.Sprintf("x-rincon-queue:%s#0", rincon)
		}

		if err := targetClient.SetAVTransportURI(queueURI, ""); err != nil {
			return fmt.Errorf("set queue transport URI for favorite %q: %w", match.Title, err)
		}

		time.Sleep(300 * time.Millisecond)
		if err := targetClient.Play(); err != nil {
			return fmt.Errorf("play favorite queue %q: %w", match.Title, err)
		}
		return nil
	}

	// Single-item favorite (audio stream, internet radio, or individual track)
	if err := targetClient.SetAVTransportURI(match.ResourceURI, match.Metadata); err != nil {
		return fmt.Errorf("set transport URI for favorite %q: %w", match.Title, err)
	}

	time.Sleep(200 * time.Millisecond)
	if err := targetClient.Play(); err != nil {
		return fmt.Errorf("play favorite %q: %w", match.Title, err)
	}

	return nil
}

// PlayResult describes the outcome of a SmartPlay or PlayTrackOrFavorite action.
type PlayResult struct {
	Source      string `json:"source"` // "favorite" | "queue" | "direct"
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	TrackNumber int    `json:"track_number,omitempty"`
	Message     string `json:"message"`
}

// PlayTrackOrFavorite attempts to play a pinned favorite first, falling back to seeking a track in the active queue.
func (c *Client) PlayTrackOrFavorite(query string) (*PlayResult, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("query cannot be empty")
	}

	// 1. Try playing as a favorite
	err := c.PlayFavorite(query)
	if err == nil {
		return &PlayResult{
			Source:  "favorite",
			Title:   query,
			Message: fmt.Sprintf("Successfully started playback of favorite %q on %s", query, c.ip),
		}, nil
	}

	// 2. If not found in favorites, search the local queue (up to 100 tracks)
	qResult, qErr := c.GetQueue(0, 100)
	if qErr == nil && len(qResult.Items) > 0 {
		cleanQuery := strings.ToLower(strings.TrimSpace(query))
		for _, item := range qResult.Items {
			iTitle := strings.ToLower(item.Title)
			iArtist := strings.ToLower(item.Artist)
			if strings.Contains(iTitle, cleanQuery) || strings.Contains(cleanQuery, iTitle) ||
				strings.Contains(iArtist, cleanQuery) || strings.Contains(cleanQuery, iArtist) {
				if seekErr := c.SeekTrack(item.Position); seekErr == nil {
					_ = c.Play()
					return &PlayResult{
						Source:      "queue",
						Title:       item.Title,
						Artist:      item.Artist,
						TrackNumber: item.Position,
						Message:     fmt.Sprintf("Successfully jumped to track %d (%s by %s) in queue on %s", item.Position, item.Title, item.Artist, c.ip),
					}, nil
				}
			}
		}
	}

	return nil, fmt.Errorf("could not find %q in favorites or current queue: %w", query, err)
}

// PlayStream validates an audio stream URL (http/https minimal scheme check),
// defaults missing title to the URL host, creates minimal DIDL-Lite stream metadata,
// resolves the group coordinator, sets the transport URI, and starts playback.
func (c *Client) PlayStream(streamURL, title string) error {
	u, err := url.Parse(strings.TrimSpace(streamURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("invalid stream URL %q: scheme must be http or https", streamURL)
	}

	if title == "" {
		title = u.Host
		if title == "" {
			title = "Audio Stream"
		}
	}

	metadata := fmt.Sprintf(`<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="-1" parentID="-1" restricted="true"><dc:title>%s</dc:title><upnp:class>object.item.audioItem.audioBroadcast</upnp:class><res protocolInfo="http-get:*:audio/mpeg:*">%s</res></item></DIDL-Lite>`,
		html.EscapeString(title),
		html.EscapeString(streamURL))

	// Mandatory coordinator resolution
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	if err := targetClient.SetAVTransportURI(streamURL, metadata); err != nil {
		return fmt.Errorf("set stream URI: %w", err)
	}

	time.Sleep(200 * time.Millisecond)
	if err := targetClient.Play(); err != nil {
		return fmt.Errorf("play stream: %w", err)
	}

	return nil
}

// AddURIToQueue adds an audio URI to the queue (optionally as next track) on the group coordinator.
// Returns the newly enqueued track position or queue length.
func (c *Client) AddURIToQueue(uri, metadata string, asNext bool) (int, error) {
	// Mandatory coordinator resolution
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	asNextVal := "0"
	desiredTrack := "0"
	if asNext {
		asNextVal = "1"
		desiredTrack = "1"
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"AddURIToQueue",
		map[string]string{
			"InstanceID":                      "0",
			"EnqueuedURI":                     uri,
			"EnqueuedURIMetaData":             metadata,
			"DesiredFirstTrackNumberEnqueued": desiredTrack,
			"EnqueueAsNext":                   asNextVal,
		})
	if err != nil {
		return 0, fmt.Errorf("add URI to queue: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return 0, err
	}

	var resp struct {
		FirstTrackNumber int `xml:"Body>AddURIToQueueResponse>FirstTrackNumberEnqueued"`
		NewQueueLength   int `xml:"Body>AddURIToQueueResponse>NewQueueLength"`
	}
	_ = xml.Unmarshal(data, &resp)

	if resp.FirstTrackNumber > 0 {
		return resp.FirstTrackNumber, nil
	}
	if resp.NewQueueLength > 0 {
		return resp.NewQueueLength, nil
	}

	if firstStr := extractTagContent(string(data), "FirstTrackNumberEnqueued"); firstStr != "" {
		if n, err := strconv.Atoi(firstStr); err == nil {
			return n, nil
		}
	}
	if lenStr := extractTagContent(string(data), "NewQueueLength"); lenStr != "" {
		if n, err := strconv.Atoi(lenStr); err == nil {
			return n, nil
		}
	}

	return 1, nil
}

// RemoveAllTracksFromQueue clears all tracks from the speaker's playback queue on the group coordinator.
func (c *Client) RemoveAllTracksFromQueue() error {
	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"RemoveAllTracksFromQueue",
		map[string]string{
			"InstanceID": "0",
		})
	if err != nil {
		return fmt.Errorf("remove all tracks from queue: %w", err)
	}
	body.Close()
	return nil
}

// RemoveTrackRangeFromQueue removes a range of tracks starting at 1-based start index from the playback queue on the group coordinator.
func (c *Client) RemoveTrackRangeFromQueue(start, count int) error {
	if start < 1 {
		return fmt.Errorf("invalid track position %d: start must be >= 1", start)
	}
	if count < 1 {
		count = 1
	}

	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"RemoveTrackRangeFromQueue",
		map[string]string{
			"InstanceID":     "0",
			"UpdateID":       "0",
			"StartingIndex":  strconv.Itoa(start),
			"NumberOfTracks": strconv.Itoa(count),
		})
	if err != nil {
		return fmt.Errorf("remove track range from queue: %w", err)
	}
	body.Close()
	return nil
}

// ReorderTracksInQueue moves a range of tracks starting at 1-based startingIndex to be inserted before 1-based insertBefore on the group coordinator.
func (c *Client) ReorderTracksInQueue(startingIndex, numberOfTracks, insertBefore int) error {
	if startingIndex < 1 {
		return fmt.Errorf("invalid starting index %d: must be >= 1", startingIndex)
	}
	if numberOfTracks < 1 {
		numberOfTracks = 1
	}
	if insertBefore < 1 {
		return fmt.Errorf("invalid insert before index %d: must be >= 1", insertBefore)
	}

	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaRenderer/AVTransport/Control",
		"urn:schemas-upnp-org:service:AVTransport:1",
		"ReorderTracksInQueue",
		map[string]string{
			"InstanceID":     "0",
			"UpdateID":       "0",
			"StartingIndex":  strconv.Itoa(startingIndex),
			"NumberOfTracks": strconv.Itoa(numberOfTracks),
			"InsertBefore":   strconv.Itoa(insertBefore),
		})
	if err != nil {
		return fmt.Errorf("reorder tracks in queue: %w", err)
	}
	body.Close()
	return nil
}

// QueueItem represents a single track entry within the Sonos playback queue.
type QueueItem struct {
	Position    int    `json:"position"`
	TrackID     string `json:"track_id,omitempty"`
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	Album       string `json:"album,omitempty"`
	URI         string `json:"uri,omitempty"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
	Duration    string `json:"duration,omitempty"`
}

// QueueResult represents the paginated result of querying the Sonos playback queue.
type QueueResult struct {
	Items        []QueueItem `json:"items"`
	Returned     int         `json:"returned"`
	TotalMatches int         `json:"total_matches"`
	StartIndex   int         `json:"start_index"`
}

// ParseQueueItems parses a DIDL-Lite XML string containing Sonos queue items into QueueItem structs.
// startIndex is the 0-based offset used for calculating 1-based track positions.
func ParseQueueItems(xmlStr string, startIndex int) []QueueItem {
	if xmlStr == "" {
		return nil
	}

	var items []QueueItem
	remaining := xmlStr

	for {
		itemStart := strings.Index(remaining, "<item ")
		if itemStart == -1 {
			break
		}

		endTag := "</item>"
		itemEnd := strings.Index(remaining[itemStart:], endTag)
		if itemEnd == -1 {
			break
		}
		itemEnd += itemStart + len(endTag)
		itemXML := remaining[itemStart:itemEnd]
		remaining = remaining[itemEnd:]

		artist := extractTagContent(itemXML, "creator")
		if artist == "" {
			artist = extractTagContent(itemXML, "artist")
		}

		item := QueueItem{
			Position:    startIndex + len(items) + 1,
			TrackID:     extractAttr(itemXML, "id"),
			Title:       extractTagContent(itemXML, "title"),
			Artist:      artist,
			Album:       extractTagContent(itemXML, "album"),
			URI:         extractTagContent(itemXML, "res"),
			AlbumArtURI: extractTagContent(itemXML, "albumArtURI"),
			Duration:    extractAttr(itemXML, "duration"),
		}

		if item.Title != "" || item.URI != "" {
			items = append(items, item)
		}
	}

	return items
}

// GetQueue retrieves paginated items from the Sonos playback queue on the group coordinator.
// start is the 0-based starting index (default 0).
// count is the maximum number of items to return (default 100 if <= 0).
func (c *Client) GetQueue(start, count int) (QueueResult, error) {
	if start < 0 {
		start = 0
	}
	if count <= 0 {
		count = 100
	}

	coordIP, _ := c.GetCoordinatorIP()
	targetClient := c
	if coordIP != "" && coordIP != c.ip {
		targetClient = NewClient(coordIP, WithHTTPClient(c.httpClient), WithLogger(c.log()), WithStorage(c.store()))
	}

	body, err := targetClient.SOAPAction(
		"/MediaServer/ContentDirectory/Control",
		"urn:schemas-upnp-org:service:ContentDirectory:1",
		"Browse",
		map[string]string{
			"ObjectID":       "Q:0",
			"BrowseFlag":     "BrowseDirectChildren",
			"Filter":         "*",
			"StartingIndex":  strconv.Itoa(start),
			"RequestedCount": strconv.Itoa(count),
			"SortCriteria":   "",
		})
	if err != nil {
		return QueueResult{}, fmt.Errorf("browse queue: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return QueueResult{}, err
	}

	var resp struct {
		Result         string `xml:"Body>BrowseResponse>Result"`
		NumberReturned int    `xml:"Body>BrowseResponse>NumberReturned"`
		TotalMatches   int    `xml:"Body>BrowseResponse>TotalMatches"`
	}
	_ = xml.Unmarshal(data, &resp)

	resultXML := resp.Result
	if resultXML == "" {
		resultXML = extractTagContent(string(data), "Result")
	}

	if resp.TotalMatches == 0 {
		if tmStr := extractTagContent(string(data), "TotalMatches"); tmStr != "" {
			if tm, err := strconv.Atoi(tmStr); err == nil {
				resp.TotalMatches = tm
			}
		}
	}

	items := ParseQueueItems(resultXML, start)
	if items == nil {
		items = []QueueItem{}
	}
	returned := len(items)
	if resp.NumberReturned > 0 && resp.NumberReturned < returned {
		returned = resp.NumberReturned
	}

	totalMatches := resp.TotalMatches
	if totalMatches == 0 && len(items) > 0 {
		totalMatches = len(items)
	}

	return QueueResult{
		Items:        items,
		Returned:     returned,
		TotalMatches: totalMatches,
		StartIndex:   start,
	}, nil
}

// MusicService represents a supported or registered streaming service in the Sonos catalog.
type MusicService struct {
	ID           string `json:"id" xml:"Id,attr"`
	Name         string `json:"name" xml:"Name,attr"`
	Version      string `json:"version,omitempty" xml:"Version,attr"`
	URI          string `json:"uri,omitempty" xml:"Uri,attr"`
	SecureURI    string `json:"secure_uri,omitempty" xml:"SecureUri,attr"`
	Capabilities string `json:"capabilities,omitempty" xml:"Capabilities,attr"`
	IsDefault    bool   `json:"is_default"`
}

// ListMusicServices calls ListAvailableServices on /MusicServices/Control and returns available services.
func (c *Client) ListMusicServices() ([]MusicService, error) {
	body, err := c.SOAPAction(
		"/MusicServices/Control",
		"urn:schemas-upnp-org:service:MusicServices:1",
		"ListAvailableServices",
		nil)
	if err != nil {
		return nil, fmt.Errorf("list music services: %w", err)
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}

	var resp struct {
		XML string `xml:"Body>ListAvailableServicesResponse>AvailableServiceDescriptorList"`
	}
	_ = xml.Unmarshal(data, &resp)

	xmlStr := resp.XML
	if xmlStr == "" {
		xmlStr = extractTagContent(string(data), "AvailableServiceDescriptorList")
	}

	return ParseMusicServices(xmlStr)
}

// ParseMusicServices parses an AvailableServiceDescriptorList XML string into MusicService structs.
func ParseMusicServices(xmlStr string) ([]MusicService, error) {
	if xmlStr == "" {
		return nil, nil
	}

	var doc struct {
		Services []MusicService `xml:"Service"`
	}
	if err := xml.Unmarshal([]byte(xmlStr), &doc); err == nil && len(doc.Services) > 0 {
		return doc.Services, nil
	}

	var rootDoc struct {
		Services []MusicService `xml:"Services>Service"`
	}
	if err := xml.Unmarshal([]byte(xmlStr), &rootDoc); err == nil && len(rootDoc.Services) > 0 {
		return rootDoc.Services, nil
	}

	var services []MusicService
	remaining := xmlStr
	for {
		start := strings.Index(remaining, "<Service ")
		if start == -1 {
			break
		}
		end := strings.Index(remaining[start:], "/>")
		closeLen := len("/>")
		if end == -1 {
			end = strings.Index(remaining[start:], "</Service>")
			if end == -1 {
				break
			}
			closeLen = len("</Service>")
		}
		end += closeLen

		svcXML := remaining[start : start+end]
		remaining = remaining[start+end:]

		svc := MusicService{
			ID:           extractAttr(svcXML, "Id"),
			Name:         extractAttr(svcXML, "Name"),
			Version:      extractAttr(svcXML, "Version"),
			URI:          extractAttr(svcXML, "Uri"),
			SecureURI:    extractAttr(svcXML, "SecureUri"),
			Capabilities: extractAttr(svcXML, "Capabilities"),
		}
		if svc.ID != "" && svc.Name != "" {
			services = append(services, svc)
		}
	}

	return services, nil
}

// ResolveDefaultService marks and returns the default music service matching configuredDefault
// (case-insensitive name or ID). If configuredDefault is empty or not matched, it defaults to the
// first service (e.g. Spotify, Apple Music) if available.
func ResolveDefaultService(services []MusicService, configuredDefault string) (MusicService, bool) {
	if len(services) == 0 {
		return MusicService{}, false
	}

	if configuredDefault != "" {
		for i := range services {
			if strings.EqualFold(services[i].Name, configuredDefault) || services[i].ID == configuredDefault {
				services[i].IsDefault = true
				return services[i], true
			}
		}
	}

	services[0].IsDefault = true
	return services[0], true
}

func extractAttr(xmlStr, attr string) string {
	needle := attr + "=\""
	start := strings.Index(xmlStr, needle)
	if start == -1 {
		return ""
	}
	start += len(needle)
	end := strings.Index(xmlStr[start:], "\"")
	if end == -1 {
		return ""
	}
	return html.UnescapeString(xmlStr[start : start+end])
}

func extractTagContent(xmlStr, tag string) string {
	findOpening := func(s, t string) (int, int) {
		idx := strings.Index(s, "<"+t+">")
		if idx != -1 {
			return idx, idx + len(t) + 2
		}
		idx = strings.Index(s, "<"+t+" ")
		if idx != -1 {
			closeBracket := strings.Index(s[idx:], ">")
			if closeBracket != -1 {
				return idx, idx + closeBracket + 1
			}
		}
		idx = strings.Index(s, ":"+t+">")
		if idx != -1 {
			openIdx := strings.LastIndex(s[:idx], "<")
			if openIdx != -1 {
				return openIdx, idx + len(t) + 2
			}
		}
		idx = strings.Index(s, ":"+t+" ")
		if idx != -1 {
			openIdx := strings.LastIndex(s[:idx], "<")
			if openIdx != -1 {
				closeBracket := strings.Index(s[idx:], ">")
				if closeBracket != -1 {
					return openIdx, idx + closeBracket + 1
				}
			}
		}
		return -1, -1
	}

	_, contentStart := findOpening(xmlStr, tag)
	if contentStart == -1 {
		return ""
	}

	content := xmlStr[contentStart:]
	closeTag := "</" + tag + ">"
	endIdx := strings.Index(content, closeTag)
	if endIdx == -1 {
		colonClose := ":" + tag + ">"
		cIdx := strings.Index(content, colonClose)
		if cIdx != -1 {
			openSlash := strings.LastIndex(content[:cIdx], "</")
			if openSlash != -1 {
				endIdx = openSlash
			}
		}
	}

	if endIdx == -1 {
		return ""
	}
	return html.UnescapeString(content[:endIdx])
}
