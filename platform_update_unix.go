//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"
)

func handleUpdateArguments(args []string) (bool, error) {
	return false, nil
}

func installDownloadedUpdate(executablePath, updatePath string, args []string) error {
	if err := os.Chmod(updatePath, 0o755); err != nil {
		return fmt.Errorf("making downloaded executable runnable: %w", err)
	}
	if err := os.Rename(updatePath, executablePath); err != nil {
		return fmt.Errorf("replacing executable: %w", err)
	}
	if err := syscall.Exec(executablePath, args, os.Environ()); err != nil {
		return fmt.Errorf("restarting updated executable: %w", err)
	}
	return nil
}
