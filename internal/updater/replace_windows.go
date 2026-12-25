//go:build windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
)

func replaceBinary(stagedPath, targetPath string) error {
	backupPath := targetPath + ".old"
	_ = os.Remove(backupPath)

	// Windows prevents overwriting a running executable, but allows renaming it.
	if _, err := os.Stat(targetPath); err == nil {
		if err := os.Rename(targetPath, backupPath); err != nil {
			return fmt.Errorf("move running binary aside: %w", err)
		}
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		// Best-effort rollback so the existing binary is not left missing.
		_ = os.Rename(backupPath, targetPath)
		return fmt.Errorf("move updated binary into place: %w", err)
	}
	_ = os.Remove(backupPath)
	return nil
}

// CleanupStaleBackup removes any leftover .old executable from a prior Windows self-update.
func CleanupStaleBackup() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exePath + ".old")
}

// ReexecSelf launches the updated Windows binary as a detached child process
// with the same arguments and exits the current process cleanly.
func ReexecSelf() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable for restart: %w", err)
	}
	cmd := exec.Command(exePath, os.Args[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start updated executable: %w", err)
	}
	os.Exit(0)
	return nil
}
