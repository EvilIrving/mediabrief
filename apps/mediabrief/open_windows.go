//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"syscall"
)

func openFolderNative(path string) error {
	if path == "" {
		return fmt.Errorf("empty folder path")
	}
	cmd := exec.Command("explorer.exe", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
