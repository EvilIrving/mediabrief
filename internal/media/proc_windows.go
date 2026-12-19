//go:build windows

package media

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const createNewProcessGroup = 0x00000200

// ConfigureCmd hides the console window on Windows so GUI apps never flash
// terminal windows when invoking yt-dlp, ffmpeg, deno, or local ASR binaries,
// and ensures cancellation kills the full descendant process tree.
func ConfigureCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup,
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := killProcessTree(cmd.Process.Pid); err == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 3 * time.Second
	}
}

func killProcessTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return killer.Run()
}
