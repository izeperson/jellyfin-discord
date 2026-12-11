//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const waitForUpdateHelper = 0xffffffff

func handleUpdateArguments(args []string) (bool, error) {
	if len(args) > 1 && args[1] == "--cleanup-update" {
		if len(args) < 3 {
			return true, fmt.Errorf("missing staged update path")
		}
		var removeErr error
		for attempt := 0; attempt < 20; attempt++ {
			removeErr = os.Remove(args[2])
			if removeErr == nil || os.IsNotExist(removeErr) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if removeErr != nil && !os.IsNotExist(removeErr) {
			logWarn("Could not remove temporary update file", removeErr.Error())
		}
		os.Args = append(args[:1], args[3:]...)
		return false, nil
	}
	if len(args) < 5 || args[1] != "--apply-update" || args[4] != "--" {
		return false, nil
	}
	parentPID, err := strconv.Atoi(args[3])
	if err != nil {
		return true, fmt.Errorf("invalid parent process ID: %w", err)
	}
	return true, applyWindowsUpdate(args[0], args[2], parentPID, args[5:])
}

func installDownloadedUpdate(executablePath, updatePath string, args []string) error {
	workingDirectory, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting working directory: %w", err)
	}
	helperArgs := append([]string{"--apply-update", executablePath, strconv.Itoa(os.Getpid()), "--"}, args[1:]...)
	command := exec.Command(updatePath, helperArgs...)
	command.Dir = workingDirectory
	command.Env = os.Environ()
	if err := command.Start(); err != nil {
		return fmt.Errorf("starting update helper: %w", err)
	}
	return nil
}

func applyWindowsUpdate(stagedPath, executablePath string, parentPID int, args []string) error {
	process, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(parentPID))
	if err != nil {
		return fmt.Errorf("opening current process handle: %w", err)
	}
	defer syscall.CloseHandle(process)
	if _, err := syscall.WaitForSingleObject(process, waitForUpdateHelper); err != nil {
		return fmt.Errorf("waiting for current process to exit: %w", err)
	}

	backupPath := executablePath + ".update-backup"
	if err := os.Rename(executablePath, backupPath); err != nil {
		return fmt.Errorf("moving old executable aside: %w", err)
	}
	if err := copyUpdateFile(stagedPath, executablePath); err != nil {
		_ = os.Rename(backupPath, executablePath)
		return fmt.Errorf("installing new executable: %w", err)
	}
	_ = os.Remove(backupPath)

	restartArgs := append([]string{"--cleanup-update", stagedPath}, args...)
	command := exec.Command(executablePath, restartArgs...)
	command.Dir, _ = os.Getwd()
	command.Env = os.Environ()
	if err := command.Start(); err != nil {
		return fmt.Errorf("starting updated application: %w", err)
	}
	return nil
}

func copyUpdateFile(sourcePath, destinationPath string) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(destination, source); err != nil {
		destination.Close()
		return err
	}
	return destination.Close()
}
