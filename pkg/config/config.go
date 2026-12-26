// Package config provides configuration directory and nickname management conforming to the XDG specification.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RoborockCertPair configures a PEM certificate/key pair for a Roborock SNI hostname.
type RoborockCertPair struct {
	CertFile string `json:"cert_file"`
	KeyFile  string `json:"key_file"`
}

// RoborockTURNConfig configures the optional WebRTC TURN/STUN relay for camera-equipped vacuums.
type RoborockTURNConfig struct {
	Mode     string `json:"mode,omitempty"`      // disabled | embedded | external
	BindHost string `json:"bind_host,omitempty"` // default 0.0.0.0
	Host     string `json:"host,omitempty"`      // reachable hostname or IP
	PublicIP string `json:"public_ip,omitempty"` // optional IPv4 override for embedded relay
	Port     int    `json:"port,omitempty"`      // default 3478
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Realm    string `json:"realm,omitempty"`
}

// RoborockConfig stores local Roborock cloud emulator and fleet instrumentation settings.
type RoborockConfig struct {
	StackFQDN      string                      `json:"stack_fqdn,omitempty"`      // e.g. "api-r.example.com"
	BindHost       string                      `json:"bind_host,omitempty"`       // default "0.0.0.0"
	HTTPSPort      int                         `json:"https_port,omitempty"`      // default 443
	AdvertisedPort int                         `json:"advertised_port,omitempty"` // optional external HTTPS port
	MQTTTLSPort    int                         `json:"mqtt_tls_port,omitempty"`   // default 8881
	Region         string                      `json:"region,omitempty"`          // default "us"
	Timezone       string                      `json:"timezone,omitempty"`        // e.g. "America/Denver"
	CameraDomain   string                      `json:"camera_domain,omitempty"`   // <=14-char hostname for Saros 10R/20 createca
	CertsBySNI     map[string]RoborockCertPair `json:"certs_by_sni,omitempty"`    // SNI hostname or "*" -> cert/key
	AllowLegacyTLS bool                        `json:"allow_legacy_tls,omitempty"`
	KeyRecoverCmd  string                      `json:"key_recover_cmd,omitempty"`
	TraceJSONL     bool                        `json:"trace_jsonl,omitempty"`
	ControlAPIURL  string                      `json:"control_api_url,omitempty"` // e.g. "http://127.0.0.1:8889"
	TURN           RoborockTURNConfig          `json:"turn,omitempty"`
}

// LutronGroup defines a configurable named collection of Lutron lighting zones.
type LutronGroup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Zones    []string `json:"zones"`
	Priority bool     `json:"priority,omitempty"`
}

// AppConfig represents the application configuration
type AppConfig struct {
	CallbackIP          string            `json:"callback_ip"`                     // Manual override for GENA listener
	CameraAuth          string            `json:"camera_auth"`                     // global user:pass for cameras
	CameraStreams       map[string]string `json:"camera_streams,omitempty"`        // per-camera IP -> RTSP path (e.g. "/live/ch0") or full rtsp:// URL
	LutronBridge        string            `json:"lutron_bridge"`                   // Lutron Caseta / RA2 Select bridge IP address
	LutronGroups        []LutronGroup     `json:"lutron_groups,omitempty"`         // Configurable named Lutron zone groups
	LutronPriorityZones []string          `json:"lutron_priority_zones,omitempty"` // Ordered Lutron zone HREFs tagged as priority lights
	SonosDefaultService string            `json:"sonos_default_service"`           // Default music service (e.g. Spotify, Apple Music)
	APIHost             string            `json:"api_host,omitempty"`              // Host/IP address for API server to bind to (e.g. 127.0.0.1, 0.0.0.0, or Tailscale IP)
	QolsysHost          string            `json:"qolsys_host,omitempty"`           // Qolsys IQ Panel IP address
	QolsysToken         string            `json:"qolsys_token,omitempty"`          // Qolsys IQ Panel 6-digit access token
	Roborock            *RoborockConfig   `json:"roborock,omitempty"`              // Local Roborock server & fleet configuration
}

