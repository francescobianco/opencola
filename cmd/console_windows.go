//go:build windows

package cmd

import (
	"os"

	"golang.org/x/sys/windows"
)

// The TUI speaks ANSI escape sequences: turn their processing on for the
// classic console (Windows Terminal has it on already).
func init() {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) == nil {
			_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
		}
	}
}
