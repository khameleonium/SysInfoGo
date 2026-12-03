//go:build windows

package power

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/host"
	"golang.org/x/sys/windows/registry"

	"github.com/user/sysinfogo/internal/output"
)

const winTimeLayout = "2006-01-02T15:04:05.000Z"

// maxWinEvents caps how many raw Event Log records a single collect() call
// will walk, so a huge, rarely-cleared log cannot make -power hang.
const maxWinEvents = 20000

func collect(ctx context.Context, from, to time.Time) (*Report, error) {
	var events []Event
	var warns []output.Warning

	// 1. Baseline that needs no log service at all: the kernel's own uptime
	// counter (via gopsutil, which reads it directly — no WMI, no tool).
	if bootTime, err := host.BootTimeWithContext(ctx); err == nil && bootTime > 0 {
		events = append(events, Event{
			Timestamp: time.Unix(int64(bootTime), 0),
			Type:      EventBoot,
			Source:    "system uptime counter",
		})
	} else {
		warns = append(warns, output.Warning{
			Section: "power",
			Message: "Не удалось определить время последней загрузки через системный счётчик времени работы.",
		})
	}

	// 2. Registry: the last clean shutdown timestamp, recorded independently
	// of the Event Log service.
	if shutdownAt, err := readShutdownTimeRegistry(); err == nil {
		events = append(events, Event{
			Timestamp: shutdownAt,
			Type:      EventShutdownClean,
			Source:    "registry: HKLM\\SYSTEM\\CurrentControlSet\\Control\\Windows!ShutdownTime",
		})
	}
	// Absence of the key is normal on some systems/updates — not a warning,
	// just nothing extra to add.

	if fastStartup, err := readHiberbootEnabled(); err == nil && fastStartup {
		warns = append(warns, output.Warning{
			Section: "power",
			Message: "Быстрый запуск (Fast Startup) включён: обычное «выключение» на самом деле переводит ядро в гибернацию, а не завершает сессию полностью.",
			OSHint:  "HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Power!HiberbootEnabled = 1",
		})
	}

	// 3. The Event Log itself, via the native EvtQuery/EvtNext/EvtRender API
	// (never wevtutil.exe, never Get-WinEvent text output).
	logEvents, logWarns := collectEventLog(ctx, from, to)
	events = append(events, logEvents...)
	warns = append(warns, logWarns...)

	return BuildReport(events, from, to, warns), nil
}

// readShutdownTimeRegistry reads the FILETIME the OS records for the last
// clean shutdown. Returns an error if the key/value is absent or malformed —
// callers must not substitute a guess.
func readShutdownTimeRegistry() (time.Time, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Windows`, registry.QUERY_VALUE)
	if err != nil {
		return time.Time{}, err
	}
	defer k.Close()

	raw, _, err := k.GetBinaryValue("ShutdownTime")
	if err != nil || len(raw) < 8 {
		return time.Time{}, fmt.Errorf("power: ShutdownTime value missing or malformed")
	}
	filetime := uint64(raw[0]) | uint64(raw[1])<<8 | uint64(raw[2])<<16 | uint64(raw[3])<<24 |
		uint64(raw[4])<<32 | uint64(raw[5])<<40 | uint64(raw[6])<<48 | uint64(raw[7])<<56
	ts := fileTimeToUTC(filetime)
	if ts.IsZero() {
		return time.Time{}, fmt.Errorf("power: ShutdownTime out of valid range")
	}
	return ts, nil
}

// fileTimeToUTC converts a Windows FILETIME (100ns intervals since 1601-01-01
// UTC) to a time.Time. Returns zero time on underflow/overflow.
func fileTimeToUTC(ft uint64) time.Time {
	const epochDiff = 116444736000000000 // 1601-01-01 -> 1970-01-01, in 100ns units
	if ft < epochDiff {
		return time.Time{}
	}
	diff := ft - epochDiff
	if diff > uint64(math.MaxInt64/100) {
		return time.Time{}
	}
	return time.Unix(0, int64(diff)*100).UTC()
}

func readHiberbootEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Power`, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()

	v, _, err := k.GetIntegerValue("HiberbootEnabled")
	if err != nil {
		return false, err
	}
	return v != 0, nil
}

