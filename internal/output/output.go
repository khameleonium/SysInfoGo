package output

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

type Warning struct {
	Section string `json:"section"`
	Message string `json:"message"`
	OSHint  string `json:"os_hint"`
}

type AggregatedData struct {
	Timestamp    string         `json:"timestamp"`
	Hostname     string         `json:"hostname"`
	OS           string         `json:"os"`
	IsAdmin      bool           `json:"is_admin"`
	SectionOrder []string       `json:"-"`
	Sections     map[string]any `json:"sections"`
	Warnings     []Warning      `json:"warnings"`
}

type Formatter interface {
	Format(data *AggregatedData) string
}

func IsTTY() bool {
	return term.IsTerminal(int(os.Stdout.Fd()))
}

func FormatMB(mb float64, unit string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "mb":
		return fmt.Sprintf("%.0f MB", mb)
	case "gb":
		return fmt.Sprintf("%.1f GB", mb/1024)
	default:
		if mb >= 1024 {
			return fmt.Sprintf("%.1f GB", mb/1024)
		}
		return fmt.Sprintf("%.0f MB", mb)
	}
}

// FormatBytes renders a byte count with a binary (1024) unit suffix.
func FormatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// Truncate shortens s to at most maxLen runes, appending an ellipsis when cut.
func Truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen == 1 {
		return "…"
	}
	return string(r[:maxLen-1]) + "…"
}
