package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/user/sysinfogo/internal/collect"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/locale"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/power"
	"github.com/user/sysinfogo/internal/render"
	"github.com/user/sysinfogo/internal/storage"
	"github.com/user/sysinfogo/internal/tui"
	"github.com/user/sysinfogo/internal/watch"
	"github.com/user/sysinfogo/internal/web"
)

// version is overridable at build time with:
//
//	-ldflags "-X main.version=X.Y.Z"
var version = "1.9.0"

const maxPowerDays = 3650

var (
	appCfg       *Config
	appCfgErr    error
	appLocaleErr error

	flagCPU          bool
	flagRAM          bool
	flagStorage      bool
	flagGPU          bool
	flagNetwork      bool
	flagMotherboard  bool
	flagProcesses    bool
	flagBattery      bool
	flagAll          bool
	flagAllProcesses bool
	flagSummary      bool
	flagWatch        bool
	flagTUI          bool
	flagInterval     time.Duration
	flagNoColor      bool
	flagJSON         bool
	flagVerbose      bool
	flagHelp         bool
	flagVersion      bool
	flagUnits        string
	flagLog          string
	flagLogAppend    bool
	flagWeb          bool
	flagPort         string
	flagHost         string
	flagLocal        bool
	flagHTML         string
	flagInitConfig   bool
	flagInitLocale   bool
	flagSmart        string
	flagDiagnostic   bool
	flagPower        bool
	flagPowerDays    int
	flagPowerOut     string
)

func init() {
	appCfg, appCfgErr = loadConfig()
	appLocaleErr = locale.Load()

	flag.BoolVar(&flagDiagnostic, "diagnostic", false, "")
	flag.BoolVar(&flagDiagnostic, "d", false, "")

	flag.BoolVar(&flagPower, "power", false, "")
	flag.IntVar(&flagPowerDays, "power-days", 7, "")
	flag.StringVar(&flagPowerOut, "power-out", "", "")

	flag.StringVar(&flagSmart, "smart", "", "")
	flag.StringVar(&flagSmart, "sm", "", "")

	flag.BoolVar(&flagCPU, "cpu", false, "")
	flag.BoolVar(&flagCPU, "c", false, "")

	flag.BoolVar(&flagRAM, "ram", false, "")
	flag.BoolVar(&flagRAM, "r", false, "")

	flag.BoolVar(&flagStorage, "storage", false, "")
	flag.BoolVar(&flagStorage, "s", false, "")

	flag.BoolVar(&flagGPU, "gpu", false, "")
	flag.BoolVar(&flagGPU, "g", false, "")

	flag.BoolVar(&flagNetwork, "network", false, "")
	flag.BoolVar(&flagNetwork, "n", false, "")

	flag.BoolVar(&flagMotherboard, "motherboard", false, "")
	flag.BoolVar(&flagMotherboard, "m", false, "")

	flag.BoolVar(&flagProcesses, "processes", false, "")
	flag.BoolVar(&flagProcesses, "p", false, "")

	flag.BoolVar(&flagBattery, "battery", false, "")
	flag.BoolVar(&flagBattery, "b", false, "")

	flag.BoolVar(&flagAll, "all", false, "")
	flag.BoolVar(&flagAll, "a", false, "")

	flag.BoolVar(&flagAllProcesses, "all-processes", false, "")

	flag.BoolVar(&flagSummary, "summary", false, "")

	flag.BoolVar(&flagWatch, "watch", false, "")
	flag.BoolVar(&flagWatch, "w", false, "")
	flag.BoolVar(&flagTUI, "tui", false, "")
	flag.BoolVar(&flagTUI, "t", false, "")
	flag.DurationVar(&flagInterval, "interval", time.Duration(appCfg.WatchInterval)*time.Second, "")

	flag.BoolVar(&flagNoColor, "no-color", appCfg.NoColor, "")
	flag.BoolVar(&flagJSON, "json", false, "")
	flag.BoolVar(&flagJSON, "j", false, "")
	flag.BoolVar(&flagVerbose, "verbose", false, "")
	flag.BoolVar(&flagVerbose, "v", false, "")
	flag.StringVar(&flagUnits, "units", appCfg.Units, "")
	flag.StringVar(&flagLog, "log", "", "")
	flag.BoolVar(&flagLogAppend, "log-append", false, "")
	flag.BoolVar(&flagWeb, "web", false, "")
	flag.StringVar(&flagPort, "port", appCfg.WebPort, "")
	flag.StringVar(&flagPort, "P", appCfg.WebPort, "")
	flag.StringVar(&flagHost, "host", "0.0.0.0", "")
	flag.StringVar(&flagHost, "bind", "0.0.0.0", "")
	flag.BoolVar(&flagLocal, "local", false, "")
	flag.BoolVar(&flagLocal, "l", false, "")
	flag.StringVar(&flagHTML, "html", "", "")
	flag.BoolVar(&flagHelp, "help", false, "")
	flag.BoolVar(&flagHelp, "h", false, "")
	flag.BoolVar(&flagVersion, "version", false, "")
	flag.BoolVar(&flagInitConfig, "init-config", false, "")
	flag.BoolVar(&flagInitLocale, "init-locale", false, "")

	flag.Usage = func() { writeUsage(flag.CommandLine.Output()) }
}

