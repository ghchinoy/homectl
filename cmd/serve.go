package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/homectl/modules/core"
	"github.com/ghchinoy/homectl/modules/roborock"
	"github.com/ghchinoy/homectl/modules/sonos"
	"github.com/ghchinoy/homectl/pkg/camera"
	"github.com/ghchinoy/homectl/pkg/cast"
	"github.com/ghchinoy/homectl/pkg/config"
	"github.com/ghchinoy/homectl/pkg/discovery"
	"github.com/ghchinoy/homectl/pkg/leap"
	"github.com/ghchinoy/homectl/ui"
	"github.com/spf13/cobra"
)

type lutronAPI interface {
	GetDevices() ([]leap.Device, error)
	GetAllZoneStatuses() ([]leap.ZoneStatus, error)
	SetLevel(zoneHref string, level float64) error
	SetAllLevels(level float64) error
}

const (
	maxAPIJSONBodyBytes   = 64 << 10 // 64 KiB cap on inbound API JSON bodies
	maxArtProxyBytes      = 10 << 20 // 10 MiB cap on proxied album art images
	mjpegBoundaryTag      = "ffmpeg"
	maxFFmpegStderrBytes  = 4 << 10  // 4 KiB bounded stderr capture for diagnostics
	mjpegStreamBufferSize = 32 << 10 // 32 KiB streaming read buffer
)

// newCameraStreamCmd builds the ffmpeg command used by /api/security/stream.
// Overridden in tests to exercise the proxy pipeline without a live camera or ffmpeg binary.
var newCameraStreamCmd = func(ctx context.Context, rtspURL string) *exec.Cmd {
	return exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-rtsp_transport", "tcp",
		"-i", rtspURL,
		"-f", "mpjpeg",
		"-boundary_tag", mjpegBoundaryTag,
		"-q:v", "3",
		"-vcodec", "mjpeg",
		"pipe:1",
	)
}