// collectEventLog queries the System and Application channels for exactly
// the EventID/Provider combinations classifyWindowsEvent knows about, bounded
// to [from, to]. Access or service failures become warnings, never errors —
// the caller still gets whatever the registry baseline provided.
func collectEventLog(ctx context.Context, from, to time.Time) ([]Event, []output.Warning) {
	if !evtAvailable() {
		return nil, []output.Warning{{
			Section: "power",
			Message: "Windows Event Log API недоступен на этой системе — история включений/выключений ограничена данными реестра.",
		}}
	}

	query, err := buildEventQueryXML(from, to)
	if err != nil {
		return nil, []output.Warning{{Section: "power", Message: "Не удалось построить запрос к журналу событий: " + err.Error()}}
	}

	h, err := evtQuery(query)
	if err != nil {
		return nil, []output.Warning{{
			Section: "power",
			Message: "Журнал событий Windows недоступен: " + err.Error(),
			OSHint:  "Часть данных о сбоях и сне требует прав администратора или работающей службы Windows Event Log (EventLog).",
		}}
	}
	defer evtClose(h)

	var events []Event
	var warns []output.Warning
	seen := 0
	for {
		if err := ctx.Err(); err != nil {
			warns = append(warns, output.Warning{Section: "power", Message: "Опрос журнала событий прерван по таймауту, часть истории может быть неполной."})
			break
		}
		batch, err := evtNext(h, 64)
		if err != nil {
			warns = append(warns, output.Warning{Section: "power", Message: "Чтение журнала событий остановлено раньше времени: " + err.Error()})
			break
		}
		if len(batch) == 0 {
			break
		}
		for _, eh := range batch {
			seen++
			xmlDoc, rErr := evtRenderXML(eh)
			evtClose(eh)
			if rErr != nil {
				continue
			}
			ev, pErr := parseWinEventXML(xmlDoc)
			if pErr == nil {
				events = append(events, ev)
			}
		}
		if seen >= maxWinEvents {
			warns = append(warns, output.Warning{Section: "power", Message: fmt.Sprintf("Достигнут предел в %d записей журнала за один запрос; период мог быть просмотрен не полностью.", maxWinEvents)})
			break
		}
	}

	return events, warns
}

// xmlEscapeCompare escapes only < and > as the named entities &lt;/&gt;, for
// embedding a "SystemTime>='...' and SystemTime<='...'" comparison inside
// Select element text.
//
// This is deliberately NOT encoding/xml.Marshal: verified live against this
// machine's Event Log service that Marshal's numeric apostrophe entity
// (&#39;) makes EvtQuery reject the whole query as invalid, while a literal
// apostrophe plus the named &lt;/&gt; entities is accepted. The provider
// names and EventIDs below are all fixed, XML-safe literals we control, so
// hand-building this string is exact, not merely convenient.
func xmlEscapeCompare(s string) string {
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// buildEventQueryXML builds the structured <QueryList> Windows expects,
// selecting exactly the System/Application EventID+Provider combinations
// classifyWindowsEvent recognises, bounded to [from, to].
func buildEventQueryXML(from, to time.Time) (string, error) {
	fromStr, toStr := from.UTC().Format(winTimeLayout), to.UTC().Format(winTimeLayout)
	timeBound := fmt.Sprintf("TimeCreated[@SystemTime>='%s' and @SystemTime<='%s']", fromStr, toStr)

	systemPredicate := "(" +
		"(Provider[@Name='EventLog'] and (EventID=6005 or EventID=6006 or EventID=6008)) or " +
		"(Provider[@Name='User32'] and EventID=1074) or " +
		"(Provider[@Name='Microsoft-Windows-Kernel-Power'] and (EventID=41 or EventID=42)) or " +
		"(Provider[@Name='Microsoft-Windows-Power-Troubleshooter'] and EventID=1) or " +
		"(Provider[@Name='Microsoft-Windows-WER-SystemErrorReporting'] and EventID=1001) or " +
		"(Provider[@Name='Display'] and EventID=4101) or " +
		"Provider[@Name='Microsoft-Windows-WHEA-Logger'] or " +
		"(Provider[@Name='Microsoft-Windows-Kernel-PnP'] and EventID=219) or " +
		"(Provider[@Name='Service Control Manager'] and (EventID=7000 or EventID=7001 or EventID=7009 or " +
		"EventID=7011 or EventID=7022 or EventID=7023 or EventID=7024 or EventID=7026 or EventID=7031 or EventID=7034))" +
		") and " + timeBound
	appPredicate := "((Provider[@Name='Application Error'] and EventID=1000) or " +
		"(Provider[@Name='Application Hang'] and EventID=1002)) and " + timeBound

	query := `<QueryList><Query Id="0">` +
		`<Select Path="System">*[System[` + xmlEscapeCompare(systemPredicate) + `]]</Select>` +
		`<Select Path="Application">*[System[` + xmlEscapeCompare(appPredicate) + `]]</Select>` +
		`</Query></QueryList>`
	return query, nil
}
