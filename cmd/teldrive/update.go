package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tgdrive/teldrive/v2/internal/updater"
)

func newUpdateCommand() *cobra.Command {
	return newUpdateCommandWithFactory(func(currentVersion string) *updater.Service {
		return updater.NewService(updater.Config{CurrentVersion: currentVersion})
	})
}

func newUpdateCommandWithFactory(newService func(currentVersion string) *updater.Service) *cobra.Command {
	var checkOnly bool
	var targetVersion string
	var force bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check for and install TelDrive updates",
		Long:  "Checks GitHub Releases for a newer TelDrive binary for the current OS/architecture, verifies its SHA-256 checksum, and atomically replaces the executable.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			svc := newService(buildVersion())

			if checkOnly {
				status, err := svc.Check(cmd.Context(), true)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "Current version: %s (%s)\n", status.CurrentVersion, status.Platform)
				fmt.Fprintf(out, "Latest version:  %s\n", status.LatestVersion)
				if status.ReleaseURL != "" {
					fmt.Fprintf(out, "Release URL:     %s\n", status.ReleaseURL)
				}
				if status.UpdateAvailable {
					fmt.Fprintf(out, "Status:          update available (%s -> %s)\n", status.CurrentVersion, status.LatestVersion)
				} else {
					fmt.Fprintln(out, "Status:          up to date")
				}
				if !status.CanSelfUpdate && status.BlockReason != "" {
					fmt.Fprintf(out, "Self-update:     unavailable (%s)\n", status.BlockReason)
				}
				return nil
			}

			target := strings.TrimSpace(targetVersion)
			if target != "" {
				fmt.Fprintf(out, "Updating TelDrive from %s to %s (%s)...\n", svc.CurrentVersion(), target, svc.Platform())
			} else {
				fmt.Fprintf(out, "Checking for TelDrive updates (%s, %s)...\n", svc.CurrentVersion(), svc.Platform())
			}

			result, err := svc.Apply(cmd.Context(), updater.ApplyOptions{
				Version: target,
				Force:   force,
			})
			if err != nil {
				return err
			}

			if result.Status == "up_to_date" {
				fmt.Fprintf(out, "TelDrive is already up to date (%s).\n", result.TargetVersion)
				return nil
			}

			fmt.Fprintf(out, "Updated TelDrive: %s -> %s\n", result.PreviousVersion, result.TargetVersion)
			if result.ExecutablePath != "" {
				fmt.Fprintf(out, "Binary replaced:  %s\n", result.ExecutablePath)
			}
			if result.ReleaseURL != "" {
				fmt.Fprintf(out, "Release notes:    %s\n", result.ReleaseURL)
			}
			fmt.Fprintln(out, "Restart any running TelDrive service to use the new version.")
			return nil
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for updates without modifying the binary")
	cmd.Flags().StringVar(&targetVersion, "version", "", "Install a specific release tag (for example, v2.1.0)")
	cmd.Flags().BoolVar(&force, "force", false, "Install even if already on the latest version or running a dev build")
	return cmd
}