type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	if len(p) >= b.limit {
		b.buf = append(b.buf[:0], p[len(p)-b.limit:]...)
		return len(p), nil
	}
	if overflow := len(b.buf) + len(p) - b.limit; overflow > 0 {
		b.buf = append(b.buf[:0], b.buf[overflow:]...)
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

func summarizeFFmpegError(stderrText string, waitErr, readErr error, cameraAuth string) string {
	var msg string
	for _, rawLine := range strings.Split(stderrText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line != "" {
			msg = line
		}
	}
	if msg == "" && waitErr != nil {
		msg = waitErr.Error()
	}
	if msg == "" && readErr != nil {
		msg = readErr.Error()
	}
	if msg == "" {
		msg = "stream ended before producing any video frames"
	}
	msg = config.RedactURLCredentials(msg)
	if auth := strings.TrimSpace(cameraAuth); auth != "" {
		msg = strings.ReplaceAll(msg, auth, "***")
		if _, pass, ok := strings.Cut(auth, ":"); ok && len(pass) >= 3 {
			msg = strings.ReplaceAll(msg, pass, "***")
			if escaped := url.QueryEscape(pass); escaped != pass {
				msg = strings.ReplaceAll(msg, escaped, "***")
			}
		}
	}
	if len(msg) > 256 {
		msg = msg[:256]
	}
	return msg
}

func handleSecurityStream(w http.ResponseWriter, r *http.Request) {
	validIP, err := validateDeviceIP(r.URL.Query().Get("ip"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	parsedIP := net.ParseIP(validIP)
	if parsedIP == nil || parsedIP.To4() == nil {
		http.Error(w, "invalid ip address", http.StatusBadRequest)
		return
	}

	cfg := config.LoadConfig()
	rtspURL, err := cfg.ResolveCameraRTSPURL(parsedIP.String())
	if err != nil {
		http.Error(w, config.RedactURLCredentials(err.Error()), http.StatusBadRequest)
		return
	}

	// Cancel ffmpeg immediately when the browser disconnects.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	cmd := newCameraStreamCmd(ctx, rtspURL)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	stderrBuf := &tailBuffer{limit: maxFFmpegStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		detail := summarizeFFmpegError("", err, nil, cfg.CameraAuth)
		fmt.Printf("Camera stream start error (%s): %s\n", parsedIP.String(), detail)
		http.Error(w, "camera stream unavailable: "+detail, http.StatusBadGateway)
		return
	}

	// Wait for the first frame byte before committing 200 OK so immediate RTSP
	// failures (401/404/refused) surface as 502 Bad Gateway instead of hanging.
	buf := make([]byte, mjpegStreamBufferSize)
	var firstN int
	var firstErr error
	for firstN == 0 && firstErr == nil {
		firstN, firstErr = stdout.Read(buf)
	}
	if firstN == 0 {
		waitErr := cmd.Wait()
		detail := summarizeFFmpegError(stderrBuf.String(), waitErr, firstErr, cfg.CameraAuth)
		fmt.Printf("Camera stream error (%s): %s\n", parsedIP.String(), detail)
		http.Error(w, "camera stream unavailable: "+detail, http.StatusBadGateway)
		return
	}

	// Disable the server-wide 30s WriteTimeout for continuous MJPEG camera streams.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+mjpegBoundaryTag)
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, hasFlusher := w.(http.Flusher)
	writeAndFlush := func(p []byte) error {
		if _, err := w.Write(p); err != nil {
			return err
		}
		if hasFlusher {
			flusher.Flush()
		}
		return nil
	}

	if err := writeAndFlush(buf[:firstN]); err != nil {
		cancel()
		_ = cmd.Wait()
		return
	}
	if firstErr == nil {
		for {
			n, readErr := stdout.Read(buf)
			if n > 0 {
				if writeErr := writeAndFlush(buf[:n]); writeErr != nil {
					cancel()
					break
				}
			}
			if readErr != nil {
				break
			}
		}
	}
	_ = cmd.Wait()
}

// isAllowedLocalOrigin verifies that browser-initiated requests originate from
// the same host, a configured Tailscale/APIHost interface, or localhost (W3C User Agents § 3.1 P4).
func isAllowedLocalOrigin(r *http.Request) bool {
	secSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if secSite == "cross-site" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return secSite == "" || secSite == "same-origin" || secSite == "same-site" || secSite == "none"
	}
	if strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	hostOnly := u.Hostname()
	if hostOnly == "localhost" || hostOnly == "127.0.0.1" || hostOnly == "::1" {
		return true
	}
	cfgHost := ResolveAPIHost("")
	return cfgHost != "" && cfgHost != "0.0.0.0" && strings.EqualFold(hostOnly, cfgHost)
}

func requireLocalOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedLocalOrigin(r) {
			http.Error(w, "cross-origin request blocked", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxAPIJSONBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// validateDeviceIP ensures raw is a valid unicast device IP literal (rejecting
// hostnames, explicit ports, loopback, link-local, multicast, and unspecified IPs).
func validateDeviceIP(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("ip is required")
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return "", fmt.Errorf("invalid ip address")
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return "", fmt.Errorf("disallowed ip address")
	}
	return ip.String(), nil
}

// resolveArtTargetURL validates speaker IP and album art path/URL, preventing
// SSRF against internal loopback/link-local addresses or arbitrary external domains.
func resolveArtTargetURL(ip, rawPath string) (string, int, error) {
	path := html.UnescapeString(rawPath)
	if ip == "" || path == "" {
		return "", http.StatusBadRequest, fmt.Errorf("ip and path are required")
	}

	parsedIP := net.ParseIP(ip)
	if parsedIP == nil || parsedIP.To4() == nil {
		return "", http.StatusBadRequest, fmt.Errorf("invalid ip address")
	}

	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		return fmt.Sprintf("http://%s:1400%s", parsedIP.String(), path), http.StatusOK, nil
	}

	parsed, err := url.Parse(path)
	if err != nil {
		return "", http.StatusBadRequest, fmt.Errorf("invalid art url")
	}
	hostOnly := parsed.Hostname()
	if hostOnly == "localhost" || hostOnly == "127.0.0.1" || strings.HasPrefix(hostOnly, "169.254.") {
		return "", http.StatusForbidden, fmt.Errorf("access to internal host is blocked")
	}
	targetIP := net.ParseIP(hostOnly)
	if targetIP == nil {
		return "", http.StatusForbidden, fmt.Errorf("art url host must be the speaker ip")
	}
	if targetIP.IsLoopback() || targetIP.IsLinkLocalUnicast() || targetIP.IsUnspecified() {
		return "", http.StatusForbidden, fmt.Errorf("access to internal host is blocked")
	}
	if !targetIP.Equal(parsedIP) {
		return "", http.StatusForbidden, fmt.Errorf("art url host does not match speaker")
	}
	return path, http.StatusOK, nil
}

var serveCmd = &cobra.Command{
	Use:     "serve",
	GroupID: "services",
	Short:   "Start the homectl API server",
	Long:    `Starts an HTTP server that provides an API for controlling Lutron and Sonos devices.`,
	Example: `  # Start the server bound to localhost
  homectl serve -H 127.0.0.1

  # Start the server on a custom port with a custom UI directory
  homectl serve --port 9090 --ui /usr/local/share/homectl/ui`,
	RunE: func(cmd *cobra.Command, args []string) error {
		port, _ := cmd.Flags().GetInt("port")
		debugEnabled, _ := cmd.Flags().GetBool("debug")

		client, err := getClient(cmd)
		if err != nil {
			return fmt.Errorf("lutron client: %w", err)
		}
		defer client.Close()

		uiDir, _ := cmd.Flags().GetString("ui")
		uiFlagChanged := cmd.Flags().Changed("ui")
		embeddedFS, _ := ui.DistFS()
		uiHandler, uiSource := resolveUIHandler(uiDir, uiFlagChanged, embeddedFS)

		mux := newAPIMuxWithUI(client, uiHandler, debugEnabled)

		flagHost, _ := cmd.Flags().GetString("host")
		host := ResolveAPIHost(flagHost)
		addr := net.JoinHostPort(host, strconv.Itoa(port))

		server := &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		}

		jsonOut := isJSON(cmd)
		errCh := make(chan error, 1)
		go func() {
			if jsonOut {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
					"event":  "listening",
					"addr":   addr,
					"ui_dir": uiSource,
				})
			}
			if !jsonOut {
				fmt.Printf("Starting homectl API server on %s (serving UI from %s)\n", addr, uiSource)
				if host == "0.0.0.0" || host == "" {
					fmt.Println("[SECURITY ADVISORY] API server bound to 0.0.0.0 (all network interfaces) without authentication.")
					fmt.Println("                   To restrict access, bind to loopback (-H 127.0.0.1) or your Tailscale IP (-H 100.x.y.z),")
					fmt.Println("                   or set \"api_host\" in ~/.config/homectl/config.json.")
				} else if IsTailscaleIP(host) {
					fmt.Printf("[SECURITY] Bound to Tailscale interface (%s) for secure off-LAN access.\n", host)
				} else if IsLoopbackHost(host) {
					fmt.Printf("[SECURITY] Bound to local loopback interface (%s). External network access is blocked.\n", host)
				}
			}

			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
			close(errCh)
		}()

		select {
		case <-cmd.Context().Done():
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 5*time.Second)
			defer cancel()
			return server.Shutdown(shutdownCtx)
		case err := <-errCh:
			return err
		}
	},
}

