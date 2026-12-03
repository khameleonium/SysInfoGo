package web

import (
	"os"
)

// GenerateHTML creates a standalone HTML file with owner-only (0600)
// permissions because the report may contain processes, users, IPs, and serials.
func GenerateHTML(data map[string]any, outFilename string) error {
	content, err := GenerateHTMLBytes(data)
	if err != nil {
		return err
	}
	return os.WriteFile(outFilename, content, 0600)
}
