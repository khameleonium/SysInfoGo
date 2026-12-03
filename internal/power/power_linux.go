//go:build linux

package power

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/user/sysinfogo/internal/output"
)

func collect(ctx context.Context, from, to time.Time) (*Report, error) {
	var events []Event
	var warns []output.Warning

	// 1. Baseline that needs no systemd/journald at all: the kernel's own
	// uptime counter, works on every Linux, no matter the init system.
	if bootTime, err := readProcUptimeBoot(); err == nil {
		events = append(events, Event{Timestamp: bootTime, Type: EventBoot, Source: "/proc/uptime"})
	} else {
		warns = append(warns, output.Warning{Section: "power", Message: "Не удалось прочитать /proc/uptime для определения времени загрузки."})
	}

	// 2. wtmp (via `last`, part of every standard Linux distro regardless of
	// init system) — the kernel/login subsystem's own boot & shutdown
	// accounting, independent of any log daemon.
	wtmpEvents, wtmpWarns := collectWtmp(ctx)
	events = append(events, wtmpEvents...)
	warns = append(warns, wtmpWarns...)

	// 3. Kernel-recorded crash evidence that needs no log daemon: pstore
	// (persistent storage across a panic) and distro crash-report directories.
	events = append(events, collectCrashFiles(from, to)...)

	// 4. journald enrichment, if present, for categories wtmp/pstore cannot
	// see at all: suspend/resume, GPU/driver faults, service faults, app
	// crashes with detail. Optional — its absence degrades to a warning, not
	// a failure.
	if _, err := exec.LookPath("journalctl"); err == nil {
		jEvents, jWarns := collectJournal(ctx, from, to)
		events = append(events, jEvents...)
		warns = append(warns, jWarns...)
	} else {
		fbEvents, fbWarns := collectSyslogFallback(from, to)
		events = append(events, fbEvents...)
		warns = append(warns, fbWarns...)
		warns = append(warns, output.Warning{
			Section: "power",
			Message: "journalctl не найден: сон/пробуждение, сбои драйверов и служб определены только по /var/log (если он есть), без journald.",
		})
	}

	return BuildReport(events, from, to, warns), nil
}

// readProcUptimeBoot derives the current boot time from the kernel's own
// uptime counter — no tool, no service dependency.
func readProcUptimeBoot() (time.Time, error) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return time.Time{}, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return time.Time{}, fmt.Errorf("power: /proc/uptime empty")
	}
	uptimeSec, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Now().Add(-time.Duration(uptimeSec * float64(time.Second))), nil
}

// lastLineRe matches a `last -x --time-format iso` line for the synthetic
// "reboot"/"shutdown" wtmp pseudo-users, e.g.:
//
//	reboot   system boot  6.8.0-generic    2026-09-01T08:15:23+00:00   still running
//	shutdown system down  6.8.0-generic    2026-08-31T22:00:00+00:00 - 2026-09-01T08:15:00+00:00 (10:15)
var lastLineRe = regexp.MustCompile(`^(reboot|shutdown)\s+\S.*?(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2}))`)

// collectWtmp reads boot/shutdown records straight from wtmp via `last`,
// which every standard Linux distribution ships regardless of init system —
// unlike journald, it needs no service to be running. `--time-format iso`
// (util-linux) gives unambiguous, locale-independent timestamps; if the
// installed `last` is too old to support it, we say so instead of guessing
// at a locale-dependent date format.
func collectWtmp(ctx context.Context) ([]Event, []output.Warning) {
	if _, err := exec.LookPath("last"); err != nil {
		return nil, []output.Warning{{Section: "power", Message: "Утилита last не найдена: история загрузок/выключений из wtmp недоступна."}}
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "last", "-x", "--time-format", "iso", "reboot", "shutdown")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, []output.Warning{{
			Section: "power",
			Message: "Не удалось прочитать wtmp через `last` (возможно, установлена версия без --time-format): " + err.Error(),
		}}
	}

	var events []Event
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := lastLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		ts, err := time.Parse(time.RFC3339, m[2])
		if err != nil {
			continue
		}
		typ := EventBoot
		if m[1] == "shutdown" {
			typ = EventShutdownClean
		}
		events = append(events, Event{Timestamp: ts, Type: typ, Source: "wtmp (last -x)"})
	}
	if err := sc.Err(); err != nil {
		return events, []output.Warning{{Section: "power", Message: "Чтение вывода `last` прервано: " + err.Error()}}
	}
	return events, nil
}

// crashFileDirs are files whose mere presence is direct, first-party
// evidence of a crash the kernel or a crash-report daemon captured, needing
// no log daemon to interpret. Timestamps come from file mtime, so they are
// approximate — the report labels them as such via Source.
var crashFileDirs = []struct {
	dir  string
	typ  EventType
	desc string
}{
	{"/sys/fs/pstore", EventCrash, "pstore (сохранённый дамп ядра при панике)"},
	{"/var/crash", EventAppCrash, "/var/crash (apport/whoopsie)"},
}