// resolveUIHandler selects the static UI HTTP handler and display label.
// When --ui is explicitly passed on the CLI, disk serving is always honored.
// Otherwise, if index.html exists in uiDir on disk it is served from disk,
// falling back to embeddedFS (when compiled with -tags embed_ui) for standalone binaries.
func resolveUIHandler(uiDir string, uiFlagChanged bool, embeddedFS fs.FS) (http.Handler, string) {
	resolvedUIDir := filepath.Clean(uiDir)
	if evalDir, evalErr := filepath.EvalSymlinks(resolvedUIDir); evalErr == nil {
		resolvedUIDir = evalDir
	}
	if uiFlagChanged {
		return http.FileServer(http.Dir(resolvedUIDir)), resolvedUIDir
	}
	if info, err := os.Stat(filepath.Join(resolvedUIDir, "index.html")); err == nil && !info.IsDir() {
		return http.FileServer(http.Dir(resolvedUIDir)), resolvedUIDir
	}
	if embeddedFS != nil {
		return http.FileServer(http.FS(embeddedFS)), "embedded://ui/dist"
	}
	return http.FileServer(http.Dir(resolvedUIDir)), resolvedUIDir
}

func newAPIMux(client lutronAPI, resolvedUIDir string, debugEnabled bool) *http.ServeMux {
	return newAPIMuxWithUI(client, http.FileServer(http.Dir(resolvedUIDir)), debugEnabled)
}

