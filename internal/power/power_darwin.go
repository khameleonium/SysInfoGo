//go:build darwin

package power

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/host"
	"github.com/user/sysinfogo/internal/output"
)

// macOS is not in the original spec (Windows + Linux only), but SysInfoGo
// builds and runs on darwin too, so this provider covers what it honestly
// can with real macOS-native sources rather than leaving the platform
// silently empty:
//   - `pmset -g log`: the OS's own power-event log (Sleep/Wake/DarkWake),
//     purpose-built for exactly this
//   - `last -x`: boot/shutdown from wtmp, same rationale as Linux
//   - ~/Library/Logs/DiagnosticReports/*.panic|crash|hang: real crash-report
//     files Crash Reporter itself writes
//
// Driver/hardware-fault and service-fault detection are NOT implemented here
// (that would need `log show` predicate parsing — a third full log pipeline)
// — this is stated as an explicit Warning in the report, not left silent.
func collect(ctx context.Context, from, to time.Time) (*Report, error) {
	var events []Event
	warns := []output.Warning{{
		Section: "power",
		Message: "На macOS определяются загрузка/выключение (wtmp), сон/пробуждение (pmset) и отчёты о падениях (DiagnosticReports). Сбои драйверов/оборудования и служб не определяются — для этого нужен отдельный разбор `log show`, который пока не реализован.",
	}}

	if bootTime, err := host.BootTimeWithContext(ctx); err == nil && bootTime > 0 {
		events = append(events, Event{
			Timestamp: time.Unix(int64(bootTime), 0),
			Type:      EventBoot,
			Source:    "system uptime counter",
		})
	}

	wtmpEvents, wtmpWarns := collectDarwinWtmp(ctx)
	events = append(events, wtmpEvents...)
	warns = append(warns, wtmpWarns...)

	pmsetEvents, pmsetWarns := collectPmsetLog(ctx, from, to)
	events = append(events, pmsetEvents...)
	warns = append(warns, pmsetWarns...)

	events = append(events, collectDarwinCrashReports(from, to)...)

	return BuildReport(events, from, to, warns), nil
}

// darwinLastLineRe matches BSD `last`'s reboot/shutdown pseudo-user lines,
// e.g. "reboot    ~                         Mon Sep  1 08:15". BSD last has
// no --time-format flag, so we force a fixed English locale and parse its
// default column format.
var darwinLastLineRe = regexp.MustCompile(`^(reboot|shutdown)\s+\S+\s+(\w{3}\s+\w{3}\s+\d{1,2}\s+\d{2}:\d{2})`)

func collectDarwinWtmp(ctx context.Context) ([]Event, []output.Warning) {
	if _, err := exec.LookPath("last"); err != nil {
		return nil, []output.Warning{{Section: "power", Message: "Утилита last не найдена: история загрузок/выключений из wtmp недоступна."}}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// macOS ships BSD `last`, which does NOT support GNU/util-linux `-x`
	// (`last: illegal option -- x`). Plain `last` already includes reboot and
	// shutdown pseudo-user entries matched by darwinLastLineRe.
	cmd := exec.CommandContext(cmdCtx, "last")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, []output.Warning{{Section: "power", Message: "Не удалось прочитать wtmp через `last`: " + err.Error()}}
	}

	now := time.Now()
	var events []Event
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := darwinLastLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		// BSD last's default format has no year; parse with current year first
		// so leap-day dates resolve accurately, then roll back one year if future.
		ts, err := time.ParseInLocation("2006 Jan 2 15:04", now.Format("2006")+" "+m[2][4:], time.Local)
		if err != nil {
			continue
		}
		if ts.After(now) {
			ts = ts.AddDate(-1, 0, 0)
		}
		typ := EventBoot
		if m[1] == "shutdown" {
			typ = EventShutdownClean
		}
		events = append(events, Event{Timestamp: ts, Type: typ, Source: "wtmp (last, год определён приблизительно)"})
	}
	if err := sc.Err(); err != nil {
		return events, []output.Warning{{Section: "power", Message: "Чтение вывода `last` прервано: " + err.Error()}}
	}
	return events, nil
}

// pmsetLineRe matches a `pmset -g log` power-event line, capturing the full
// timestamp including its explicit numeric timezone offset:
//
//	2026-09-01 08:15:00 +0000 Wake                  ...
//	2026-08-31 23:50:12 +0000 Sleep                 ...
var pmsetLineRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} [+-]\d{4})\s+(Sleep|Wake|DarkWake)\b(.*)$`)

func collectPmsetLog(ctx context.Context, from, to time.Time) ([]Event, []output.Warning) {
	if _, err := exec.LookPath("pmset"); err != nil {
		return nil, []output.Warning{{Section: "power", Message: "Утилита pmset не найдена: сон/пробуждение не определены."}}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "pmset", "-g", "log").Output()
	if err != nil {
		return nil, []output.Warning{{Section: "power", Message: "`pmset -g log` недоступен: " + err.Error()}}
	}

	var events []Event
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		m := pmsetLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		ts, err := time.Parse("2006-01-02 15:04:05 -0700", m[1])
		if err != nil || ts.Before(from) || ts.After(to) {
			continue
		}
		typ := EventSleepEnter
		if m[2] == "Wake" || m[2] == "DarkWake" {
			typ = EventSleepExit
		}
		events = append(events, Event{Timestamp: ts, Type: typ, Source: "pmset -g log", Message: strings.TrimSpace(m[3])})
	}
	if err := sc.Err(); err != nil {
		return events, []output.Warning{{Section: "power", Message: "Чтение `pmset -g log` прервано: " + err.Error()}}
	}
	return events, nil
}

// darwinCrashDirs are Crash Reporter's own output directories — real files,
// not a guess. System-wide panics land in /Library/Logs/DiagnosticReports;
// per-user app crash/hang reports land under the user's home.
func darwinCrashDirs() []struct {
	dir string
	typ EventType
} {
	home, _ := os.UserHomeDir()
	dirs := []struct {
		dir string
		typ EventType
	}{
		{"/Library/Logs/DiagnosticReports", EventCrash}, // *.panic
	}
	if home != "" {
		dirs = append(dirs, struct {
			dir string
			typ EventType
		}{filepath.Join(home, "Library/Logs/DiagnosticReports"), EventAppCrash}) // *.crash/*.hang, refined by extension below
	}
	return dirs
}

func collectDarwinCrashReports(from, to time.Time) []Event {
	var events []Event
	for _, d := range darwinCrashDirs() {
		entries, err := os.ReadDir(d.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			mt := info.ModTime()
			if mt.Before(from) || mt.After(to) {
				continue
			}
			typ := d.typ
			name := e.Name()
			lower := strings.ToLower(name)
			switch {
			case strings.HasSuffix(lower, ".panic") || (strings.HasPrefix(lower, "panic-") && strings.HasSuffix(lower, ".ips")):
				typ = EventCrash
			case strings.HasSuffix(lower, ".hang"):
				typ = EventAppHang
			case strings.HasSuffix(lower, ".crash"), strings.HasSuffix(lower, ".ips"):
				typ = EventAppCrash
			default:
				continue
			}
			events = append(events, Event{
				Timestamp: mt,
				Type:      typ,
				Source:    "DiagnosticReports, по времени файла",
				Message:   name,
			})
		}
	}
	return events
}