// normalizeSmartArgs turns bare `-smart`, `--smart`, `-sm`, `--sm` (when no
// positional disk argument follows) into `-smart=all`, while skipping values of
// other value-taking flags and stopping at `--`.
func normalizeSmartArgs(args []string) []string {
	valueFlags := map[string]bool{
		"-interval": true, "--interval": true,
		"-units": true, "--units": true,
		"-log": true, "--log": true,
		"-port": true, "--port": true, "-P": true, "--P": true,
		"-host": true, "--host": true, "-bind": true, "--bind": true,
		"-html": true, "--html": true,
		"-power-days": true, "--power-days": true,
		"-power-out": true, "--power-out": true,
	}

	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if i > 0 && arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if i > 0 && valueFlags[arg] && i+1 < len(args) {
			out = append(out, arg, args[i+1])
			i++
			continue
		}
		if i > 0 && (arg == "-smart" || arg == "--smart" || arg == "-sm" || arg == "--sm") {
			if i+1 >= len(args) || isFlagToken(args[i+1]) {
				out = append(out, "-smart=all")
				continue
			}
		}
		out = append(out, arg)
	}
	return out
}

// isFlagToken reports whether s looks like another CLI flag (e.g. "-j", "--all")
// rather than a negative number (e.g. "-1").
func isFlagToken(s string) bool {
	if !strings.HasPrefix(s, "-") || s == "-" {
		return false
	}
	if _, err := strconv.Atoi(s); err == nil {
		return false
	}
	return true
}