func newAPIMuxWithUI(client lutronAPI, uiHandler http.Handler, debugEnabled bool) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/lutron/devices", func(w http.ResponseWriter, r *http.Request) {
		devices, err := client.GetDevices()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		nicknames := config.LoadNicknames()
		prioSet := config.LoadConfig().LutronPriorityZoneSet()
		type enrichedLutronDevice struct {
			leap.Device
			Priority bool `json:"Priority,omitempty"`
		}
		results := make([]enrichedLutronDevice, 0, len(devices))
		for _, d := range devices {
			isPrio := false
			if len(d.LocalZones) > 0 {
				zHref := config.NormalizeZoneHref(d.LocalZones[0].Href)
				if nick, ok := nicknames[zHref]; ok {
					d.Nickname = nick
				}
				isPrio = prioSet[zHref]
			}
			results = append(results, enrichedLutronDevice{
				Device:   d,
				Priority: isPrio,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	})

	mux.HandleFunc("/api/lutron/groups", func(w http.ResponseWriter, r *http.Request) {
		cfg := config.LoadConfig()
		groups := cfg.NormalizedLutronGroups()
		prioZones := cfg.NormalizedLutronPriorityZones()

		zoneLevels := make(map[string]float64)
		if statuses, err := client.GetAllZoneStatuses(); err == nil {
			for _, zs := range statuses {
				href := config.NormalizeZoneHref(zs.Href)
				if href != "" {
					zoneLevels[href] = zs.Level
				}
			}
		}

		type lutronGroupStatus struct {
			ID         string             `json:"id"`
			Name       string             `json:"name"`
			Zones      []string           `json:"zones"`
			Priority   bool               `json:"priority,omitempty"`
			Level      float64            `json:"level"`
			AnyOn      bool               `json:"any_on"`
			OnCount    int                `json:"on_count"`
			ZoneLevels map[string]float64 `json:"zone_levels"`
		}

		results := make([]lutronGroupStatus, 0, len(groups))
		for _, g := range groups {
			memberLevels := make(map[string]float64, len(g.Zones))
			var sum float64
			onCount := 0
			for _, z := range g.Zones {
				lvl := zoneLevels[z]
				memberLevels[z] = lvl
				sum += lvl
				if lvl > 0 {
					onCount++
				}
			}
			avg := 0.0
			if len(g.Zones) > 0 {
				avg = math.Round(sum / float64(len(g.Zones)))
			}
			results = append(results, lutronGroupStatus{
				ID:         g.ID,
				Name:       g.Name,
				Zones:      g.Zones,
				Priority:   g.Priority,
				Level:      avg,
				AnyOn:      onCount > 0,
				OnCount:    onCount,
				ZoneLevels: memberLevels,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"count":          len(results),
			"groups":         results,
			"priority_zones": prioZones,
		})
	})

	mux.HandleFunc("/api/lutron/group", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID    string  `json:"id"`
			Level float64 `json:"level"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if strings.TrimSpace(req.ID) == "" {
			http.Error(w, "group id is required", http.StatusBadRequest)
			return
		}
		if req.Level < 0 || req.Level > 100 {
			http.Error(w, "level must be between 0 and 100", http.StatusBadRequest)
			return
		}

		cfg := config.LoadConfig()
		group, ok := cfg.FindLutronGroup(req.ID)
		if !ok {
			http.Error(w, fmt.Sprintf("lutron group %q not found", req.ID), http.StatusNotFound)
			return
		}
		if len(group.Zones) == 0 {
			http.Error(w, fmt.Sprintf("lutron group %q has no configured zones", group.ID), http.StatusBadRequest)
			return
		}

		var warnings []string
		succeeded := 0
		for _, z := range group.Zones {
			if err := client.SetLevel(z, req.Level); err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %v", z, err))
			} else {
				succeeded++
			}
		}
		if succeeded == 0 {
			http.Error(w, strings.Join(warnings, "; "), http.StatusInternalServerError)
			return
		}

		resp := map[string]any{
			"status": "ok",
			"action": "set_group",
			"id":     group.ID,
			"name":   group.Name,
			"zones":  group.Zones,
			"level":  req.Level,
		}
		if len(warnings) > 0 {
			resp["warnings"] = warnings
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))

	mux.HandleFunc("/api/lutron/status", func(w http.ResponseWriter, r *http.Request) {
		statuses, err := client.GetAllZoneStatuses()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statuses)
	})

	if debugEnabled {
		mux.HandleFunc("/api/debug/lutron", func(w http.ResponseWriter, r *http.Request) {
			statuses, err := client.GetAllZoneStatuses()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(statuses)
		})
	}

	mux.HandleFunc("/api/lutron/set", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Href  string  `json:"href"`
			Level float64 `json:"level"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if err := client.SetLevel(req.Href, req.Level); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/lutron/all", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Level float64 `json:"level"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if err := client.SetAllLevels(req.Level); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/sonos/devices", func(w http.ResponseWriter, r *http.Request) {
		devices, err := sonos.LoadCache()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// Add nicknames to Sonos devices
		nicknames := config.LoadNicknames()
		type NicknamedSonos struct {
			sonos.Device
			Nickname string `json:"Nickname,omitempty"`
		}
		results := make([]NicknamedSonos, 0, len(devices))
		for _, d := range devices {
			nick := ""
			if n, ok := nicknames[d.IP]; ok {
				nick = n
			}
			results = append(results, NicknamedSonos{
				Device:   d,
				Nickname: nick,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	})

	mux.HandleFunc("/api/sonos/status", func(w http.ResponseWriter, r *http.Request) {
		devices, _ := sonos.LoadCache()
		results := make(map[string]any, len(devices))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)

		for _, d := range devices {
			if d.IP == "" {
				continue
			}
			d = sonos.NormalizeDevice(d)
			// Skip non-rendering bridges/boosts so they do not incur SOAP errors/timeouts
			if !d.IsRenderer {
				mu.Lock()
				results[d.IP] = map[string]any{
					"status":      "BRIDGE",
					"volume":      0,
					"title":       "",
					"artist":      "",
					"album":       "",
					"album_art":   "",
					"is_renderer": false,
				}
				mu.Unlock()
				continue
			}

			wg.Add(1)
			go func(dev sonos.Device) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				spClient := sonos.NewClient(dev.IP)
				vol, _ := spClient.GetVolume()
				pos, _ := spClient.GetPositionInfo()

				// Resolve stereo-pair / group followers (TrackURI "x-rincon:...") to their coordinator
				isFollower := false
				coordinatorIP := ""
				authClient := spClient
				if strings.HasPrefix(pos.TrackURI, "x-rincon:") {
					if coordIP, err := spClient.GetCoordinatorIP(); err == nil && coordIP != "" && coordIP != dev.IP {
						isFollower = true
						coordinatorIP = coordIP
						authClient = sonos.NewClient(coordIP)
						pos, _ = authClient.GetPositionInfo()
					}
				}

				transport, _ := authClient.GetTransportInfo()
				meta, _ := authClient.ParseTrackMetadata(pos.TrackMetaData)

				entry := map[string]any{
					"status":    transport.CurrentTransportState,
					"volume":    vol,
					"title":     meta.Title,
					"artist":    meta.Artist,
					"album":     meta.Album,
					"album_art": meta.AlbumArtURI,
				}
				if isFollower {
					entry["is_follower"] = true
					entry["coordinator_ip"] = coordinatorIP
				}

				mu.Lock()
				results[dev.IP] = entry
				mu.Unlock()
			}(d)
		}
		wg.Wait()

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	})

	mux.HandleFunc("/api/sonos/control", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			IP     string `json:"ip"`
			Action string `json:"action"`
			Volume int    `json:"volume"`
			Track  int    `json:"track"`
			Target string `json:"target"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		validIP, err := validateDeviceIP(req.IP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		switch req.Action {
		case "play":
			err = client.Play()
		case "pause":
			err = client.Pause()
		case "next":
			err = client.Next()
		case "prev":
			err = client.Previous()
		case "volume":
			err = client.SetVolume(req.Volume)
		case "seek_track":
			err = client.SeekTrack(req.Track)
		case "seek_time":
			err = client.SeekTime(req.Target)
		default:
			http.Error(w, "Unknown action", http.StatusBadRequest)
			return
		}

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/sonos/favorites", func(w http.ResponseWriter, r *http.Request) {
		ip := r.URL.Query().Get("ip")
		if ip == "" {
			devices, _ := sonos.LoadCache()
			if len(devices) > 0 {
				ip = devices[0].IP
			}
		}
		if ip == "" {
			http.Error(w, "ip parameter required (no speakers in cache)", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(ip)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		favs, err := client.BrowseFavorites()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if favs == nil {
			favs = []sonos.Favorite{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"count":     len(favs),
			"favorites": favs,
		})
	})

	mux.HandleFunc("/api/sonos/play-favorite", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			IP         string `json:"ip"`
			FavoriteID string `json:"favorite_id"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if req.IP == "" || req.FavoriteID == "" {
			http.Error(w, "ip and favorite_id are required", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(req.IP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		if err := client.PlayFavorite(req.FavoriteID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"status":      "ok",
			"action":      "play_favorite",
			"ip":          validIP,
			"favorite_id": req.FavoriteID,
		})
	}))

	mux.HandleFunc("/api/sonos/services", func(w http.ResponseWriter, r *http.Request) {
		ip := r.URL.Query().Get("ip")
		if ip == "" {
			devices, _ := sonos.LoadCache()
			if len(devices) > 0 {
				ip = devices[0].IP
			}
		}
		if ip == "" {
			http.Error(w, "ip parameter required (no speakers in cache)", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(ip)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		services, err := client.ListMusicServices()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		cfg := config.LoadConfig()
		defSvc, hasDef := sonos.ResolveDefaultService(services, cfg.SonosDefaultService)
		var defPtr *sonos.MusicService
		if hasDef {
			defPtr = &defSvc
		}

		if services == nil {
			services = []sonos.MusicService{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"count":    len(services),
			"default":  defPtr,
			"services": services,
		})
	})

	mux.HandleFunc("/api/sonos/play-stream", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			IP    string `json:"ip"`
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if req.IP == "" || req.URL == "" {
			http.Error(w, "ip and url are required", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(req.IP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		u, err := url.Parse(strings.TrimSpace(req.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			http.Error(w, "invalid stream url: scheme must be http or https", http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		if err := client.PlayStream(req.URL, req.Title); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"action": "play_stream",
			"ip":     validIP,
			"url":    req.URL,
			"title":  req.Title,
		})
	}))

	mux.HandleFunc("/api/sonos/queue-add", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			IP       string `json:"ip"`
			URI      string `json:"uri"`
			Metadata string `json:"metadata"`
			AsNext   bool   `json:"as_next"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if req.IP == "" || req.URI == "" {
			http.Error(w, "ip and uri are required", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(req.IP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		client := sonos.NewClient(validIP)
		pos, err := client.AddURIToQueue(req.URI, req.Metadata, req.AsNext)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"status":         "ok",
			"action":         "queue_add",
			"ip":             validIP,
			"uri":            req.URI,
			"track_position": pos,
			"as_next":        req.AsNext,
		})
	}))

	mux.HandleFunc("/api/sonos/queue", func(w http.ResponseWriter, r *http.Request) {
		ip := r.URL.Query().Get("ip")
		if ip == "" {
			devices, _ := sonos.LoadCache()
			if len(devices) > 0 {
				ip = devices[0].IP
			}
		}
		if ip == "" {
			http.Error(w, "ip parameter required (no speakers in cache)", http.StatusBadRequest)
			return
		}
		validIP, err := validateDeviceIP(ip)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		start := 0
		if sStr := r.URL.Query().Get("start"); sStr != "" {
			if s, err := strconv.Atoi(sStr); err == nil && s >= 0 {
				start = s
			}
		}
		count := 20
		if cStr := r.URL.Query().Get("count"); cStr != "" {
			if c, err := strconv.Atoi(cStr); err == nil && c > 0 {
				count = c
			}
		}

		client := sonos.NewClient(validIP)
		qRes, err := client.GetQueue(start, count)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(qRes)
	})

	mux.HandleFunc("/api/security/cameras", func(w http.ResponseWriter, r *http.Request) {
		manager := discovery.NewManager()
		manager.AddProvider(&camera.DiscoveryProvider{})
		devices := manager.DiscoverAll(2 * time.Second)

		nicknames := config.LoadNicknames()
		results := make([]map[string]string, 0, len(devices))
		for _, d := range devices {
			name := d.Name
			if nick, ok := nicknames[d.IP]; ok {
				name = nick
			}
			results = append(results, map[string]string{
				"name": name,
				"ip":   d.IP,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	})

	mux.HandleFunc("/api/security/stream", handleSecurityStream)

	mux.HandleFunc("/api/sonos/art", func(w http.ResponseWriter, r *http.Request) {
		ip := r.URL.Query().Get("ip")
		rawPath := r.URL.Query().Get("path")
		targetURL, status, err := resolveArtTargetURL(ip, rawPath)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}

		artClient := &http.Client{
			Timeout: 5 * time.Second,
			// Prevent redirect-based SSRF bypassing resolveArtTargetURL.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		artReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
		if err != nil {
			http.Error(w, "invalid art url", http.StatusBadRequest)
			return
		}
		artReq.Header.Set("User-Agent", "homectl/1.0")
		resp, err := artClient.Do(artReq)
		if err != nil {
			fmt.Printf("Art Proxy Error: %v\n", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			fmt.Printf("Art Proxy Remote Status: %d\n", resp.StatusCode)
		}

		allowedHeaders := []string{"Content-Type", "Content-Length", "Cache-Control", "ETag", "Last-Modified"}
		for _, hk := range allowedHeaders {
			if val := resp.Header.Get(hk); val != "" {
				w.Header().Set(hk, val)
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, maxArtProxyBytes))
	})

	mux.HandleFunc("/api/cast/devices", func(w http.ResponseWriter, r *http.Request) {
		manager := discovery.NewManager()
		manager.AddProvider(&cast.DiscoveryProvider{})
		devices := manager.DiscoverAll(2 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(devices)
	})

	mux.HandleFunc("/api/cast/status", func(w http.ResponseWriter, r *http.Request) {
		validIP, err := validateDeviceIP(r.URL.Query().Get("ip"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		status, err := cast.GetStatus(validIP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(status)
	})

	mux.HandleFunc("/api/cast/control", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			IP     string  `json:"ip"`
			Action string  `json:"action"`
			Volume float64 `json:"volume"`
		}
		if !decodeJSONBody(w, r, &req) {
			return
		}
		validIP, err := validateDeviceIP(req.IP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		if err := cast.Control(validIP, req.Action, req.Volume); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	// --- Roborock Local Server Proxy & Fallback Routes ---
	resolveRRBase := func() string {
		if v := strings.TrimSpace(os.Getenv("HOMECTL_ROBOROCK_CONTROL_URL")); v != "" {
			return strings.TrimRight(v, "/")
		}
		cfg := config.LoadConfig()
		if cfg.Roborock != nil && strings.TrimSpace(cfg.Roborock.ControlAPIURL) != "" {
			return strings.TrimRight(strings.TrimSpace(cfg.Roborock.ControlAPIURL), "/")
		}
		return defaultRoborockControlURL
	}

	rrStorage := core.NewDirStorage(roborockStorageDir())
	rrCloudStore, _ := roborock.NewCloudDeviceStore(rrStorage)
	sharedLANFleet := roborock.NewLANFleet(rrCloudStore)
	getLANFleet := func() (*roborock.LANFleet, bool) {
		if sharedLANFleet == nil || sharedLANFleet.Store == nil {
			return nil, false
		}
		_ = sharedLANFleet.Store.Reload()
		if len(sharedLANFleet.Store.Devices()) == 0 {
			return nil, false
		}
		return sharedLANFleet, true
	}

	mux.HandleFunc("/api/roborock/devices", func(w http.ResponseWriter, r *http.Request) {
		var resp map[string]any
		if err := getRoborockControlJSON(r.Context(), resolveRRBase()+"/api/roborock/devices", &resp); err == nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		if fleet, ok := getLANFleet(); ok {
			devs := fleet.Snapshot(r.Context())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"count": len(devs), "devices": devs})
			return
		}
		storage := core.NewDirStorage(roborockStorageDir())
		ks, _ := roborock.NewKeyStore(storage, nil, nil)
		cs, _ := roborock.NewCredentialStore(storage)
		devs := roborock.NewTelemetryHub(10, "").Snapshot(cs, ks)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"count": len(devs), "devices": devs})
	})

	mux.HandleFunc("/api/roborock/status", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("id"))
		if target == "" {
			http.Error(w, "id is required", http.StatusBadRequest)
			return
		}
		var out map[string]any
		if err := getRoborockControlJSON(r.Context(), resolveRRBase()+"/api/roborock/status?id="+url.QueryEscape(target), &out); err != nil {
			fleet, ok := getLANFleet()
			if !ok {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			out, err = fleet.Status(r.Context(), target)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/api/roborock/rooms", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("id"))
		if target == "" {
			http.Error(w, "id is required", http.StatusBadRequest)
			return
		}
		var out map[string]any
		if err := getRoborockControlJSON(r.Context(), resolveRRBase()+"/api/roborock/rooms?id="+url.QueryEscape(target), &out); err != nil {
			fleet, ok := getLANFleet()
			if !ok {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			entries, raw, lanErr := fleet.Rooms(r.Context(), target)
			if lanErr != nil {
				http.Error(w, lanErr.Error(), http.StatusBadGateway)
				return
			}
			out = map[string]any{"id": target, "rooms": entries, "mapping": raw}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/api/roborock/camera", func(w http.ResponseWriter, r *http.Request) {
		u := resolveRRBase() + "/api/roborock/camera"
		if id := strings.TrimSpace(r.URL.Query().Get("id")); id != "" {
			u += "?id=" + url.QueryEscape(id)
		}
		var out map[string]any
		if err := getRoborockControlJSON(r.Context(), u, &out); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/api/roborock/events", func(w http.ResponseWriter, r *http.Request) {
		u := resolveRRBase() + "/api/roborock/events"
		if id := strings.TrimSpace(r.URL.Query().Get("id")); id != "" {
			u += "?id=" + url.QueryEscape(id)
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sseTransport := http.DefaultTransport.(*http.Transport).Clone()
		sseTransport.ResponseHeaderTimeout = 10 * time.Second
		resp, err := (&http.Client{Transport: sseTransport}).Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 4096)
		flusher, _ := w.(http.Flusher)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
				if flusher != nil {
					flusher.Flush()
				}
			}
			if readErr != nil {
				return
			}
		}
	})

	mux.HandleFunc("/api/roborock/control", requireLocalOrigin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var payload struct {
			ID        string `json:"id"`
			Action    string `json:"action"`
			Rooms     []int  `json:"rooms,omitempty"`
			Repeat    int    `json:"repeat,omitempty"`
			FanPower  int    `json:"fan_power,omitempty"`
			WaterMode int    `json:"water_mode,omitempty"`
			DryRun    bool   `json:"dry_run,omitempty"`
		}
		if !decodeJSONBody(w, r, &payload) {
			return
		}
		if strings.TrimSpace(payload.ID) == "" || strings.TrimSpace(payload.Action) == "" {
			http.Error(w, "id and action are required", http.StatusBadRequest)
			return
		}
		var out map[string]any
		if err := postRoborockControlJSON(r.Context(), resolveRRBase()+"/api/roborock/control", payload, &out); err != nil {
			fleet, ok := getLANFleet()
			if !ok {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			if payload.DryRun {
				out = map[string]any{"ok": true, "dry_run": true, "id": payload.ID, "action": payload.Action, "transport": "lan_tcp"}
			} else {
				res, lanErr := fleet.ControlWithOptions(r.Context(), payload.ID, payload.Action, roborock.ControlOptions{
					Rooms:     payload.Rooms,
					Repeat:    payload.Repeat,
					FanPower:  payload.FanPower,
					WaterMode: payload.WaterMode,
				})
				if lanErr != nil {
					http.Error(w, lanErr.Error(), http.StatusBadGateway)
					return
				}
				out = map[string]any{"ok": true, "id": payload.ID, "action": payload.Action, "transport": "lan_tcp", "result": res.Result}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	if uiHandler != nil {
		mux.Handle("/", uiHandler)
	}
	return mux
}

var (
	tailscaleIPv4CIDR = mustParseCIDR("100.64.0.0/10")
	tailscaleIPv6CIDR = mustParseCIDR("fd7a:115c:a1e0::/48")
)

func mustParseCIDR(cidr string) *net.IPNet {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(fmt.Sprintf("invalid CIDR %q: %v", cidr, err))
	}
	return ipnet
}

// IsTailscaleIP checks if an IP string belongs to Tailscale IPv4 (100.64.0.0/10) or IPv6 (fd7a:115c:a1e0::/48) ranges.
func IsTailscaleIP(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return tailscaleIPv4CIDR.Contains(ip) || tailscaleIPv6CIDR.Contains(ip)
}

// IsLoopbackHost checks if the host string refers to a local loopback interface (localhost, 127.0.0.1, ::1).
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ResolveAPIHost resolves the host address to bind the API server to according to strict precedence:
// 1. Explicit CLI flag (--host / -H)
// 2. HOMECTL_API_HOST environment variable
// 3. config.json "api_host" setting
// 4. Default fallback: "0.0.0.0"
func ResolveAPIHost(flagHost string) string {
	if trimmed := strings.TrimSpace(flagHost); trimmed != "" {
		return trimmed
	}
	if envHost := strings.TrimSpace(os.Getenv("HOMECTL_API_HOST")); envHost != "" {
		return envHost
	}
	cfg := config.LoadConfig()
	if cfgHost := strings.TrimSpace(cfg.APIHost); cfgHost != "" {
		return cfgHost
	}
	return "0.0.0.0"
}

func init() {
	rootCmd.AddCommand(serveCmd)
	serveCmd.Flags().StringP("host", "H", "", "Host/IP address to bind the server to (default: 0.0.0.0; supports 127.0.0.1, Tailscale 100.x.y.z)")
	serveCmd.Flags().IntP("port", "p", 8080, "Port to listen on")
	serveCmd.Flags().String("ui", "./ui/dist", "Directory to serve the UI from")
	serveCmd.Flags().Bool("debug", false, "Enable diagnostic debug endpoints (/api/debug/*)")
}