var urlCredentialsPattern = regexp.MustCompile(`(?i)\b((?:rtsp|http)s?://)([^/\s@]+)@`)

// RedactURLCredentials masks embedded userinfo credentials in RTSP/HTTP URLs
// (for example, rtsp://user:pass@host -> rtsp://***@host) for safe logging and error messages.
func RedactURLCredentials(s string) string {
	return urlCredentialsPattern.ReplaceAllString(s, "${1}***@")
}

func parseCameraUserinfo(raw string) *url.Userinfo {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if user, pass, ok := strings.Cut(trimmed, ":"); ok {
		return url.UserPassword(user, pass)
	}
	return url.User(trimmed)
}

// ResolveCameraRTSPURL builds the RTSP stream URL for a validated IPv4 camera address,
// applying any per-camera path or URL override in CameraStreams and global CameraAuth.
// Full rtsp:// or rtsps:// overrides are restricted to the requested camera IP to prevent SSRF.
func (c AppConfig) ResolveCameraRTSPURL(ip string) (string, error) {
	parsedIP := net.ParseIP(strings.TrimSpace(ip))
	if parsedIP == nil || parsedIP.To4() == nil {
		return "", fmt.Errorf("invalid camera IPv4 address %q", ip)
	}
	canonicalIP := parsedIP.To4().String()

	override := strings.TrimSpace(c.CameraStreams[canonicalIP])
	if override == "" {
		u := &url.URL{
			Scheme: "rtsp",
			User:   parseCameraUserinfo(c.CameraAuth),
			Host:   net.JoinHostPort(canonicalIP, "554"),
		}
		return u.String(), nil
	}

	if strings.Contains(override, "://") {
		u, err := url.Parse(override)
		if err != nil {
			return "", fmt.Errorf("invalid camera_streams URL for %s: %w", canonicalIP, err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "rtsp" && scheme != "rtsps" {
			return "", fmt.Errorf("camera_streams URL for %s must use rtsp or rtsps scheme, got %q", canonicalIP, u.Scheme)
		}
		u.Scheme = scheme
		hostIP := net.ParseIP(u.Hostname())
		if hostIP == nil || !hostIP.Equal(parsedIP) {
			return "", fmt.Errorf("camera_streams host %q does not match requested camera IP %s", u.Hostname(), canonicalIP)
		}
		if u.User == nil && strings.TrimSpace(c.CameraAuth) != "" {
			u.User = parseCameraUserinfo(c.CameraAuth)
		}
		return u.String(), nil
	}

	if strings.HasPrefix(override, "//") {
		return "", fmt.Errorf("invalid camera_streams path for %s: protocol-relative paths are not allowed", canonicalIP)
	}
	if !strings.HasPrefix(override, "/") {
		override = "/" + override
	}
	ref, err := url.Parse(override)
	if err != nil || ref.Scheme != "" || ref.Host != "" {
		return "", fmt.Errorf("invalid camera_streams path for %s", canonicalIP)
	}
	u := &url.URL{
		Scheme:   "rtsp",
		User:     parseCameraUserinfo(c.CameraAuth),
		Host:     net.JoinHostPort(canonicalIP, "554"),
		Path:     ref.Path,
		RawPath:  ref.RawPath,
		RawQuery: ref.RawQuery,
	}
	return u.String(), nil
}

// NormalizeZoneHref canonicalizes a Lutron zone HREF (trimming whitespace and trailing "/status").
func NormalizeZoneHref(raw string) string {
	href := strings.TrimSpace(raw)
	href = strings.TrimSuffix(href, "/status")
	return href
}

func slugifyGroupID(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// NormalizedLutronGroups returns deduplicated, sanitized Lutron groups as a non-nil slice.
func (c AppConfig) NormalizedLutronGroups() []LutronGroup {
	out := make([]LutronGroup, 0, len(c.LutronGroups))
	seenIDs := make(map[string]bool, len(c.LutronGroups))
	for _, g := range c.LutronGroups {
		name := strings.TrimSpace(g.Name)
		id := strings.TrimSpace(g.ID)
		if id == "" {
			id = slugifyGroupID(name)
		}
		if name == "" {
			name = id
		}
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if seenIDs[key] {
			continue
		}
		seenIDs[key] = true

		zones := make([]string, 0, len(g.Zones))
		seenZones := make(map[string]bool, len(g.Zones))
		for _, z := range g.Zones {
			norm := NormalizeZoneHref(z)
			if norm == "" || seenZones[norm] {
				continue
			}
			seenZones[norm] = true
			zones = append(zones, norm)
		}
		out = append(out, LutronGroup{
			ID:       id,
			Name:     name,
			Zones:    zones,
			Priority: g.Priority,
		})
	}
	return out
}

// FindLutronGroup locates a configured Lutron group by case-insensitive ID or Name.
func (c AppConfig) FindLutronGroup(idOrName string) (LutronGroup, bool) {
	needle := strings.TrimSpace(idOrName)
	if needle == "" {
		return LutronGroup{}, false
	}
	for _, g := range c.NormalizedLutronGroups() {
		if strings.EqualFold(g.ID, needle) || strings.EqualFold(g.Name, needle) {
			return g, true
		}
	}
	return LutronGroup{}, false
}

// NormalizedLutronPriorityZones returns deduplicated priority zone HREFs in configured order.
func (c AppConfig) NormalizedLutronPriorityZones() []string {
	out := make([]string, 0, len(c.LutronPriorityZones))
	seen := make(map[string]bool, len(c.LutronPriorityZones))
	for _, z := range c.LutronPriorityZones {
		norm := NormalizeZoneHref(z)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

// LutronPriorityZoneSet returns a lookup set of normalized priority zone HREFs.
func (c AppConfig) LutronPriorityZoneSet() map[string]bool {
	zones := c.NormalizedLutronPriorityZones()
	set := make(map[string]bool, len(zones))
	for _, z := range zones {
		set[z] = true
	}
	return set
}

// ConfigDir returns the path to the configuration directory, honoring XDG_CONFIG_HOME
// across all platforms (including macOS) before falling back to os.UserConfigDir().
func ConfigDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "homectl")
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		homeDir, _ := os.UserHomeDir()
		return filepath.Join(homeDir, ".config", "homectl")
	}
	return filepath.Join(configDir, "homectl")
}

// GetConfigDir returns the path to the configuration directory (~/.config/homectl).
// Deprecated: use ConfigDir instead.
func GetConfigDir() string {
	return ConfigDir()
}

// LoadConfig loads the application configuration from config.json.
func LoadConfig() AppConfig {
	var cfg AppConfig
	data, err := os.ReadFile(filepath.Join(ConfigDir(), "config.json"))
	if err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	return cfg
}

// Path returns a path relative to the configuration directory.
func Path(filename string) string {
	baseDir := ConfigDir()
	cleanName := filepath.Base(filepath.Clean(filename))
	candidate := filepath.Join(baseDir, cleanName)
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		if resolvedBase, baseErr := filepath.EvalSymlinks(baseDir); baseErr == nil {
			if rel, relErr := filepath.Rel(resolvedBase, resolved); relErr == nil && len(rel) >= 2 && rel[:2] == ".." {
				return filepath.Join(baseDir, filepath.Base(cleanName))
			}
		}
	}
	return candidate
}

// GetPath returns a path relative to the configuration directory.
// Deprecated: use Path instead.
func GetPath(filename string) string {
	return Path(filename)
}

// EnsureDir ensures the configuration directory exists.
func EnsureDir() error {
	return os.MkdirAll(ConfigDir(), 0700)
}

// LoadNicknames loads the device nicknames from nicknames.json.
func LoadNicknames() map[string]string {
	data, err := os.ReadFile(GetPath("nicknames.json"))
	if err != nil {
		return make(map[string]string)
	}
	var nicknames map[string]string
	if err := json.Unmarshal(data, &nicknames); err != nil || nicknames == nil {
		return make(map[string]string)
	}
	return nicknames
}

// SaveNicknames saves the device nicknames to nicknames.json.
func SaveNicknames(nicknames map[string]string) error {
	if err := EnsureDir(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(nicknames, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(GetPath("nicknames.json"), data, 0600)
}
