//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

func openFolderNative(path string) error {
	if path == "" {
		return fmt.Errorf("empty folder path")
	}
	cmdName := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmdName = "open"
	}
	return exec.Command(cmdName, path).Start()
}
