package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ghchinoy/homectl/modules/sonos"
	"github.com/ghchinoy/homectl/pkg/config"
	"github.com/ghchinoy/homectl/pkg/version"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ClientInterface defines the operations required on a Sonos speaker.
type ClientInterface interface {
	GetVolume() (int, error)
	SetVolume(volume int) error
	GetTransportInfo() (sonos.TransportInfo, error)
	GetPositionInfo() (sonos.PositionInfo, error)
	GetMediaInfo() (sonos.MediaInfo, error)
	ParseTrackMetadata(xmlStr string) (sonos.TrackMetadata, error)
	GetCoordinatorIP() (string, error)
	GetZoneGroupState() (sonos.ZoneGroupState, error)
	BrowseFavorites() ([]sonos.Favorite, error)
	PlayFavorite(idOrTitle string) error
	PlayTrackOrFavorite(query string) (*sonos.PlayResult, error)
	PlayStream(streamURL, title string) error
	AddURIToQueue(uri, metadata string, asNext bool) (int, error)
	GetQueue(start, count int) (sonos.QueueResult, error)
	ListMusicServices() ([]sonos.MusicService, error)
	Play() error
	Pause() error
	Stop() error
	Next() error
	Previous() error
	SeekTrack(track int) error
	SeekTime(target string) error
	GetPlayMode() (sonos.PlayModeSettings, error)
	SetPlayMode(mode sonos.PlayMode) error
	SetShuffle(enabled bool) error
	SetRepeat(repeatMode string) error
	GetCrossfadeMode() (bool, error)
	SetCrossfadeMode(enabled bool) error
	RemoveTrackRangeFromQueue(start, count int) error
	RemoveAllTracksFromQueue() error
	ReorderTracksInQueue(startingIndex, numberOfTracks, insertBefore int) error
	Join(coordinatorRincon string) error
	LeaveGroup() error
}

// ClientFactory creates a ClientInterface for the specified IP.
type ClientFactory func(ip string) ClientInterface

// CacheLoader loads cached Sonos devices.
type CacheLoader func() ([]sonos.Device, error)

// CacheSaver saves discovered Sonos devices to cache.
type CacheSaver func(devices []sonos.Device) error

// Discoverer runs network discovery for Sonos devices.
type Discoverer func(timeout time.Duration) ([]sonos.Device, error)

// ServerConfig configures the Sonos MCP server.
type ServerConfig struct {
	ClientFactory ClientFactory
	CacheLoader   CacheLoader
	CacheSaver    CacheSaver
	Discoverer    Discoverer
}

// ServerOption configures ServerConfig.
type ServerOption func(*ServerConfig)

// WithClientFactory overrides the client factory for testing.
func WithClientFactory(f ClientFactory) ServerOption {
	return func(c *ServerConfig) {
		if f != nil {
			c.ClientFactory = f
		}
	}
}

// WithCacheLoader overrides cache loading.
func WithCacheLoader(l CacheLoader) ServerOption {
	return func(c *ServerConfig) {
		if l != nil {
			c.CacheLoader = l
		}
	}
}

// WithCacheSaver overrides cache saving.
func WithCacheSaver(s CacheSaver) ServerOption {
	return func(c *ServerConfig) {
		if s != nil {
			c.CacheSaver = s
		}
	}
}

// WithDiscoverer overrides discovery.
func WithDiscoverer(d Discoverer) ServerOption {
	return func(c *ServerConfig) {
		if d != nil {
			c.Discoverer = d
		}
	}
}

func defaultServerConfig() ServerConfig {
	discoverer := sonos.Discover
	if strings.TrimSpace(os.Getenv("HOMECTL_SONOS_DISABLE_DISCOVERY")) == "1" {
		discoverer = func(timeout time.Duration) ([]sonos.Device, error) {
			cached, err := sonos.LoadCache()
			if err != nil {
				return []sonos.Device{}, nil
			}
			return cached, nil
		}
	}
	return ServerConfig{
		ClientFactory: func(ip string) ClientInterface {
			return sonos.NewClient(ip)
		},
		CacheLoader: sonos.LoadCache,
		CacheSaver:  sonos.SaveCache,
		Discoverer:  discoverer,
	}
}

// --- Parameter Structs ---

// ListSpeakersParams defines parameters for sonos_list_speakers.
type ListSpeakersParams struct {
	Refresh bool `json:"refresh,omitempty" jsonschema:"Whether to actively scan the network via mDNS instead of using cached devices"`
}

// NowPlayingParams defines parameters for sonos_get_now_playing.
type NowPlayingParams struct {
	IP string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
}

// ControlParams defines parameters for sonos_control.
type ControlParams struct {
	IP     string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	Action string `json:"action" jsonschema:"Playback or grouping action: 'play', 'pause', 'stop', 'next', 'previous', 'seek_track', 'seek_time', 'join', 'leave', 'unjoin' (required)"`
	Track  int    `json:"track,omitempty" jsonschema:"1-based queue track number to jump to (required when action is 'seek_track')"`
	Target string `json:"target,omitempty" jsonschema:"Time offset for seek_time, or target speaker IP/room/Rincon for join action"`
}