func collectCrashFiles(from, to time.Time) []Event {
	var events []Event
	for _, d := range crashFileDirs {
		entries, err := os.ReadDir(d.dir)
		if err != nil {
			continue // absent directory is normal, not a warning-worthy gap
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			// Apport writes sidecar files (.upload, .uploaded, .lock) alongside
			// each .crash file in /var/crash; only count the .crash report itself.
			if d.dir == "/var/crash" && !strings.HasSuffix(strings.ToLower(e.Name()), ".crash") {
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
			events = append(events, Event{
				Timestamp: mt,
				Type:      d.typ,
				Source:    d.desc + ", по времени файла",
				Message:   filepath.Join(d.dir, e.Name()),
			})
		}
	}
	return events
}

// journalSince/journalUntil format bounds for `journalctl --since/--until`,
// which accepts this exact "YYYY-MM-DD HH:MM:SS" form in UTC when combined
// with --utc.
func journalTimeArg(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}

// collectJournal enriches the wtmp/pstore baseline with categories only the
// journal can see. Each query streams stdout via StdoutPipe in reverse order
// (newest-first) and stops at maxLinuxJournalLines so a huge journal can
// neither exhaust RAM nor drop the most recent incidents.
func collectJournal(ctx context.Context, from, to time.Time) ([]Event, []output.Warning) {
	var events []Event
	var warns []output.Warning

	streamJournalctl := func(label string, parse func([]byte) (Event, bool), args ...string) {
		cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		full := append([]string{"--output=json", "--no-pager", "--utc", "--reverse",
			"--since", journalTimeArg(from), "--until", journalTimeArg(to)}, args...)
		cmd := exec.CommandContext(cmdCtx, "journalctl", full...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			warns = append(warns, output.Warning{Section: "power", Message: label + " недоступен: " + err.Error()})
			return
		}
		if err := cmd.Start(); err != nil {
			warns = append(warns, output.Warning{Section: "power", Message: label + " недоступен: " + err.Error()})
			return
		}

		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		count := 0
		capped := false
		for sc.Scan() {
			if count >= maxLinuxJournalLines {
				capped = true
				cancel()
				break
			}
			count++
			if ev, ok := parse(sc.Bytes()); ok {
				events = append(events, ev)
			}
		}
		scanErr := sc.Err()
		waitErr := cmd.Wait()

		if capped {
			warns = append(warns, output.Warning{
				Section: "power",
				Message: fmt.Sprintf("Достигнут предел в %d строк %s; период мог быть просмотрен не полностью.", maxLinuxJournalLines, label),
			})
			return
		}
		if waitErr != nil {
			warns = append(warns, output.Warning{Section: "power", Message: label + " недоступен: " + waitErr.Error()})
			return
		}
		if scanErr != nil {
			warns = append(warns, output.Warning{Section: "power", Message: fmt.Sprintf("Чтение %s прервано: %v", label, scanErr)})
		}
	}

	streamJournalctl("journalctl -k (сообщения ядра)", parseKernelJournalLine, "-k")
	streamJournalctl("journalctl (systemd-coredump)", parseCoredumpJournalLine, "SYSLOG_IDENTIFIER=systemd-coredump")
	streamJournalctl("journalctl (сбои служб systemd)", parseUnitFailedJournalLine, "SYSLOG_IDENTIFIER=systemd", "--grep", unitFailedMarker)

	return events, warns
}

// maxLinuxJournalLines bounds how many kernel-transport lines a single
// collect() call will walk.
const maxLinuxJournalLines = 50000

// syslogFallbackFiles are grepped only when journalctl is unavailable
// (non-systemd distros or a minimal container).
var syslogFallbackFiles = []string{"/var/log/kern.log", "/var/log/syslog", "/var/log/messages"}

// classicSyslogLineRe extracts the traditional (year-less) syslog timestamp
// prefix: "Sep  1 08:15:23 host kernel: message...".
var classicSyslogLineRe = regexp.MustCompile(`^(\w{3}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2})\s+\S+\s+(?:kernel:\s*)?(.*)$`)

// collectSyslogFallback greps flat syslog files for the same fixed English
// kernel tokens journald would give us, for systems with no journald at all.
// Classic syslog lines carry no year, so the timestamp is reconstructed
// relative to the file's own modification time and flagged as approximate.
func collectSyslogFallback(from, to time.Time) ([]Event, []output.Warning) {
	var events []Event
	var warns []output.Warning
	found := false

	for _, path := range syslogFallbackFiles {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		found = true
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		refYear := info.ModTime().Year()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			m := classicSyslogLineRe.FindStringSubmatch(sc.Text())
			if m == nil {
				continue
			}
			typ, code, ok := classifyKernelMessage(m[2])
			if !ok {
				continue
			}
			// Classic syslog lines are written in local machine time, not UTC.
			ts, err := time.ParseInLocation("2006 Jan 2 15:04:05", fmt.Sprintf("%d %s", refYear, m[1]), time.Local)
			if err != nil {
				continue
			}
			if ts.After(info.ModTime()) {
				ts = ts.AddDate(-1, 0, 0) // rolled over a year boundary
			}
			if ts.Before(from) || ts.After(to) {
				continue
			}
			events = append(events, Event{
				Timestamp: ts, Type: typ, Source: path + " (время приблизительное, без указания года в исходной строке)",
				Message: m[2], Code: code,
			})
		}
		if err := sc.Err(); err != nil {
			warns = append(warns, output.Warning{Section: "power", Message: fmt.Sprintf("Чтение %s прервано: %v", path, err)})
		}
		f.Close()
	}

	if !found {
		warns = append(warns, output.Warning{Section: "power", Message: "Ни journalctl, ни классические файлы /var/log/{kern,syslog,messages} не найдены."})
	}
	return events, warns
}
