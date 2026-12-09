package cmd

import (
	"os"

	"golang.org/x/term"
)

// terminalSize is the size of the terminal on stdout, or 80x24 when stdout
// is not a terminal.
func terminalSize() (cols, rows int) {
	cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || cols <= 0 || rows <= 0 {
		return 80, 24
	}
	return cols, rows
}

func getTerminalWidth() int {
	cols, _ := terminalSize()
	return cols
}

func getTerminalHeight() int {
	_, rows := terminalSize()
	return rows
}
