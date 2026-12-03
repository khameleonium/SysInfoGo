package watch

import "fmt"

// clearScreen clears the terminal using VT100 escape sequences (VT processing
// is enabled in main.go; watch only calls clearScreen when colors/VT are active),
// avoiding spawning a `cmd /c cls` subprocess on every refresh tick.
func clearScreen() {
	fmt.Print("\033[H\033[2J")
}