func main() {
	enableVTProcessing()

	os.Args = normalizeSmartArgs(os.Args)
	flag.Parse()

	if flagHelp {
		writeUsage(os.Stdout)
		return
	}
	if flagVersion {
		fmt.Printf("sysinfogo v%s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}
	if flagInitConfig {
		target := "sysinfogo_config.json"
		if err := SaveDefaultConfig(target); err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка создания конфигурации %s: %v\n", target, err)
			os.Exit(1)
		}
		abs, _ := filepath.Abs(target)
		fmt.Printf("Создан файл конфигурации: %s\n", abs)
		return
	}
	if flagInitLocale {
		target := "sysinfogo_locale.json"
		if err := locale.SaveDefault(target); err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка создания словаря %s: %v\n", target, err)
			os.Exit(1)
		}
		abs, _ := filepath.Abs(target)
		fmt.Printf("Создан файл локализации: %s\n", abs)
		return
	}

	if flagVerbose {
		if appCfgErr != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка чтения sysinfogo_config.json: %v\n", appCfgErr)
		}
		if appLocaleErr != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка чтения sysinfogo_locale.json: %v\n", appLocaleErr)
		}
	}

	warnIgnoredFlags()

	// A non-positive interval (bad config or `--interval 0`) would panic
	// time.NewTicker in watch/tui/web. Fall back to the documented default.
	if flagInterval <= 0 {
		flagInterval = 2 * time.Second
	}

	envNoColor := os.Getenv("NO_COLOR") != ""
	noColor := flagNoColor || envNoColor || flagJSON || !output.IsTTY() || !vtAvailable()
	if noColor {
		output.DisableColors()
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if flagDiagnostic {
		runDiagnostic(ctx, noColor)
		return
	}

	if flagPower {
		runPower(ctx, noColor)
		return
	}

	if flagSmart != "" {
		runSmart(ctx, flagSmart)
		return
	}

	if flagWatch {
		runWatch(ctx, noColor)
		return
	}
	if flagTUI {
		runTUI(ctx)
		return
	}
	if flagWeb {
		runWeb(ctx)
		return
	}

	sections := selectedSections()
	if flagHTML != "" && !flagAll && !flagSummary && len(sectionsFromFlags()) == 0 {
		sections = collect.Names
	}
	results, warnings := collect.Run(ctx, sections)

	aggr := &output.AggregatedData{
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Hostname:     hostname(),
		OS:           fmt.Sprintf("%s %s", runtime.GOOS, runtime.GOARCH),
		IsAdmin:      checkAdmin(),
		SectionOrder: sections,
		Sections:     results,
		Warnings:     warnings,
	}

	if flagHTML != "" {
		htmlPayload := make(map[string]any, len(aggr.Sections)+2)
		for k, v := range aggr.Sections {
			htmlPayload[k] = v
		}
		htmlPayload["warnings"] = aggr.Warnings
		htmlPayload["timestamp"] = time.Now().Format("2006-01-02 15:04:05")
		if err := web.GenerateHTML(htmlPayload, flagHTML); err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка экспорта HTML: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("HTML-отчёт сохранён в %s\n", flagHTML)
		return
	}

	var formatter output.Formatter
	if flagJSON {
		formatter = output.NewJSONFormatter(true)
	} else {
		formatter = render.NewTextFormatter(!noColor, flagVerbose, flagUnits, flagAllProcesses)
	}

	fmt.Print(formatter.Format(aggr))
}

func warnIgnoredFlags() {
	if !flagPower && flagPowerOut != "" {
		fmt.Fprintln(os.Stderr, "Предупреждение: флаг --power-out работает только вместе с --power и был проигнорирован.")
	}
	if !flagWatch && (flagLog != "" || flagLogAppend) {
		fmt.Fprintln(os.Stderr, "Предупреждение: флаги --log / --log-append работают только в режиме -w/--watch и были проигнорированы.")
	}
	if flagHTML != "" && (flagWeb || flagTUI || flagWatch || flagDiagnostic || flagPower || flagSmart != "") {
		fmt.Fprintln(os.Stderr, "Предупреждение: флаг --html несовместим с выбранным интерактивным/специальным режимом и был проигнорирован.")
	}
}

func runWeb(ctx context.Context) {
	sections := collect.Names

	hostAddr := flagHost
	if flagLocal {
		hostAddr = "127.0.0.1"
	}
	if hostAddr == "" {
		hostAddr = "0.0.0.0"
	}

	portStr := flagPort
	if portStr == "" {
		portStr = appCfg.WebPort
	}
	if portStr == "" {
		portStr = "8080"
	}

	server := web.NewServer(hostAddr, portStr, checkAdmin(), func(reqCtx context.Context) (map[string]any, []output.Warning) {
		return collect.Run(reqCtx, sections)
	})
	if err := server.Start(ctx, flagInterval); err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка веб-сервера: %v\n", err)
		os.Exit(1)
	}
}

// sectionsFromFlags returns the section names explicitly requested via
// per-section flags, in canonical order.
func sectionsFromFlags() []string {
	want := map[string]bool{
		"cpu": flagCPU, "memory": flagRAM, "storage": flagStorage, "gpu": flagGPU,
		"network": flagNetwork, "motherboard": flagMotherboard,
		"processes": flagProcesses, "battery": flagBattery,
	}
	var sections []string
	for _, name := range collect.Names {
		if want[name] {
			sections = append(sections, name)
		}
	}
	return sections
}

