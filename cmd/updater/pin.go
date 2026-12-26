package main

import (
	"fmt"

	"github.com/lu-zhengda/updater/internal/config"
	"github.com/spf13/cobra"
)

var pinCmd = &cobra.Command{
	Use:   "pin <name-or-id>",
	Short: "Pin an app to prevent automatic updates",
	Long:  "Pinned apps show update status but are skipped during 'update --all'.",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runPin,
}

var unpinCmd = &cobra.Command{
	Use:   "unpin <name-or-id>",
	Short: "Unpin an app to allow automatic updates",
	Args:  cobra.MinimumNArgs(1),
	RunE:  runUnpin,
}

var (
	flagPinJSON   bool
	flagUnpinJSON bool
)

func init() {
	pinCmd.Flags().BoolVar(&flagPinJSON, "json", false, "output as JSON")
	unpinCmd.Flags().BoolVar(&flagUnpinJSON, "json", false, "output as JSON")
	rootCmd.AddCommand(pinCmd)
	rootCmd.AddCommand(unpinCmd)
}

func runPin(cmd *cobra.Command, args []string) error {
	return setPinned(cmd, joinAppNameArgs(args), true, jsonOutputEnabled(flagPinJSON))
}

func runUnpin(cmd *cobra.Command, args []string) error {
	return setPinned(cmd, joinAppNameArgs(args), false, jsonOutputEnabled(flagUnpinJSON))
}

func setPinned(cmd *cobra.Command, name string, pin, useJSON bool) error {
	path := config.DefaultPath()
	var stored bool
	if !pin {
		cfg, err := config.Load(path)
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
		stored = cfg.IsPinned(name)
	}
	name, bundleID, err := resolveConfigTarget(cmd.Context(), name, stored)
	if err != nil {
		return err
	}

	var changed bool
	_, err = config.Update(path, func(cfg *config.Config) {
		changed = cfg.IsPinned(bundleID) != pin
		if pin {
			cfg.Pin(bundleID)
		} else {
			cfg.Unpin(bundleID)
		}
	})
	if err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	if useJSON {
		action, status := "pin", "pinned"
		if !pin {
			action, status = "unpin", "unpinned"
		}
		if !changed {
			status = "already_pinned"
			if !pin {
				status = "not_pinned"
			}
		}
		return writeJSON(cmd, map[string]any{
			"action": action, "status": status, "changed": changed,
			"app": name, "bundle_id": bundleID,
		})
	}

	switch {
	case pin && !changed:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is already pinned\n", name)
	case pin:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Pinned %s (%s)\n", name, bundleID)
	case !changed:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is not pinned\n", name)
	case name == bundleID:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Unpinned %s\n", bundleID)
	default:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Unpinned %s (%s)\n", name, bundleID)
	}
	return err
}
