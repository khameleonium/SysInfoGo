package web

import (
	"os"
)

// GenerateHTML creates a standalone HTML file. Uses GenerateHTMLBytes internally.
func GenerateHTML(data map[string]any, outFilename string) error {
	content, err := GenerateHTMLBytes(data)
	if err != nil {
		return err
	}
	return os.WriteFile(outFilename, content, 0644)
}
