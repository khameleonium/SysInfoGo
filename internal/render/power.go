package render

import (
	"fmt"
	"strings"

	"github.com/user/sysinfogo/internal/locale"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/power"
)

// defaultTimelineRows bounds how many timeline entries are printed to a
// terminal by default — full is true for a file export or when the user asked
// for everything.
const defaultTimelineRows = 20

var powerEventLabel = map[power.EventType]string{
	power.EventBoot:                  "Загрузка ОС",
	power.EventShutdownClean:         "Штатное выключение",
	power.EventShutdownUnexpected:    "Нештатное завершение",
	power.EventCrash:                 "Критический сбой",
	power.EventSleepEnter:            "Уход в сон",
	power.EventSleepExit:             "Пробуждение",
	power.EventDriverOrHardwareFault: "Сбой драйвера/оборудования",
	power.EventServiceFault:          "Сбой службы",
	power.EventAppCrash:              "Падение приложения",
	power.EventAppHang:               "Зависание приложения",
}

func powerLabel(t power.EventType) string {
	if s, ok := powerEventLabel[t]; ok {
		return locale.T(s)
	}
	return string(t)
}

func (f *TextFormatter) powerEventColor(t power.EventType, s string) string {
	switch t {
	case power.EventCrash, power.EventShutdownUnexpected, power.EventDriverOrHardwareFault, power.EventServiceFault, power.EventAppCrash, power.EventAppHang:
		return f.red(s)
	case power.EventSleepEnter, power.EventSleepExit:
		return f.cyan(s)
	default:
		return f.green(s)
	}
}