// SetVolumeParams defines parameters for sonos_set_volume.
type SetVolumeParams struct {
	IP     string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	Volume int    `json:"volume,omitempty" jsonschema:"Target volume level between 0 and 100"`
	Delta  int    `json:"delta,omitempty" jsonschema:"Relative volume change (e.g. +5 or -10). Applied if volume is 0 or omitted."`
}

// ListFavoritesParams defines parameters for sonos_list_favorites.
type ListFavoritesParams struct {
	IP string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
}

// PlayFavoriteParams defines parameters for sonos_play_favorite.
type PlayFavoriteParams struct {
	IP         string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	FavoriteID string `json:"favorite_id" jsonschema:"ID or title of the favorite item to play (required)"`
}

// PlayStreamParams defines parameters for sonos_play_stream.
type PlayStreamParams struct {
	IP    string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	URL   string `json:"url" jsonschema:"HTTP or HTTPS audio stream URL (required)"`
	Title string `json:"title,omitempty" jsonschema:"Optional display title for the stream (defaults to URL host)"`
}

// AddToQueueParams defines parameters for sonos_add_to_queue.
type AddToQueueParams struct {
	IP       string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	URI      string `json:"uri" jsonschema:"Audio URI to enqueue (required)"`
	Metadata string `json:"metadata,omitempty" jsonschema:"Optional DIDL-Lite metadata for the enqueued item (required for cloud container URIs)"`
	AsNext   bool   `json:"as_next,omitempty" jsonschema:"If true, inserts track as next to play instead of appending to end of queue"`
}

// ListServicesParams defines parameters for sonos_list_services.
type ListServicesParams struct {
	IP string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
}

// GetQueueParams defines parameters for sonos_get_queue.
type GetQueueParams struct {
	IP    string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	Start int    `json:"start,omitempty" jsonschema:"0-based starting index for pagination (default 0)"`
	Count int    `json:"count,omitempty" jsonschema:"Maximum number of queue items to return (default 100)"`
}

