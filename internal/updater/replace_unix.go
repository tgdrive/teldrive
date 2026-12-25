//go:build !windows

package updater

import (
	"fmt"
	"os"
	"syscall"
)

func replaceBinary(stagedPath, targetPath string) error {
	mode := os.FileMode(0o755)
	if info, err := os.Stat(targetPath); err == nil {
		mode = info.Mode().Perm()
		if mode&0o100 == 0 {
			mode |= 0o755
		}
	}
	if err := os.Chmod(stagedPath, mode); err != nil {
		return fmt.Errorf("chmod staged binary: %w", err)
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		return fmt.Errorf("rename staged binary into place: %w", err)
	}
	return nil
}

// CleanupStaleBackup is a no-op on Unix platforms where rename replaces in place.
func CleanupStaleBackup() {}

// ReexecSelf replaces the current process image with the updated executable,
// preserving PID, CLI arguments, and environment variables.
func ReexecSelf() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable for restart: %w", err)
	}
	return syscall.Exec(exePath, os.Args, os.Environ())
}