// FormatPower renders a power.Report: only facts returned by OS sources, with
// explicit warnings whenever a source is unavailable. full=true prints the
// entire timeline without truncating multi-line event messages (file export).
func (f *TextFormatter) FormatPower(r *power.Report, full bool) string {
	if r == nil {
		return ""
	}
	var b strings.Builder

	b.WriteString(f.sectionTitle("ДИАГНОСТИКА ПИТАНИЯ И СБОЕВ"))
	b.WriteString(fmt.Sprintf("  %s %s — %s\n\n",
		f.label("Период:"), r.Stats.From.Local().Format("2006-01-02 15:04"), r.Stats.To.Local().Format("2006-01-02 15:04")))

	if r.CoverageFrom == nil {
		b.WriteString("  " + f.yellow(locale.T("За этот период не найдено ни одной записи ни в одном из доступных источников — журнал может быть очищен, ротирован или ограничен по сроку хранения.")) + "\n\n")
	} else if r.RequestTruncated {
		b.WriteString(fmt.Sprintf("  %s %s\n\n",
			f.yellow(locale.T("Внимание:")),
			fmt.Sprintf("самая старая найденная запись за период от %s (ранее событий не зафиксировано либо журнал был ротирован/очищен).", r.CoverageFrom.Local().Format("2006-01-02 15:04"))))
	}

	if r.CurrentSession != nil {
		b.WriteString(f.label("Текущая сессия:") + "\n")
		kind := "неизвестно, как началась текущая сессия"
		switch r.CurrentSession.Type {
		case power.EventBoot:
			kind = "полное включение"
		case power.EventSleepExit:
			kind = "выход из сна (пробуждение)"
		}
		b.WriteString(fmt.Sprintf("    %s — %s (%s)\n", r.CurrentSession.Timestamp.Local().Format("2006-01-02 15:04:05"), locale.T(kind), r.CurrentSession.Source))
		if len(r.CurrentSession.NearbyErrors) == 0 {
			b.WriteString("    " + f.green(locale.T("Рядом с началом сессии проблем не обнаружено.")) + "\n")
		} else {
			b.WriteString("    " + f.red(locale.T("Рядом с началом сессии обнаружены проблемы:")) + "\n")
			for _, e := range r.CurrentSession.NearbyErrors {
				b.WriteString("      - " + f.powerEventColor(e.Type, powerLabel(e.Type)+": "+firstLine(e.Message)) + "\n")
			}
		}
	} else {
		b.WriteString("  " + f.yellow(locale.T("Не удалось определить, как началась текущая сессия (нет ни одной записи о загрузке/пробуждении в доступных источниках).")) + "\n")
	}
	b.WriteString("\n")

	s := r.Stats
	b.WriteString(f.label("Статистика за период:") + "\n")
	b.WriteString(fmt.Sprintf("    %-30s %d\n", locale.T("Загрузок:"), s.Boots))
	b.WriteString(fmt.Sprintf("    %-30s %d\n", locale.T("Штатных выключений:"), s.CleanShutdowns))
	f.writeStatLine(&b, "Нештатных завершений:", s.UnexpectedShutdowns, s.UnexpectedShutdowns > 0)
	b.WriteString(fmt.Sprintf("    %-30s %d / %d\n", locale.T("Уходов в сон / пробуждений:"), s.SleepEnters, s.SleepExits))
	f.writeStatLine(&b, "Критических сбоев:", s.Crashes, s.Crashes > 0)
	f.writeStatLine(&b, "Сбоев драйверов/оборудования:", s.DriverOrHardwareFaults, s.DriverOrHardwareFaults > 0)
	f.writeStatLine(&b, "Сбоев служб:", s.ServiceFaults, s.ServiceFaults > 0)
	f.writeStatLine(&b, "Падений приложений:", s.AppCrashes, s.AppCrashes > 0)
	f.writeStatLine(&b, "Зависаний приложений:", s.AppHangs, s.AppHangs > 0)
	b.WriteString("\n")

	if len(r.Warnings) > 0 {
		b.WriteString(f.cyan(locale.T("Предупреждения:")) + "\n")
		for _, w := range r.Warnings {
			b.WriteString(fmt.Sprintf("  [!] %s\n", w.Message))
			if w.OSHint != "" {
				b.WriteString(fmt.Sprintf("      %s\n", w.OSHint))
			}
		}
		b.WriteString("\n")
	}

	if len(r.Timeline) > 0 {
		b.WriteString(f.green(fmt.Sprintf("%s (%d):", locale.T("Хронология"), len(r.Timeline))) + "\n")
		rows := r.Timeline
		limited := !full && len(rows) > defaultTimelineRows
		if limited {
			rows = rows[len(rows)-defaultTimelineRows:]
		}
		for i := len(rows) - 1; i >= 0; i-- {
			e := rows[i]
			line := fmt.Sprintf("%s  %-30s  %s", e.Timestamp.Local().Format("2006-01-02 15:04:05"), powerLabel(e.Type), e.Source)
			if e.Code != "" {
				line += "  [" + e.Code + "]"
			}
			b.WriteString("    " + f.powerEventColor(e.Type, line) + "\n")
			if msg := strings.TrimSpace(e.Message); msg != "" {
				if full {
					for _, ml := range strings.Split(msg, "\n") {
						if ml = strings.TrimSpace(ml); ml != "" {
							b.WriteString("        " + f.dim(ml) + "\n")
						}
					}
				} else {
					b.WriteString("        " + f.dim(output.Truncate(firstLine(msg), 160)) + "\n")
				}
			}
		}
		if limited {
			hint := fmt.Sprintf("… показаны последние %d из %d. Полная хронология: --power-out <файл>, --all-processes или --json.", defaultTimelineRows, len(r.Timeline))
			b.WriteString("    " + f.dim(hint) + "\n")
		}
	}

	return b.String()
}

func (f *TextFormatter) writeStatLine(b *strings.Builder, label string, n int, warn bool) {
	val := fmt.Sprintf("%d", n)
	if warn {
		val = f.red(val)
	}
	fmt.Fprintf(b, "    %-30s %s\n", locale.T(label), val)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