func selectedSections() []string {
	if flagAll {
		return collect.Names
	}
	sections := sectionsFromFlags()
	if flagSummary || len(sections) == 0 {
		return []string{"summary"}
	}
	return sections
}

func runTUI(ctx context.Context) {
	app := tui.NewApp(flagInterval, flagAllProcesses, appCfg.BackgroundNetworkHistory, func(reqCtx context.Context) (map[string]any, []output.Warning) {
		return collect.Run(reqCtx, collect.Names)
	})
	if err := app.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка TUI: %v\n", err)
		os.Exit(1)
	}
}

func runWatch(ctx context.Context, noColor bool) {
	sections := watchSections()
	w, err := watch.New(flagInterval, flagJSON, noColor, flagVerbose, flagUnits, flagLog, flagLogAppend, sections, flagAllProcesses)
	if err != nil {
		fmt.Fprintf(os.Stderr, "watch: %v\n", err)
		os.Exit(1)
	}

	w.Run(ctx,
		func(reqCtx context.Context) (map[string]any, []output.Warning) {
			return collect.Run(reqCtx, sections)
		},
	)
}

func watchSections() []string {
	if flagAll {
		return collect.Names
	}
	sections := sectionsFromFlags()
	if len(sections) == 0 {
		return []string{"cpu", "memory", "processes"}
	}
	return sections
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}

func checkAdmin() bool {
	return isAdmin()
}

