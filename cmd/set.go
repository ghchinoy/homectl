package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ghchinoy/homectl/pkg/config"
	"github.com/spf13/cobra"
)

var setCmd = &cobra.Command{
	Use:   "set",
	Short: "Set dimming levels for Lutron zones",
	Long:  `Adjusts the brightness level (0-100) for an individual Lutron zone or all controllable zones on the bridge.`,
}

var setLevelCmd = &cobra.Command{
	Use:   "level [zone_href] [0-100]",
	Short: "Set the dimming level of a specific Lutron zone",
	Long:  `Sets the dimming level (0-100) for a single Lutron zone identified by its LEAP HREF (e.g. /zone/1). Supports --dry-run and --json.`,
	Example: `  # Set zone /zone/1 to 50% brightness
  homectl lutron set level /zone/1 50

  # Preview setting /zone/1 to 0% as JSON without mutating state
  homectl lutron set level /zone/1 0 --dry-run --json`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		zoneHref := args[0]
		level, err := strconv.ParseFloat(args[1], 64)
		if err != nil {
			return fmt.Errorf("invalid level %q: %w", args[1], err)
		}
		if level < 0 || level > 100 {
			return fmt.Errorf("level must be between 0 and 100, got %.0f", level)
		}

		if isDryRun(cmd) {
			if isJSON(cmd) {
				return json.NewEncoder(os.Stdout).Encode(DryRunResult{
					DryRun:  true,
					Command: "set level",
					Planned: map[string]any{"zone_href": zoneHref, "level": level},
					Message: fmt.Sprintf("[DRY-RUN] Would set %s to %.0f%%", zoneHref, level),
				})
			}
			fmt.Printf("[DRY-RUN] Simulating: Would set %s to %.0f%% (no changes made)\n", zoneHref, level)
			return nil
		}

		client, err := getClient(cmd)
		if err != nil {
			return err
		}
		defer client.Close()

		if !isJSON(cmd) {
			fmt.Printf("Setting %s to %.0f%%...\n", zoneHref, level)
		}
		if err := client.SetLevel(zoneHref, level); err != nil {
			return fmt.Errorf("set level: %w", err)
		}
		if isJSON(cmd) {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"status":    "ok",
				"action":    "set_level",
				"zone_href": zoneHref,
				"level":     level,
			})
		}
		fmt.Println("Success!")
		return nil
	},
}

var setAllCmd = &cobra.Command{
	Use:   "all [0-100]",
	Short: "Set the dimming level for all Lutron lights",
	Long:  `Sets the dimming level (0-100) across all controllable Lutron lighting zones on the bridge. Supports --dry-run and --json.`,
	Example: `  # Turn off all Lutron lights
  homectl lutron set all 0

  # Simulate setting all lights to 75% in JSON mode
  homectl lutron set all 75 --dry-run --json`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		level, err := strconv.ParseFloat(args[0], 64)
		if err != nil {
			return fmt.Errorf("invalid level %q: %w", args[0], err)
		}
		if level < 0 || level > 100 {
			return fmt.Errorf("level must be between 0 and 100, got %.0f", level)
		}

		if isDryRun(cmd) {
			if isJSON(cmd) {
				return json.NewEncoder(os.Stdout).Encode(DryRunResult{
					DryRun:  true,
					Command: "set all",
					Planned: map[string]any{"level": level},
					Message: fmt.Sprintf("[DRY-RUN] Would set all lights to %.0f%%", level),
				})
			}
			fmt.Printf("[DRY-RUN] Simulating: Would set all lights to %.0f%% (no changes made)\n", level)
			return nil
		}

		client, err := getClient(cmd)
		if err != nil {
			return err
		}
		defer client.Close()

		if !isJSON(cmd) {
			fmt.Printf("Setting all lights to %.0f%%...\n", level)
		}
		if err := client.SetAllLevels(level); err != nil {
			return fmt.Errorf("set all levels: %w", err)
		}
		if isJSON(cmd) {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"status": "ok",
				"action": "set_all",
				"level":  level,
			})
		}
		fmt.Println("Success!")
		return nil
	},
}

var setGroupCmd = &cobra.Command{
	Use:   "group [group_id_or_name] [0-100]",
	Short: "Set the dimming level for a configured Lutron light group",
	Long:  `Sets the dimming level (0-100) for all member zones in a named Lutron light group configured in config.json. Supports --dry-run and --json.`,
	Example: `  # Set the media-room group to 40%
  homectl lutron set group media-room 40

  # Preview turning off a light group as JSON without mutating state
  homectl lutron set group media-room 0 --dry-run --json`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		groupKey := strings.TrimSpace(args[0])
		level, err := strconv.ParseFloat(args[1], 64)
		if err != nil {
			return fmt.Errorf("invalid level %q: %w", args[1], err)
		}
		if level < 0 || level > 100 {
			return fmt.Errorf("level must be between 0 and 100, got %.0f", level)
		}

		cfg := config.LoadConfig()
		group, ok := cfg.FindLutronGroup(groupKey)
		if !ok {
			return fmt.Errorf("lutron group %q not found in config.json", groupKey)
		}
		if len(group.Zones) == 0 {
			return fmt.Errorf("lutron group %q has no configured zones", group.ID)
		}

		if isDryRun(cmd) {
			if isJSON(cmd) {
				return json.NewEncoder(os.Stdout).Encode(DryRunResult{
					DryRun:  true,
					Command: "set group",
					Planned: map[string]any{"id": group.ID, "name": group.Name, "zones": group.Zones, "level": level},
					Message: fmt.Sprintf("[DRY-RUN] Would set group %q (%d zones) to %.0f%%", group.Name, len(group.Zones), level),
				})
			}
			fmt.Printf("[DRY-RUN] Simulating: Would set group %q (%s) to %.0f%% (no changes made)\n", group.Name, strings.Join(group.Zones, ", "), level)
			return nil
		}

		client, err := getClient(cmd)
		if err != nil {
			return err
		}
		defer client.Close()

		if !isJSON(cmd) {
			fmt.Printf("Setting group %q (%d zones) to %.0f%%...\n", group.Name, len(group.Zones), level)
		}
		var errs []string
		for _, z := range group.Zones {
			if err := client.SetLevel(z, level); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", z, err))
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("set group %q: %s", group.ID, strings.Join(errs, "; "))
		}
		if isJSON(cmd) {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"status": "ok",
				"action": "set_group",
				"id":     group.ID,
				"name":   group.Name,
				"zones":  group.Zones,
				"level":  level,
			})
		}
		fmt.Println("Success!")
		return nil
	},
}

func init() {
	lutronCmd.AddCommand(setCmd)
	setCmd.AddCommand(setLevelCmd)
	setCmd.AddCommand(setAllCmd)
	setCmd.AddCommand(setGroupCmd)
}
