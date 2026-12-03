package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	resolvedBinary string
	resolvedStatus string
	extractedDir   string
	resolveMutex   sync.Mutex
	resolvedAt     time.Time
)

// resolveTTL controls how long the resolved binary path is cached before re-checking.
const resolveTTL = 10 * time.Minute

// semVersion represents a parsed semantic version with major and minor components.
type semVersion struct {
	Major int
	Minor int
	Patch int
}

// parseSemVersion extracts version from `smartctl 7.5 ...` or `smartctl 7.10 ...` output.
// Fix 6: Use integer-based comparison instead of float to avoid `7.10` being parsed as `7.1`.
func parseSemVersion(raw string) semVersion {
	lines := strings.Split(raw, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "smartctl ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				return parseVerStr(parts[1])
			}
		}
	}
	return semVersion{}
}

func parseVerStr(verStr string) semVersion {
	subParts := strings.Split(verStr, ".")
	v := semVersion{}
	if len(subParts) >= 1 {
		v.Major, _ = strconv.Atoi(subParts[0])
	}
	if len(subParts) >= 2 {
		v.Minor, _ = strconv.Atoi(subParts[1])
	}
	if len(subParts) >= 3 {
		v.Patch, _ = strconv.Atoi(subParts[2])
	}
	return v
}

// isNewer returns true if v is a newer version than other.
func (v semVersion) isNewer(other semVersion) bool {
	if v.Major != other.Major {
		return v.Major > other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor > other.Minor
	}
	return v.Patch > other.Patch
}

func (v semVersion) String() string {
	if v.Patch > 0 {
		return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	}
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// getEmbeddedBinaryBytes returns the bundled smartctl binary for the current
// platform. Bundled binaries are x86-64 (amd64) only; other architectures
// (e.g. arm64) return nil so the system smartmontools package is used instead.
func getEmbeddedBinaryBytes() []byte {
	if runtime.GOARCH != "amd64" {
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		return smartctlWindows
	case "linux":
		return smartctlLinux
	case "darwin":
		return smartctlDarwin
	default:
		return nil
	}
}

func getEmbeddedBinaryName() string {
	if runtime.GOOS == "windows" {
		return "sysinfogo_smartctl.exe"
	}
	return "sysinfogo_smartctl"
}

// Fix 15: Use mutex with TTL instead of sync.Once to allow re-resolution after errors.
// Fix 4: Use a unique temp subdirectory and validate symlinks before execution.
func getSmartctlPath(ctx context.Context) (string, string) {
	resolveMutex.Lock()
	defer resolveMutex.Unlock()

	// Return cached result if still valid
	if resolvedBinary != "" && resolvedBinary != "smartctl" && time.Since(resolvedAt) < resolveTTL {
		return resolvedBinary, resolvedStatus
	}

	embVersion := parseSemVersion("smartctl " + EmbeddedSmartctlVersion)

	// 1. Check system smartctl
	sysPath, err := exec.LookPath("smartctl")
	if err == nil && sysPath != "" {
		cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, vErr := exec.CommandContext(cmdCtx, sysPath, "-V").CombinedOutput()
		cancel()
		if vErr == nil {
			sysVer := parseSemVersion(string(out))
			if sysVer.isNewer(embVersion) {
				resolvedBinary = sysPath
				resolvedStatus = fmt.Sprintf("Обнаружена более свежая системная версия smartctl (v%s). Используется: %s", sysVer, sysPath)
				resolvedAt = time.Now()
				return resolvedBinary, resolvedStatus
			}
		}
	}

	// 2. Fallback to embedded smartctl extracted into a private, random 0700
	// per-process directory to prevent shared-/tmp symlink, TOCTOU, and binary
	// hijacking (LPE) attacks on multi-user systems.
	embData := getEmbeddedBinaryBytes()
	if len(embData) > 0 {
		if extractedDir == "" {
			if dir, mkErr := os.MkdirTemp("", "sysinfogo-smartctl-*"); mkErr == nil {
				extractedDir = dir
			}
		}
		if extractedDir != "" {
			targetPath := filepath.Join(extractedDir, getEmbeddedBinaryName())
			stat, statErr := os.Stat(targetPath)
			writeOK := statErr == nil && stat.Size() == int64(len(embData))
			if !writeOK {
				if writeErr := os.WriteFile(targetPath, embData, 0700); writeErr == nil {
					writeOK = true
				}
			}
			if writeOK {
				resolvedBinary = targetPath
				resolvedStatus = fmt.Sprintf("Используется встроенный модуль smartctl v%s", EmbeddedSmartctlVersion)
				resolvedAt = time.Now()
				return resolvedBinary, resolvedStatus
			}
			// Never fall through to executing an unwritable/missing targetPath.
			if sysPath != "" {
				resolvedBinary = sysPath
				resolvedStatus = "Не удалось извлечь встроенный smartctl; используется системный"
				resolvedAt = time.Now()
				return resolvedBinary, resolvedStatus
			}
		}
	}

	// Fallback to system smartctl if embedded is empty/unavailable
	if sysPath != "" {
		resolvedBinary = sysPath
		resolvedStatus = "Используется системный smartctl"
		resolvedAt = time.Now()
		return resolvedBinary, resolvedStatus
	}

	resolvedBinary = "smartctl"
	resolvedStatus = "smartctl не найден"
	resolvedAt = time.Now()
	return resolvedBinary, resolvedStatus
}

// IsSmartctlOutputUsable reports whether smartctl produced usable SMART output.
// smartctl encodes status as an 8-bit bitmask:
//   - bits 0..2 (1, 2, 4): CLI error, device open failure, or failed SMART command
//   - bits 3..7 (8..128): disk FAILING, pre-fail <= threshold, error/self-test log entries
//
// When only bits 3..7 are set, smartctl exits non-zero specifically because the
// disk has health issues — its stdout still holds the complete SMART report and
// MUST be parsed rather than discarded.
func IsSmartctlOutputUsable(out []byte, err error) bool {
	if len(out) == 0 {
		return false
	}
	if err == nil {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		return code > 0 && (code&0x07) == 0
	}
	return false
}

// ExecSmartctl runs smartctl using the best resolved binary (system or embedded).
func ExecSmartctl(ctx context.Context, args ...string) ([]byte, string, error) {
	binPath, status := getSmartctlPath(ctx)
	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, binPath, args...)
	out, err := cmd.CombinedOutput()
	return out, status, err
}