func writeUsage(w io.Writer) {
	var b strings.Builder
	t := locale.T

	b.WriteString(t("SysInfoGo — кроссплатформенная утилита мониторинга системы") + "\n\n")
	b.WriteString(t("Использование: sysinfogo [флаги]") + "\n\n")
	b.WriteString(t("Флаги:") + "\n")
	b.WriteString("  -a, --all                " + t("Вывести все разделы") + "\n")
	b.WriteString("  -c, --cpu                " + t("Информация о процессоре") + "\n")
	b.WriteString("  -r, --ram                " + t("Информация об оперативной памяти") + "\n")
	b.WriteString("  -s, --storage            " + t("Накопители и S.M.A.R.T.") + "\n")
	b.WriteString("  -sm, --smart [id]        " + t("Полная SMART-информация накопителя (например: -smart a, -smart 0)") + "\n")
	b.WriteString("  -g, --gpu                " + t("Информация о видеоадаптерах") + "\n")
	b.WriteString("  -n, --network            " + t("Сетевые интерфейсы и статистика") + "\n")
	b.WriteString("  -m, --motherboard        " + t("Материнская плата и BIOS/UEFI") + "\n")
	b.WriteString("  -p, --processes          " + t("Топ процессов по CPU и RAM") + "\n")
	b.WriteString("      --all-processes      " + t("Отобразить все процессы (вместо топ 10)") + "\n")
	b.WriteString("  -b, --battery            " + t("Информация о батарее") + "\n")
	b.WriteString("  -d, --diagnostic         " + t("Глубокая диагностика датчиков, подсистем и прав доступа") + "\n")
	b.WriteString("      --power              " + t("Диагностика включений/выключений/сна и сбоев по журналам ОС") + "\n")
	b.WriteString("      --power-days <n>     " + t("Глубина анализа для --power в днях (по умолчанию 7)") + "\n")
	b.WriteString("      --power-out <файл>   " + t("Сохранить отчёт --power в файл вместо вывода в терминал") + "\n")
	b.WriteString("  -w, --watch              " + t("Режим реального времени (текстовый, обновление в терминале)") + "\n")
	b.WriteString("  -t, --tui                " + t("Интерактивный TUI дашборд в терминале") + "\n")
	b.WriteString("      --web                " + t("Запустить веб-дашборд (открыть в браузере)") + "\n")
	b.WriteString("  -P, --port <n>           " + t("Порт веб-сервера (по умолчанию 8080)") + "\n")
	b.WriteString("      --host <addr>        " + t("Хост связывания веб-сервера (по умолчанию 0.0.0.0)") + "\n")
	b.WriteString("  -l, --local              " + t("Запуск веб-сервера чисто локально (127.0.0.1)") + "\n")
	b.WriteString("      --interval <dur>     " + t("Интервал обновления (по умолчанию 2s)") + "\n")
	b.WriteString("  -j, --json               " + t("Вывод в формате JSON") + "\n")
	b.WriteString("  -v, --verbose            " + t("Подробный вывод с диагностикой") + "\n")
	b.WriteString("      --no-color           " + t("Отключить цветной вывод") + "\n")
	b.WriteString("      --units <u>          " + t("Единицы измерения: auto, mb, gb (по умолчанию auto)") + "\n")
	b.WriteString("      --log <файл>         " + t("Путь к CSV-файлу для записи метрик") + "\n")
	b.WriteString("      --log-append         " + t("Дописывать в CSV-файл вместо перезаписи") + "\n")
	b.WriteString("      --summary            " + t("Общая сводка (по умолчанию)") + "\n")
	b.WriteString("      --html <файл>        " + t("Сохранить автономный HTML-отчёт и выйти") + "\n")
	b.WriteString("      --init-config        " + t("Создать sysinfogo_config.json со значениями по умолчанию") + "\n")
	b.WriteString("      --init-locale        " + t("Создать sysinfogo_locale.json со словарём для перевода") + "\n")
	b.WriteString("  -h, --help               " + t("Справка") + "\n")
	b.WriteString("      --version            " + t("Версия утилиты") + "\n\n")
	b.WriteString(t("Примеры:") + "\n")
	b.WriteString("  sysinfogo                                                " + t("# Краткая сводка о системе") + "\n")
	b.WriteString("  sysinfogo -a                                             " + t("# Все разделы, подробно") + "\n")
	b.WriteString("  sysinfogo -s                                             " + t("# Накопители со списком индексов a), b)") + "\n")
	b.WriteString("  sysinfogo --smart a                                      " + t("# Полный SMART-отчёт для накопителя a)") + "\n")
	b.WriteString("  sysinfogo --cpu --ram                                    " + t("# Только процессор и память") + "\n")
	b.WriteString("  sysinfogo -a --json                                      " + t("# Все разделы в JSON (для скриптов)") + "\n")
	b.WriteString("  sysinfogo -d                                             " + t("# Диагностика: что видят датчики и хватает ли прав") + "\n")
	b.WriteString("  sysinfogo --power                                        " + t("# Включения/выключения/сон/сбои за последние 7 дней") + "\n")
	b.WriteString("  sysinfogo --power --power-days 30 --power-out power.txt  " + t("# То же за 30 дней в файл") + "\n")
	b.WriteString("  sysinfogo -t                                             " + t("# Интерактивный дашборд в терминале") + "\n")
	b.WriteString("  sysinfogo --web -l                                       " + t("# Веб-дашборд только для этого компьютера (127.0.0.1:8080)") + "\n")
	b.WriteString("  sysinfogo -w -c -g --interval 5s                         " + t("# CPU+GPU в реальном времени, раз в 5 секунд") + "\n")
	b.WriteString("  sysinfogo -a --html report.html                          " + t("# Автономный HTML-отчёт одним файлом") + "\n")
	fmt.Fprint(w, b.String())
}

func smartDiskTag(i int) string {
	if i < 26 {
		return fmt.Sprintf("[%c]", 'a'+i)
	}
	return fmt.Sprintf("[%d]", i+1)
}