// QueueEditParams defines parameters for sonos_queue_edit.
type QueueEditParams struct {
	IP           string `json:"ip" jsonschema:"IP address of the Sonos speaker (required)"`
	Action       string `json:"action" jsonschema:"Queue edit action: 'remove', 'clear', 'reorder', 'shuffle', 'repeat', 'crossfade' (required)"`
	Track        int    `json:"track,omitempty" jsonschema:"1-based track number in the queue (required for 'remove', starting track for 'reorder')"`
	Count        int    `json:"count,omitempty" jsonschema:"Number of tracks to remove or reorder (default 1)"`
	InsertBefore int    `json:"insert_before,omitempty" jsonschema:"1-based target track position to insert before (for 'reorder')"`
	AsNext       bool   `json:"as_next,omitempty" jsonschema:"If true, moves track(s) to play immediately after the currently playing track (for 'reorder')"`
	Enabled      *bool  `json:"enabled,omitempty" jsonschema:"Enable or disable state (used for 'shuffle', 'crossfade', and boolean 'repeat')"`
	RepeatMode   string `json:"repeat_mode,omitempty" jsonschema:"Repeat mode for 'repeat' action: 'off', 'all', or 'one'"`
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"If true, simulates the queue edit without sending network mutations"`
}

// ListFavoritesResult represents the structured, object-wrapped output of sonos_list_favorites.
type ListFavoritesResult struct {
	Count     int              `json:"count"`
	Favorites []sonos.Favorite `json:"favorites"`
}

// ListServicesResult represents the structured, object-wrapped output of sonos_list_services.
type ListServicesResult struct {
	Count    int                  `json:"count"`
	Default  *sonos.MusicService  `json:"default,omitempty"`
	Services []sonos.MusicService `json:"services"`
}

// ListSpeakersResult represents the structured, object-wrapped output of sonos_list_speakers.
type ListSpeakersResult struct {
	Count    int            `json:"count"`
	Speakers []sonos.Device `json:"speakers"`
}

// NowPlayingResult is the compact, token-optimized track status payload.
type NowPlayingResult struct {
	IP            string `json:"ip"`
	State         string `json:"state"`
	Volume        int    `json:"volume"`
	Title         string `json:"title,omitempty"`
	Artist        string `json:"artist,omitempty"`
	Album         string `json:"album,omitempty"`
	Duration      string `json:"duration,omitempty"`
	Progress      string `json:"progress,omitempty"`
	StreamContent string `json:"stream_content,omitempty"`
	PlayMode      string `json:"play_mode,omitempty"`
	Shuffle       bool   `json:"shuffle"`
	Repeat        string `json:"repeat,omitempty"`
	Crossfade     bool   `json:"crossfade"`
	// TrackURI is the raw transport URI. For a stereo-pair/group follower this is
	// an "x-rincon:<coordinator-rincon>" reference rather than real media.
	TrackURI string `json:"track_uri,omitempty"`
	// QueueLength is the total number of tracks currently in the playback queue.
	QueueLength int `json:"queue_length,omitempty"`
	// MediaURI is the active transport/container media URI.
	MediaURI string `json:"media_uri,omitempty"`
	// IsFollower is true when the queried speaker was a stereo-pair/group follower
	// whose transport merely mirrors the coordinator; in that case the reported
	// fields are resolved from CoordinatorIP.
	IsFollower bool `json:"is_follower,omitempty"`
	// CoordinatorIP is the IP of the group coordinator whose playback state is
	// authoritative. Populated (and playback re-queried from it) when IsFollower.
	CoordinatorIP string `json:"coordinator_ip,omitempty"`
}

// TopologyMember describes a single speaker within a zone group.
type TopologyMember struct {
	UUID          string `json:"uuid"`
	RoomName      string `json:"room_name"`
	IP            string `json:"ip,omitempty"`
	IsCoordinator bool   `json:"is_coordinator"`
	Invisible     bool   `json:"invisible,omitempty"`
}

// TopologyGroup describes a zone group (a standalone speaker, a stereo pair, or a
// multi-room group), identifying its coordinator and members.
type TopologyGroup struct {
	ID          string           `json:"id"`
	Coordinator string           `json:"coordinator_uuid"`
	IsPair      bool             `json:"is_pair"`
	Members     []TopologyMember `json:"members"`
}

// TopologyResult is the object-wrapped output of sonos_get_topology.
type TopologyResult struct {
	Count  int             `json:"count"`
	Groups []TopologyGroup `json:"groups"`
}

// locationToIP extracts the host (preserving non-1400 ports for local mocks/proxies)
// from a Sonos device Location URL (e.g. "http://192.168.1.100:1400/xml/device_description.xml" -> "192.168.1.100").
func locationToIP(loc string) string {
	if u, err := url.Parse(loc); err == nil && u.Hostname() != "" {
		if u.Port() != "" && u.Port() != "1400" {
			return u.Host
		}
		return u.Hostname()
	}
	loc = strings.TrimPrefix(loc, "http://")
	loc = strings.TrimPrefix(loc, "https://")
	if idx := strings.Index(loc, ":"); idx != -1 {
		return loc[:idx]
	}
	if idx := strings.Index(loc, "/"); idx != -1 {
		return loc[:idx]
	}
	return loc
}

// findDeviceByTarget searches a list of cached devices by IP, room name, or Rincon ID.
func findDeviceByTarget(devices []sonos.Device, target string) (sonos.Device, bool) {
	trimmed := strings.TrimSpace(target)
	for _, d := range devices {
		if strings.EqualFold(d.IP, trimmed) || strings.EqualFold(d.Name, trimmed) || strings.EqualFold(d.RinconID, trimmed) {
			return sonos.NormalizeDevice(d), true
		}
	}
	return sonos.Device{}, false
}

// checkRenderer verifies that the target device at ip is an audio renderer and not a bridge or dock.
func checkRenderer(cfg ServerConfig, ip string) error {
	if cfg.CacheLoader == nil {
		return nil
	}
	cached, err := cfg.CacheLoader()
	if err != nil || len(cached) == 0 {
		return nil
	}
	if d, found := findDeviceByTarget(cached, ip); found && !d.IsRenderer {
		return fmt.Errorf("device %q (%s) is a non-rendering device and does not support audio playback", ip, d.ModelName)
	}
	return nil
}

// schemaWithEnums infers the JSON Schema for parameter struct T and attaches explicit
// enum value lists to the specified property names so MCP clients can introspect allowed values.
func schemaWithEnums[T any](enums map[string][]any) *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		return nil
	}
	for prop, vals := range enums {
		if ps, ok := s.Properties[prop]; ok && ps != nil {
			ps.Enum = vals
		}
	}
	return s
}

// refreshCachedIPsFromTopology updates stale IP addresses in sonos_cache.json for any
// cached devices whose RinconID matches a live member in the resolved zone group topology.
// This prevents repeated fallback timeouts after DHCP leases change.
func refreshCachedIPsFromTopology(cfg ServerConfig, groups []TopologyGroup) int {
	if cfg.CacheLoader == nil || cfg.CacheSaver == nil || len(groups) == 0 {
		return 0
	}
	liveIPByRincon := make(map[string]string)
	for _, g := range groups {
		for _, m := range g.Members {
			uuid := strings.ToUpper(strings.TrimSpace(m.UUID))
			ip := strings.TrimSpace(m.IP)
			if uuid != "" && ip != "" {
				liveIPByRincon[uuid] = ip
			}
		}
	}
	if len(liveIPByRincon) == 0 {
		return 0
	}

	cached, err := cfg.CacheLoader()
	if err != nil || len(cached) == 0 {
		return 0
	}

	updated := 0
	for i := range cached {
		uuid := strings.ToUpper(strings.TrimSpace(cached[i].RinconID))
		if uuid == "" {
			continue
		}
		if liveIP, ok := liveIPByRincon[uuid]; ok && liveIP != cached[i].IP {
			cached[i].IP = liveIP
			updated++
		}
	}
	if updated > 0 {
		_ = cfg.CacheSaver(cached)
	}
	return updated
}

// CreateMCPServer constructs and registers all Sonos tools on an MCP server.
func CreateMCPServer(opts ...ServerOption) *mcp.Server {
	cfg := defaultServerConfig()
	for _, opt := range opts {
		opt(&cfg)
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "homectl-sonos",
		Version: version.Version,
	}, nil)

	boolPtr := func(b bool) *bool { return &b }

	// Tool 1: sonos_list_speakers (Read-Only)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_list_speakers",
		Description: "Lists all discovered Sonos speakers on the network, returning IP, room name, Rincon ID, model, generation (S1/S2), and renderer status (bridges have is_renderer=false).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args ListSpeakersParams) (*mcp.CallToolResult, any, error) {
		var speakers []sonos.Device
		var err error

		if !args.Refresh {
			speakers, _ = cfg.CacheLoader()
			speakers = sonos.NormalizeDevices(speakers)
		}

		if len(speakers) == 0 || args.Refresh {
			speakers, err = cfg.Discoverer(3 * time.Second)
			if err != nil {
				return nil, nil, fmt.Errorf("discovery failed: %w", err)
			}
			speakers = sonos.NormalizeDevices(speakers)
			if len(speakers) > 0 {
				_ = cfg.CacheSaver(speakers)
			}
		}

		if speakers == nil {
			speakers = []sonos.Device{}
		}

		res := ListSpeakersResult{
			Count:    len(speakers),
			Speakers: speakers,
		}

		jsonData, err := json.Marshal(res)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode speakers: %w", err)
		}

		summaryText := fmt.Sprintf("Found %d Sonos speaker(s)", len(speakers))
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summaryText},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, res, nil
	})

	// Tool 2: sonos_get_now_playing (Read-Only, compact JSON)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_get_now_playing",
		Description: "Retrieves the current playback state, track metadata, progress, and volume for a Sonos speaker as compact JSON. Automatically resolves stereo-pair/group followers to their coordinator so playback state is authoritative (see is_follower/coordinator_ip in the result).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args NowPlayingParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}

		targetIP := args.IP
		client := cfg.ClientFactory(targetIP)

		pos, _ := client.GetPositionInfo()

		// Stereo-pair / group followers report their transport as PLAYING with an
		// "x-rincon:<coordinator-rincon>" TrackURI and no real metadata. Redirect
		// to the coordinator so we report authoritative playback state instead of a
		// false-positive "PLAYING with no track". See control-84r.
		isFollower := false
		coordinatorIP := ""
		if strings.HasPrefix(pos.TrackURI, "x-rincon:") {
			if coord, err := client.GetCoordinatorIP(); err == nil && coord != "" && coord != targetIP {
				isFollower = true
				coordinatorIP = coord
				targetIP = coord
				client = cfg.ClientFactory(targetIP)
				pos, _ = client.GetPositionInfo()
			}
		}

		transport, _ := client.GetTransportInfo()
		vol, _ := client.GetVolume()
		meta, _ := client.ParseTrackMetadata(pos.TrackMetaData)
		media, _ := client.GetMediaInfo()
		playMode, _ := client.GetPlayMode()
		crossfade, _ := client.GetCrossfadeMode()

		res := NowPlayingResult{
			IP:            targetIP,
			State:         transport.CurrentTransportState,
			Volume:        vol,
			Title:         meta.Title,
			Artist:        meta.Artist,
			Album:         meta.Album,
			Duration:      pos.TrackDuration,
			Progress:      pos.RelTime,
			StreamContent: meta.StreamContent,
			PlayMode:      string(playMode.Mode),
			Shuffle:       playMode.Shuffle,
			Repeat:        playMode.RepeatMode,
			Crossfade:     crossfade,
			TrackURI:      pos.TrackURI,
			QueueLength:   media.NrTracks,
			MediaURI:      media.CurrentURI,
			IsFollower:    isFollower,
			CoordinatorIP: coordinatorIP,
		}

		jsonData, err := json.Marshal(res)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode now-playing data: %w", err)
		}

		summary := fmt.Sprintf("[%s] %s - %s (%s)", res.State, res.Artist, res.Title, res.Progress)
		if res.Title == "" && res.StreamContent != "" {
			summary = fmt.Sprintf("[%s] Stream: %s", res.State, res.StreamContent)
		} else if res.Title == "" {
			summary = fmt.Sprintf("[%s] No track loaded", res.State)
		}
		if res.QueueLength > 0 {
			summary += fmt.Sprintf(" [Queue: %d tracks]", res.QueueLength)
		}
		if res.PlayMode != "" && res.PlayMode != "NORMAL" {
			summary += fmt.Sprintf(" [Mode: %s]", res.PlayMode)
		}
		if res.Crossfade {
			summary += " [Crossfade: on]"
		}
		if res.IsFollower {
			summary = fmt.Sprintf("%s (resolved from stereo-pair/group coordinator %s)", summary, res.CoordinatorIP)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, res, nil
	})

	// Tool 3: sonos_get_topology (Read-Only) — exposes group/stereo-pair structure
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_get_topology",
		Description: "Returns the Sonos zone-group topology (standalone speakers, stereo pairs, and multi-room groups), identifying the coordinator and members of each group. Use this to understand which speaker is authoritative before controlling playback.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args NowPlayingParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required (any speaker on the household)")
		}

		client := cfg.ClientFactory(args.IP)
		state, err := client.GetZoneGroupState()
		resolvedIP := args.IP
		if err != nil {
			// Fallback: If the provided IP timed out or is unreachable (e.g. Move/Roam sleeping on battery),
			// iterate across other cached speakers from CacheLoader() before failing.
			if cached, cacheErr := cfg.CacheLoader(); cacheErr == nil && len(cached) > 0 {
				for _, dev := range cached {
					if dev.IP != "" && dev.IP != args.IP {
						altClient := cfg.ClientFactory(dev.IP)
						if altState, altErr := altClient.GetZoneGroupState(); altErr == nil {
							state = altState
							resolvedIP = dev.IP
							err = nil
							break
						}
					}
				}
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read zone group state from %s (and cached fallbacks): %w", args.IP, err)
		}

		result := TopologyResult{
			Groups: []TopologyGroup{},
		}
		for _, g := range state.Groups {
			group := TopologyGroup{
				ID:          g.ID,
				Coordinator: g.Coordinator,
				Members:     []TopologyMember{},
			}
			for _, m := range g.Members {
				group.Members = append(group.Members, TopologyMember{
					UUID:          m.UUID,
					RoomName:      m.RoomName,
					IP:            locationToIP(m.Location),
					IsCoordinator: m.UUID == g.Coordinator,
					Invisible:     m.Invisible,
				})
			}
			// A stereo pair presents as a single group of exactly two bonded members.
			group.IsPair = len(group.Members) == 2
			result.Groups = append(result.Groups, group)
		}
		result.Count = len(result.Groups)

		// Persist any DHCP IP updates discovered in the live household topology.
		refreshCachedIPsFromTopology(cfg, result.Groups)

		jsonData, err := json.Marshal(result)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode topology: %w", err)
		}

		summary := fmt.Sprintf("Found %d Sonos zone group(s)", result.Count)
		if resolvedIP != args.IP {
			summary = fmt.Sprintf("%s (resolved via cached fallback %s)", summary, resolvedIP)
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, result, nil
	})

	// Tool 4: sonos_control (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_control",
		Description: "Controls playback and grouping on a Sonos speaker: 'play', 'pause', 'stop', 'next', 'previous', 'seek_track' (jump to track number), 'seek_time' (seek offset), 'join' (join group of target speaker), 'leave' / 'unjoin' (ungroup into standalone).",
		InputSchema: schemaWithEnums[ControlParams](map[string][]any{
			"action": {"play", "pause", "stop", "next", "previous", "prev", "seek_track", "seek_time", "join", "leave", "unjoin"},
		}),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args ControlParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		action := strings.TrimSpace(strings.ToLower(args.Action))
		if action == "" {
			return nil, nil, fmt.Errorf("action parameter is required ('play', 'pause', 'stop', 'next', 'previous', 'seek_track', 'seek_time', 'join', 'leave', 'unjoin')")
		}

		if err := checkRenderer(cfg, args.IP); err != nil {
			return nil, nil, err
		}

		client := cfg.ClientFactory(args.IP)
		var err error

		switch action {
		case "play":
			err = client.Play()
		case "pause":
			err = client.Pause()
		case "stop":
			err = client.Stop()
		case "next":
			err = client.Next()
		case "prev", "previous":
			err = client.Previous()
		case "seek_track":
			if args.Track < 1 {
				return nil, nil, fmt.Errorf("track parameter must be >= 1 for seek_track action")
			}
			err = client.SeekTrack(args.Track)
		case "seek_time":
			if strings.TrimSpace(args.Target) == "" {
				return nil, nil, fmt.Errorf("target parameter (e.g. '0:01:30' or '1:45') is required for seek_time action")
			}
			err = client.SeekTime(args.Target)
		case "join":
			targetParam := strings.TrimSpace(args.Target)
			if targetParam == "" {
				return nil, nil, fmt.Errorf("target parameter (IP, room name, or Rincon ID) is required for join action")
			}
			var cached []sonos.Device
			if cfg.CacheLoader != nil {
				cached, _ = cfg.CacheLoader()
			}
			devA, foundA := findDeviceByTarget(cached, args.IP)
			devB, foundB := findDeviceByTarget(cached, targetParam)

			if foundA && !devA.IsRenderer {
				return nil, nil, fmt.Errorf("device %q (%s) is a non-rendering device and cannot join a group", args.IP, devA.ModelName)
			}
			if foundB && !devB.IsRenderer {
				return nil, nil, fmt.Errorf("target device %q (%s) is a non-rendering device and cannot be joined", targetParam, devB.ModelName)
			}
			if foundA && foundB && devA.Generation != "" && devB.Generation != "" && devA.Generation != devB.Generation {
				return nil, nil, fmt.Errorf("cannot group S1 speaker %q with S2 speaker %q: Sonos S1 and S2 systems operate as separate households", devA.Name, devB.Name)
			}

			targetRincon := targetParam
			if foundB && devB.RinconID != "" {
				targetRincon = devB.RinconID
			}
			err = client.Join(targetRincon)
		case "leave", "unjoin":
			err = client.LeaveGroup()
		default:
			return nil, nil, fmt.Errorf("unknown action %q (supported: 'play', 'pause', 'stop', 'next', 'previous', 'seek_track', 'seek_time', 'join', 'leave', 'unjoin')", action)
		}

		if err != nil {
			return nil, nil, fmt.Errorf("failed to execute %s on %s: %w", action, args.IP, err)
		}

		msg := fmt.Sprintf("Successfully executed %q on Sonos speaker at %s", action, args.IP)
		outPayload := map[string]any{"status": "ok", "action": action, "ip": args.IP}
		if action == "seek_track" {
			msg = fmt.Sprintf("Successfully jumped to track %d on Sonos speaker at %s", args.Track, args.IP)
			outPayload["track"] = args.Track
		} else if action == "seek_time" {
			msg = fmt.Sprintf("Successfully sought to %s on Sonos speaker at %s", args.Target, args.IP)
			outPayload["target"] = args.Target
		} else if action == "join" {
			msg = fmt.Sprintf("Successfully joined speaker at %s to group %s", args.IP, args.Target)
			outPayload["target"] = args.Target
		} else if action == "leave" || action == "unjoin" {
			msg = fmt.Sprintf("Successfully unjoined speaker at %s into a standalone group", args.IP)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: msg},
			},
		}, outPayload, nil
	})

	// Tool 5: sonos_set_volume (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_set_volume",
		Description: "Sets the volume of a Sonos speaker (0-100) or applies a relative delta (e.g. +5, -10). Safety: require explicit user confirmation above 60; never exceed 80 under normal operation.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args SetVolumeParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		if err := checkRenderer(cfg, args.IP); err != nil {
			return nil, nil, err
		}

		client := cfg.ClientFactory(args.IP)
		targetVol := args.Volume

		prevVol, _ := client.GetVolume()

		if args.Delta != 0 || (args.Volume == 0 && args.Delta != 0) {
			targetVol = prevVol + args.Delta
		}

		if targetVol < 0 {
			targetVol = 0
		} else if targetVol > 100 {
			targetVol = 100
		}

		if err := client.SetVolume(targetVol); err != nil {
			return nil, nil, fmt.Errorf("failed to set volume on %s: %w", args.IP, err)
		}

		msg := fmt.Sprintf("Adjusted volume on %s: %d%% -> %d%%", args.IP, prevVol, targetVol)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: msg},
			},
		}, map[string]any{"status": "ok", "ip": args.IP, "previous_volume": prevVol, "volume": targetVol}, nil
	})

	// Tool 6: sonos_list_favorites (Read-Only)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_list_favorites",
		Description: "Lists all pinned Sonos favorites (playlists, albums, radio stations) on the speaker with ID, title, type, and description.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args ListFavoritesParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}

		client := cfg.ClientFactory(args.IP)
		favs, err := client.BrowseFavorites()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to browse favorites on %s: %w", args.IP, err)
		}

		if favs == nil {
			favs = []sonos.Favorite{}
		}

		res := ListFavoritesResult{
			Count:     len(favs),
			Favorites: favs,
		}

		jsonData, err := json.Marshal(res)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode favorites: %w", err)
		}

		summary := fmt.Sprintf("Found %d Sonos favorite(s) on %s", len(favs), args.IP)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, res, nil
	})

	// Tool 7: sonos_play_favorite (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_play_favorite",
		Description: "Starts playback of a pinned Sonos favorite item by its ID or title on the specified speaker (with automatic coordinator resolution).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args PlayFavoriteParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		if strings.TrimSpace(args.FavoriteID) == "" {
			return nil, nil, fmt.Errorf("favorite_id parameter is required")
		}
		if err := checkRenderer(cfg, args.IP); err != nil {
			return nil, nil, err
		}

		client := cfg.ClientFactory(args.IP)
		res, err := client.PlayTrackOrFavorite(args.FavoriteID)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to play %q on %s: %w", args.FavoriteID, args.IP, err)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: res.Message},
			},
		}, map[string]any{"status": "ok", "action": "play_favorite", "ip": args.IP, "favorite_id": args.FavoriteID, "source": res.Source, "title": res.Title}, nil
	})

	// Tool 8: sonos_play_stream (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_play_stream",
		Description: "Plays an arbitrary HTTP or HTTPS audio stream (e.g. internet radio or audio podcast) on the specified speaker with automatic coordinator resolution.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args PlayStreamParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		if strings.TrimSpace(args.URL) == "" {
			return nil, nil, fmt.Errorf("url parameter is required")
		}
		if err := checkRenderer(cfg, args.IP); err != nil {
			return nil, nil, err
		}

		u, err := url.Parse(strings.TrimSpace(args.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, nil, fmt.Errorf("invalid stream URL %q: scheme must be http or https", args.URL)
		}

		title := args.Title
		if title == "" {
			title = u.Host
			if title == "" {
				title = "Audio Stream"
			}
		}

		client := cfg.ClientFactory(args.IP)
		if err := client.PlayStream(args.URL, title); err != nil {
			return nil, nil, fmt.Errorf("failed to play stream on %s: %w", args.IP, err)
		}

		msg := fmt.Sprintf("Successfully started stream %q (%s) on %s", title, args.URL, args.IP)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: msg},
			},
		}, map[string]string{"status": "ok", "action": "play_stream", "ip": args.IP, "url": args.URL, "title": title}, nil
	})

	// Tool 9: sonos_add_to_queue (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_add_to_queue",
		Description: "Adds an audio URI to the Sonos playback queue (optionally as next track) on the group coordinator.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args AddToQueueParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		if strings.TrimSpace(args.URI) == "" {
			return nil, nil, fmt.Errorf("uri parameter is required")
		}
		if err := checkRenderer(cfg, args.IP); err != nil {
			return nil, nil, err
		}

		client := cfg.ClientFactory(args.IP)
		pos, err := client.AddURIToQueue(args.URI, args.Metadata, args.AsNext)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to add URI to queue on %s: %w", args.IP, err)
		}

		msg := fmt.Sprintf("Successfully added URI to queue at track position %d on %s", pos, args.IP)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: msg},
			},
		}, map[string]any{"status": "ok", "action": "add_to_queue", "ip": args.IP, "uri": args.URI, "track_position": pos, "as_next": args.AsNext}, nil
	})

	// Tool 10: sonos_list_services (Read-Only)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_list_services",
		Description: "Lists all registered music streaming services (Spotify, Apple Music, YouTube Music, etc.) available on the Sonos speaker catalog, noting the configured default.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args ListServicesParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}

		client := cfg.ClientFactory(args.IP)
		services, err := client.ListMusicServices()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to list music services on %s: %w", args.IP, err)
		}

		appCfg := config.LoadConfig()
		defSvc, hasDef := sonos.ResolveDefaultService(services, appCfg.SonosDefaultService)
		var defPtr *sonos.MusicService
		if hasDef {
			defPtr = &defSvc
		}

		if services == nil {
			services = []sonos.MusicService{}
		}

		res := ListServicesResult{
			Count:    len(services),
			Default:  defPtr,
			Services: services,
		}

		jsonData, err := json.Marshal(res)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode music services: %w", err)
		}

		summary := fmt.Sprintf("Found %d music service(s) on %s", len(services), args.IP)
		if hasDef {
			summary += fmt.Sprintf(" (default: %s)", defSvc.Name)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, res, nil
	})

	// Tool 11: sonos_get_queue (Read-Only)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_get_queue",
		Description: "Inspects tracks in the Sonos playback queue on the speaker with track titles, artists, albums, durations, and positions, supporting pagination.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args GetQueueParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}

		client := cfg.ClientFactory(args.IP)
		res, err := client.GetQueue(args.Start, args.Count)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to get queue on %s: %w", args.IP, err)
		}
		if res.Items == nil {
			res.Items = []sonos.QueueItem{}
		}

		jsonData, err := json.Marshal(res)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to encode queue result: %w", err)
		}

		summary := fmt.Sprintf("Sonos queue on %s: showing %d of %d track(s) (start: %d)",
			args.IP, res.Returned, res.TotalMatches, res.StartIndex)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
				&mcp.TextContent{Text: string(jsonData)},
			},
		}, res, nil
	})

	// Tool 12: sonos_queue_edit (Mutating)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sonos_queue_edit",
		Description: "Edits the local playback queue on a Sonos speaker: 'remove' (delete track range), 'clear' (wipe entire queue), 'reorder' (move track range or bump to play next), and queue playback settings: 'shuffle' (enable/disable), 'repeat' (mode 'off'|'all'|'one'), 'crossfade' (enable/disable).",
		InputSchema: schemaWithEnums[QueueEditParams](map[string][]any{
			"action":      {"remove", "clear", "reorder", "shuffle", "repeat", "crossfade"},
			"repeat_mode": {"off", "all", "one"},
		}),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args QueueEditParams) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.IP) == "" {
			return nil, nil, fmt.Errorf("ip parameter is required")
		}
		action := strings.TrimSpace(strings.ToLower(args.Action))
		if action == "" {
			return nil, nil, fmt.Errorf("action parameter is required ('remove', 'clear', 'reorder', 'shuffle', 'repeat', 'crossfade')")
		}

		client := cfg.ClientFactory(args.IP)
		count := args.Count
		if count < 1 {
			count = 1
		}

		outPayload := map[string]any{"status": "ok", "action": action, "ip": args.IP}
		if args.DryRun {
			outPayload["dry_run"] = true
			dryMsg := fmt.Sprintf("[DRY-RUN] Would execute queue action %q on %s", action, args.IP)
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: dryMsg},
				},
			}, outPayload, nil
		}

		var msg string

		switch action {
		case "remove":
			if args.Track < 1 {
				return nil, nil, fmt.Errorf("track parameter must be >= 1 for remove action")
			}
			if err := client.RemoveTrackRangeFromQueue(args.Track, count); err != nil {
				return nil, nil, fmt.Errorf("failed to remove track(s) from queue on %s: %w", args.IP, err)
			}
			msg = fmt.Sprintf("Successfully removed %d track(s) starting at position %d from queue on %s", count, args.Track, args.IP)
			outPayload["track"] = args.Track
			outPayload["count"] = count

		case "clear":
			if err := client.RemoveAllTracksFromQueue(); err != nil {
				return nil, nil, fmt.Errorf("failed to clear queue on %s: %w", args.IP, err)
			}
			msg = fmt.Sprintf("Successfully cleared all tracks from queue on %s", args.IP)

		case "reorder":
			if args.Track < 1 {
				return nil, nil, fmt.Errorf("track parameter must be >= 1 for reorder action")
			}
			insertBefore := args.InsertBefore
			if args.AsNext {
				pos, err := client.GetPositionInfo()
				if err != nil {
					return nil, nil, fmt.Errorf("failed to resolve current track position for as_next on %s: %w", args.IP, err)
				}
				insertBefore = pos.Track + 1
			} else if insertBefore < 1 {
				return nil, nil, fmt.Errorf("either insert_before (>= 1) or as_next: true must be specified for reorder action")
			}

			if err := client.ReorderTracksInQueue(args.Track, count, insertBefore); err != nil {
				return nil, nil, fmt.Errorf("failed to reorder queue on %s: %w", args.IP, err)
			}
			msg = fmt.Sprintf("Successfully moved %d track(s) from position %d to before position %d on %s", count, args.Track, insertBefore, args.IP)
			if args.AsNext {
				msg = fmt.Sprintf("Successfully moved %d track(s) from position %d to play next (inserted before track %d) on %s", count, args.Track, insertBefore, args.IP)
			}
			outPayload["track"] = args.Track
			outPayload["count"] = count
			outPayload["insert_before"] = insertBefore

		case "shuffle":
			if args.Enabled == nil {
				return nil, nil, fmt.Errorf("enabled parameter (true/false) is required for shuffle action")
			}
			if err := client.SetShuffle(*args.Enabled); err != nil {
				return nil, nil, fmt.Errorf("failed to set shuffle on %s: %w", args.IP, err)
			}
			stateStr := "disabled"
			if *args.Enabled {
				stateStr = "enabled"
			}
			msg = fmt.Sprintf("Successfully %s shuffle on Sonos speaker at %s", stateStr, args.IP)
			outPayload["shuffle"] = *args.Enabled

		case "repeat":
			mode := strings.TrimSpace(strings.ToLower(args.RepeatMode))
			if mode == "" {
				if args.Enabled == nil {
					return nil, nil, fmt.Errorf("repeat_mode ('off', 'all', 'one') or enabled (true/false) is required for repeat action")
				}
				mode = "off"
				if *args.Enabled {
					mode = "all"
				}
			}
			if mode != "off" && mode != "all" && mode != "one" {
				return nil, nil, fmt.Errorf("invalid repeat_mode %q: expected 'off', 'all', or 'one'", mode)
			}
			if err := client.SetRepeat(mode); err != nil {
				return nil, nil, fmt.Errorf("failed to set repeat on %s: %w", args.IP, err)
			}
			msg = fmt.Sprintf("Successfully set repeat mode to %q on Sonos speaker at %s", mode, args.IP)
			outPayload["repeat_mode"] = mode

		case "crossfade":
			if args.Enabled == nil {
				return nil, nil, fmt.Errorf("enabled parameter (true/false) is required for crossfade action")
			}
			if err := client.SetCrossfadeMode(*args.Enabled); err != nil {
				return nil, nil, fmt.Errorf("failed to set crossfade on %s: %w", args.IP, err)
			}
			stateStr := "disabled"
			if *args.Enabled {
				stateStr = "enabled"
			}
			msg = fmt.Sprintf("Successfully %s crossfade on Sonos speaker at %s", stateStr, args.IP)
			outPayload["crossfade"] = *args.Enabled

		default:
			return nil, nil, fmt.Errorf("unknown action %q (supported: 'remove', 'clear', 'reorder', 'shuffle', 'repeat', 'crossfade')", action)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: msg},
			},
		}, outPayload, nil
	})

	return server
}
