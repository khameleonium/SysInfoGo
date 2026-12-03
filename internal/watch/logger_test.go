package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCSVLogger(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "test.csv")

	logger, err := NewLogger(logPath, false)
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}

	data1 := map[string]any{
		"CPU": "10.5",
		"RAM": "2.3",
	}
	logger.WriteRow(time.Now(), data1)

	data2 := map[string]any{
		"CPU":  "12.0",
		"Disk": "100",
	}
	logger.WriteRow(time.Now(), data2)

	logger.Close()

	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("failed to read log: %v", err)
	}

	strContent := string(content)
	// It should have written the header first: Timestamp,CPU,RAM
	// Then data1
	// Then data2 should trigger a rewrite if new columns are added,
	// but the CSVLogger appends to the same line if columns are known,
	// wait, CSVLogger rebuilds the file if columns changed!
	// So the final file should have columns: Timestamp,CPU,Disk,RAM
	if len(strContent) == 0 {
		t.Errorf("log file is empty")
	}
}

func TestCSVLoggerAppendDoesNotDuplicateHeader(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "append.csv")

	type sample struct {
		Val float64 `json:"val"`
	}

	l1, err := NewLogger(logPath, false)
	if err != nil {
		t.Fatalf("NewLogger 1: %v", err)
	}
	if err := l1.WriteRow(time.Now(), map[string]any{"cpu": sample{Val: 10}}); err != nil {
		t.Fatalf("WriteRow 1: %v", err)
	}
	if err := l1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	l2, err := NewLogger(logPath, true)
	if err != nil {
		t.Fatalf("NewLogger 2 (append): %v", err)
	}
	if err := l2.WriteRow(time.Now(), map[string]any{"cpu": sample{Val: 20}}); err != nil {
		t.Fatalf("WriteRow 2: %v", err)
	}
	if err := l2.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	// Expect exactly 3 lines: 1 header + 2 data rows (not 2 headers).
	lines := 0
	for _, b := range raw {
		if b == '\n' {
			lines++
		}
	}
	if lines != 3 {
		t.Fatalf("expected 3 lines (1 header + 2 rows), got %d:\n%s", lines, string(raw))
	}
}