func runSmart(ctx context.Context, target string) {
	sInfo, _, err := storage.Collect(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка сбора информации о накопителях: %v\n", err)
		os.Exit(1)
	}

	var nonRAMDisks []storage.DiskInfo
	for _, d := range sInfo.Disks {
		if !d.IsRAMDisk {
			nonRAMDisks = append(nonRAMDisks, d)
		}
	}

	if len(nonRAMDisks) == 0 {
		fmt.Fprintln(os.Stderr, "Накопители не обнаружены.")
		os.Exit(1)
	}

	t := strings.ToLower(strings.TrimSpace(target))

	if t == "all" {
		for i, d := range nonRAMDisks {
			fmt.Printf("=== Накопитель %s: %s ===\n", smartDiskTag(i), d.Model)
			fmt.Println(storage.GetSmartReport(ctx, d))
		}
		return
	}

	var targetDisk *storage.DiskInfo

	if len(t) == 1 && t[0] >= 'a' && t[0] <= 'z' {
		idx := int(t[0] - 'a')
		if idx >= 0 && idx < len(nonRAMDisks) {
			targetDisk = &nonRAMDisks[idx]
		}
	}

	if targetDisk == nil {
		if idx, err := strconv.Atoi(t); err == nil {
			if idx >= 0 && idx < len(nonRAMDisks) {
				targetDisk = &nonRAMDisks[idx]
			}
		}
	}

	if targetDisk == nil {
		for i, d := range nonRAMDisks {
			if strings.EqualFold(d.DeviceName, t) || strings.EqualFold("/dev/"+d.DeviceName, t) {
				targetDisk = &nonRAMDisks[i]
				break
			}
			for _, p := range d.Partitions {
				pName := strings.TrimRight(strings.TrimRight(p.MountPoint, `\`), `:`)
				if strings.EqualFold(pName, t) || strings.EqualFold(p.MountPoint, t) {
					targetDisk = &nonRAMDisks[i]
					break
				}
			}
		}
	}

	if targetDisk == nil {
		fmt.Fprintf(os.Stderr, "Накопитель %q не найден.\n\n", target)
		fmt.Fprintln(os.Stderr, "Доступные накопители:")
		for i, d := range nonRAMDisks {
			fmt.Fprintf(os.Stderr, "  %s %s (%.1f GB)\n", smartDiskTag(i), d.Model, d.SizeGB)
		}
		fmt.Fprintln(os.Stderr, "\nПример использования: sysinfogo --smart a")
		os.Exit(1)
	}

	fmt.Println(storage.GetSmartReport(ctx, *targetDisk))
}

func runDiagnostic(ctx context.Context, noColor bool) {
	if !flagJSON {
		fmt.Fprintln(os.Stderr, "Запуск глубокой диагностики датчиков, подсистем и прав SysInfoGo...")
	}
	diagResult := diagnostic.Run(ctx)
	if flagJSON {
		b, err := json.MarshalIndent(diagResult, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "diagnostic: ошибка сериализации в JSON: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(b))
		return
	}
	formatter := render.NewTextFormatter(!noColor, flagVerbose, flagUnits, flagAllProcesses)
	fmt.Print(formatter.FormatDiagnostic(diagResult))
}

func runPower(ctx context.Context, noColor bool) {
	days := flagPowerDays
	if days < 1 || days > maxPowerDays {
		fmt.Fprintf(os.Stderr, "power: некорректное значение --power-days=%d (допустимо от 1 до %d)\n", days, maxPowerDays)
		os.Exit(1)
	}
	to := time.Now()
	from := to.AddDate(0, 0, -days)

	report, err := power.Collect(ctx, from, to)
	if err != nil {
		fmt.Fprintf(os.Stderr, "power: %v\n", err)
		os.Exit(1)
	}

	var text string
	if flagJSON {
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "power: ошибка сериализации в JSON: %v\n", err)
			os.Exit(1)
		}
		text = string(b) + "\n"
	} else {
		full := flagPowerOut != "" || flagAllProcesses
		// Never write ANSI color escapes into an exported file even when stdout is a TTY.
		useColor := !noColor && flagPowerOut == ""
		formatter := render.NewTextFormatter(useColor, flagVerbose, flagUnits, flagAllProcesses)
		text = formatter.FormatPower(report, full)
	}

	if flagPowerOut != "" {
		if err := os.WriteFile(flagPowerOut, []byte(text), 0600); err != nil {
			fmt.Fprintf(os.Stderr, "power: не удалось записать %s: %v\n", flagPowerOut, err)
			os.Exit(1)
		}
		fmt.Printf("Отчёт сохранён в %s\n", flagPowerOut)
		return
	}
	fmt.Print(text)
}
