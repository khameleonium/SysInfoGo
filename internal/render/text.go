package render

import (
	"fmt"
	"sort"
	"strings"

	"github.com/user/sysinfogo/internal/battery"
	"github.com/user/sysinfogo/internal/cpu"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/gpu"
	"github.com/user/sysinfogo/internal/locale"
	mem "github.com/user/sysinfogo/internal/memory"
	"github.com/user/sysinfogo/internal/motherboard"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/processes"
	"github.com/user/sysinfogo/internal/storage"
	"github.com/user/sysinfogo/internal/summary"
)

type TextFormatter struct {
	UseColor     bool
	Verbose      bool
	Units        string
	AllProcesses bool
}

func NewTextFormatter(useColor, verbose bool, units string, allProcesses bool) *TextFormatter {
	return &TextFormatter{UseColor: useColor, Verbose: verbose, Units: units, AllProcesses: allProcesses}
}

// Per-formatter ANSI helpers strictly honor f.UseColor so plain-text exports
// (--power-out, /api/export/txt, TUI) never leak raw ANSI escape codes even
// when stdout is a color TTY.
func (f *TextFormatter) paint(code, s string) string {
	if !f.UseColor || code == "" {
		return s
	}
	return code + s + output.ColorReset
}

func (f *TextFormatter) green(s string) string  { return f.paint(output.ColorGreen, s) }
func (f *TextFormatter) red(s string) string    { return f.paint(output.ColorRed, s) }
func (f *TextFormatter) yellow(s string) string { return f.paint(output.ColorYellow, s) }
func (f *TextFormatter) cyan(s string) string   { return f.paint(output.ColorCyan, s) }
func (f *TextFormatter) dim(s string) string    { return f.paint(output.ColorDim, s) }
func (f *TextFormatter) bold(s string) string   { return f.paint(output.ColorBold, s) }

func (f *TextFormatter) tempColor(temp float64, s string) string {
	switch {
	case temp > 80:
		return f.red(s)
	case temp > 60:
		return f.yellow(s)
	default:
		return f.green(s)
	}
}

func (f *TextFormatter) sectionTitle(name string) string {
	title := "══════ " + locale.T(name) + " ══════"
	if !f.UseColor {
		return title + "\n"
	}
	return output.ColorCyan + output.ColorBold + title + output.ColorReset + "\n"
}

func (f *TextFormatter) label(s string) string {
	return f.green(locale.T(s))
}

// paddedLabel pads the translated plain text to width runes BEFORE wrapping in
// ANSI color codes so invisible escape bytes never skew column alignment.
func (f *TextFormatter) paddedLabel(s string, width int) string {
	plain := fmt.Sprintf("%-*s", width, locale.T(s))
	return f.green(plain)
}

func (f *TextFormatter) formatGBValue(gb float64) string {
	return output.FormatMB(gb*1024, f.Units)
}

func (f *TextFormatter) Format(data *output.AggregatedData) string {
	if data == nil {
		return ""
	}
	var b strings.Builder

	for _, name := range data.SectionOrder {
		section, ok := data.Sections[name]
		if !ok || section == nil {
			continue
		}
		switch name {
		case "summary":
			f.formatSummary(&b, section)
		case "cpu":
			f.formatCPU(&b, section)
		case "memory":
			f.formatMemory(&b, section)
		case "storage":
			f.formatStorage(&b, section)
		case "gpu":
			f.formatGPU(&b, section)
		case "network":
			f.formatNetwork(&b, section)
		case "motherboard":
			f.formatMotherboard(&b, section)
		case "processes":
			f.formatProcesses(&b, section)
		case "battery":
			f.formatBattery(&b, section)
		}
		b.WriteString("\n")
	}

	if len(data.Warnings) > 0 {
		b.WriteString(f.cyan(locale.T("Предупреждения:")) + "\n")
		for _, w := range data.Warnings {
			b.WriteString(fmt.Sprintf("  [!] %s\n", w.Message))
			if w.OSHint != "" && f.Verbose {
				b.WriteString(fmt.Sprintf("      %s\n", w.OSHint))
			}
		}
	}

	if f.Verbose {
		b.WriteString("\n" + f.dim(locale.T("Отладочная информация:")) + "\n")
		b.WriteString(fmt.Sprintf("  %s %s\n", locale.T("ОС:"), data.OS))
		b.WriteString(fmt.Sprintf("  %s %v\n", locale.T("Администратор:"), data.IsAdmin))
		b.WriteString(fmt.Sprintf("  %s %s\n", locale.T("Время сбора:"), data.Timestamp))
	}

	return b.String()
}

func (f *TextFormatter) formatSummary(b *strings.Builder, section any) {
	info, ok := section.(*summary.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("СВОДКА"))

	b.WriteString(fmt.Sprintf("  %s %s", f.label("Система:"), info.OS))
	if info.Kernel != "" {
		b.WriteString(fmt.Sprintf("  |  %s %s", f.label("Ядро:"), info.Kernel))
	}
	b.WriteString(fmt.Sprintf("  |  %s %s\n", f.label("Арх:"), info.Arch))

	b.WriteString(fmt.Sprintf("  %s %s  |  %s %s\n",
		f.label("Хост:"), info.Hostname,
		f.label("Uptime:"), info.Uptime))

	b.WriteString("\n")
	cpuStr := info.CPUModel
	if info.CPUTempC > 0 {
		cpuStr += fmt.Sprintf("  |  %s %s", f.label("Temp:"), f.tempColor(info.CPUTempC, fmt.Sprintf("%.0f°C", info.CPUTempC)))
	} else {
		cpuStr += fmt.Sprintf("  |  %s %s", f.label("Temp:"), f.dim("N/A ("+locale.T("нет доступа к датчику")+")"))
	}
	b.WriteString(fmt.Sprintf("  %s %s\n", f.label("Процессор:"), cpuStr))
	physStr := locale.T("неизвестно")
	if info.CPUCores > 0 {
		physStr = fmt.Sprintf("%d", info.CPUCores)
	}
	b.WriteString(fmt.Sprintf("    %s %s %s / %d %s\n",
		f.label("Ядра:"), physStr, locale.T("физических"), info.CPULogical, locale.T("логических")))

	b.WriteString("\n")
	ramSpecStr := ""
	if info.RAMType != "" {
		ramSpecStr = " [" + info.RAMType + "]"
	}
	b.WriteString(fmt.Sprintf("  %s %s%s (%s %s, %.1f%%)\n",
		f.label("ОЗУ:"),
		f.formatGBValue(info.RAMTotalGB),
		ramSpecStr,
		locale.T("занято"),
		f.formatGBValue(info.RAMUsedGB),
		info.RAMUsagePct))

	if len(info.GPUs) > 0 {
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("  %s:\n", f.label("Графика (GPU)")))
		for _, g := range info.GPUs {
			gpuStr := orUnknown(g.Name)
			if g.VRAMMB > 0 {
				gpuStr += fmt.Sprintf(" | VRAM: %s", output.FormatMB(float64(g.VRAMMB), f.Units))
			}
			if g.TempC > 0 {
				gpuStr += fmt.Sprintf(" | Temp: %.0f°C", g.TempC)
			}
			if g.GPULoadPct > 0 {
				gpuStr += fmt.Sprintf(" | %s: %.1f%%", locale.T("Загрузка"), g.GPULoadPct)
			}
			b.WriteString(fmt.Sprintf("    %s\n", gpuStr))
		}
	} else if info.GPUModel != "" {
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Графика (GPU):", 20), info.GPUModel))
	}

	if len(info.Storages) > 0 {
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("  %s:\n", f.label("Накопители")))
		for i, s := range info.Storages {
			letterTag := diskIndexTag(i)
			tagStr := f.green(fmt.Sprintf("%-3s", letterTag))
			b.WriteString(fmt.Sprintf("    %s %-6s %s %s / %s %s\n",
				tagStr,
				s.MountPoint,
				f.formatGBValue(s.TotalGB), locale.T("всего"),
				f.formatGBValue(s.FreeGB), locale.T("свободно")))
		}
	}
}

func diskIndexTag(i int) string {
	if i < 26 {
		return fmt.Sprintf("%c)", 'a'+i)
	}
	return fmt.Sprintf("%d)", i+1)
}

func (f *TextFormatter) formatCPU(b *strings.Builder, section any) {
	info, ok := section.(*cpu.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("ПРОЦЕССОР"))
	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Модель:", 20), orUnknown(info.Model)))
	if info.Vendor != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Производитель:", 20), info.Vendor))
	}
	physStr := locale.T("неизвестно")
	if info.PhysicalCores > 0 {
		physStr = fmt.Sprintf("%d", info.PhysicalCores)
	}
	b.WriteString(fmt.Sprintf("  %s %s %s / %d %s\n", f.paddedLabel("Ядра:", 20), physStr, locale.T("физических"), info.LogicalCores, locale.T("логических")))
	if info.BaseSpeedGHz > 0 {
		b.WriteString(fmt.Sprintf("  %s %.2f GHz\n", f.paddedLabel("Базовая частота:", 20), info.BaseSpeedGHz))
	}
	if info.CurrentSpeedGHz > 0 {
		b.WriteString(fmt.Sprintf("  %s %.2f GHz\n", f.paddedLabel("Текущая частота:", 20), info.CurrentSpeedGHz))
	}
	cacheLabelUsed := false
	if info.CacheL1DataKB > 0 {
		b.WriteString(fmt.Sprintf("  %s L1: %d KB (%s), %d KB (%s)\n", f.paddedLabel("Кэш:", 20), info.CacheL1DataKB, locale.T("данные"), info.CacheL1InstKB, locale.T("инстр.")))
		cacheLabelUsed = true
	}
	if info.CacheL2KB > 0 {
		lbl := strings.Repeat(" ", 20)
		if !cacheLabelUsed {
			lbl = f.paddedLabel("Кэш:", 20)
			cacheLabelUsed = true
		}
		b.WriteString(fmt.Sprintf("  %s L2: %d KB\n", lbl, info.CacheL2KB))
	}
	if info.CacheL3KB > 0 {
		lbl := strings.Repeat(" ", 20)
		if !cacheLabelUsed {
			lbl = f.paddedLabel("Кэш:", 20)
		}
		b.WriteString(fmt.Sprintf("  %s L3: %d KB\n", lbl, info.CacheL3KB))
	}
	if info.PackageTemp > 0 {
		tempStr := fmt.Sprintf("%.1f°C", info.PackageTemp)
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Температура:", 20), f.tempColor(info.PackageTemp, tempStr)))
	} else {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Температура:", 20), f.dim("N/A ("+locale.T("нет доступа к датчику")+")")))
	}
	if info.FanSpeedRPM > 0 {
		b.WriteString(fmt.Sprintf("  %s %d RPM\n", f.paddedLabel("Кулер CPU:", 20), info.FanSpeedRPM))
	} else {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Кулер CPU:", 20), f.dim("N/A ("+locale.T("нет доступа к датчику")+")")))
	}
	if len(info.TempPerCore) > 0 {
		cores := make([]int, 0, len(info.TempPerCore))
		for c := range info.TempPerCore {
			cores = append(cores, c)
		}
		sort.Ints(cores)
		for _, core := range cores {
			temp := info.TempPerCore[core]
			tempStr := fmt.Sprintf("%.0f°C", temp)
			b.WriteString(fmt.Sprintf("  %s %s %d: %s\n", strings.Repeat(" ", 20), locale.T("Ядро"), core, f.tempColor(temp, tempStr)))
		}
	}
	b.WriteString(fmt.Sprintf("  %s %.1f%%\n", f.paddedLabel("Загрузка:", 20), info.UsagePercent))
	if len(info.UsagePerCore) > 0 {
		b.WriteString(fmt.Sprintf("  %s:\n", f.label("По ядрам")))
		for i, u := range info.UsagePerCore {
			b.WriteString(fmt.Sprintf("    %s %d: %.1f%%\n", locale.T("Ядро"), i, u))
		}
	}
	if len(info.InstructionSets) > 0 {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Инструкции:", 20), strings.Join(info.InstructionSets, ", ")))
	}
}

func (f *TextFormatter) formatMemory(b *strings.Builder, section any) {
	info, ok := section.(*mem.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("ОПЕРАТИВНАЯ ПАМЯТЬ"))
	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Всего:", 20), f.formatGBValue(info.TotalGB)))
	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Занято:", 20), f.formatGBValue(info.UsedGB)))
	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Свободно:", 20), f.formatGBValue(info.FreeGB)))
	b.WriteString(fmt.Sprintf("  %s %.1f%%\n", f.paddedLabel("Загрузка:", 20), info.UsagePercent))
	if info.BuffersCacheGB > 0 {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Буферы/Кэш:", 20), f.formatGBValue(info.BuffersCacheGB)))
	}
	if info.SwapTotalGB > 0 {
		b.WriteString(fmt.Sprintf("  %s %s / %s\n", f.paddedLabel("Swap:", 20), f.formatGBValue(info.SwapUsedGB), f.formatGBValue(info.SwapTotalGB)))
	}
	if info.Spec != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Спецификация:", 20), info.Spec))
	} else {
		if info.FormFactor != "" {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Форм-фактор:", 20), info.FormFactor))
		}
		if info.Type != "" {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Тип:", 20), info.Type))
		}
		if info.SpeedMTs > 0 {
			b.WriteString(fmt.Sprintf("  %s %d MT/s\n", f.paddedLabel("Частота:", 20), info.SpeedMTs))
		}
	}
	if info.Model != "" && !strings.Contains(info.Spec, info.Model) {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Модель/PartNo:", 20), info.Model))
	}
	if info.TotalSlots > 0 {
		b.WriteString(fmt.Sprintf("  %s %d %s, %d %s\n", f.paddedLabel("Слоты:", 20), info.TotalSlots, locale.T("всего"), info.UsedSlots, locale.T("занято")))
	}
	for _, slot := range info.Slots {
		details := ""
		if slot.FormFactor != "" {
			details += slot.FormFactor + " "
		}
		if slot.Type != "" {
			details += slot.Type + " "
		}
		if slot.SpeedMTs > 0 {
			details += fmt.Sprintf("%d MT/s ", slot.SpeedMTs)
		}
		if slot.Model != "" {
			details += fmt.Sprintf("(%s)", slot.Model)
		}
		b.WriteString(fmt.Sprintf("    %-8s %s %d GB %s\n", slot.Locator+":", slot.Manufacturer, slot.SizeGB, strings.TrimSpace(details)))
	}
}

func (f *TextFormatter) formatStorage(b *strings.Builder, section any) {
	info, ok := section.(*storage.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("НАКОПИТЕЛИ"))
	diskIdx := 0
	for _, d := range info.Disks {
		if d.IsRAMDisk {
			f.formatRAMDisk(b, d)
			continue
		}

		letterTag := diskIndexTag(diskIdx)
		diskIdx++
		tagStr := f.green(letterTag)

		mediaTag := ""
		if d.MediaType != "" {
			mediaTag = " — " + d.MediaType
		}
		hdr := fmt.Sprintf("%s | %s%s", orUnknown(d.Model), f.formatGBValue(d.SizeGB), mediaTag)
		if d.Interface != "" {
			hdr += fmt.Sprintf(" | %s", d.Interface)
		}
		if d.RPM > 0 {
			hdr += fmt.Sprintf(" | %d RPM", d.RPM)
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", tagStr, hdr))

		var idParts []string
		if d.Serial != "" {
			idParts = append(idParts, fmt.Sprintf("%s %s", locale.T("Серийный номер:"), d.Serial))
		}
		if d.FirmwareRevision != "" {
			idParts = append(idParts, fmt.Sprintf("%s %s", locale.T("Прошивка:"), d.FirmwareRevision))
		}
		if len(idParts) > 0 {
			b.WriteString("    " + strings.Join(idParts, " | ") + "\n")
		}

		var smartPart string
		if d.Health == "" {
			smartPart = "SMART: " + f.dim(locale.T("неизвестно"))
		} else {
			healthStr := locale.T(d.Health)
			up := strings.ToUpper(d.Health)
			if strings.Contains(up, "PASS") || up == "OK" || strings.Contains(up, "VERIFIED") {
				healthStr = f.green(healthStr)
			} else if strings.Contains(up, "WARN") {
				healthStr = f.yellow(healthStr)
			} else {
				healthStr = f.red(healthStr)
			}
			smartPart = "SMART: " + healthStr
			if d.HealthPct > 0 {
				smartPart += fmt.Sprintf(" (%d%%)", int(d.HealthPct))
			}
		}
		hparts := []string{smartPart}
		if d.TempC > 0 {
			hparts = append(hparts, f.tempColor(d.TempC, fmt.Sprintf("%.0f°C", d.TempC)))
		}
		if d.PowerOnHrs > 0 {
			hparts = append(hparts, fmt.Sprintf("%d %s", d.PowerOnHrs, locale.T("ч.")))
		}
		if d.WearoutPct > 0 {
			hparts = append(hparts, fmt.Sprintf("%s: %.0f%%", locale.T("Износ"), d.WearoutPct))
		}
		b.WriteString(fmt.Sprintf("    %s\n", strings.Join(hparts, " | ")))

		if d.ReallocSec > 0 {
			b.WriteString("    " + f.red(fmt.Sprintf("%s %d", locale.T("Переназначенные сектора:"), d.ReallocSec)) + "\n")
		}

		if d.BytesPerSector > 0 && d.TotalSectors > 0 {
			physGB := d.SizeGB
			if physGB <= 0 {
				physGB = float64(d.BytesPerSector) * float64(d.TotalSectors) / (1024 * 1024 * 1024)
			}
			b.WriteString(fmt.Sprintf("    %s %s (%d %s × %d %s)\n",
				locale.T("Физический объём:"), f.formatGBValue(physGB), d.TotalSectors, locale.T("секторов"), d.BytesPerSector, locale.T("байт")))
		}

		if len(d.Partitions) > 0 {
			b.WriteString(fmt.Sprintf("    %s:\n", f.label("Разделы")))
		}
		for _, p := range d.Partitions {
			if p.Hidden {
				fsType := p.FSType
				if fsType == "" {
					fsType = locale.T("неизвестно")
				}
				typeTag := ""
				if p.Type != "" {
					typeTag = " — " + p.Type
				}
				totalStr := formatGB(p.TotalGB)
				b.WriteString(fmt.Sprintf("      [%s] %s | %s %s\n",
					locale.T("Скрытый"),
					fsType,
					totalStr,
					f.dim(typeTag),
				))
			} else {
				b.WriteString(fmt.Sprintf("      %-6s %-8s %s %s / %s %s (%d%%)\n",
					p.MountPoint, p.FSType,
					f.formatGBValue(p.TotalGB), locale.T("всего"),
					f.formatGBValue(p.FreeGB), locale.T("свободно"),
					int(p.UsedPct)))
			}
		}
		b.WriteString("\n")
	}
}

func (f *TextFormatter) formatRAMDisk(b *strings.Builder, d storage.DiskInfo) {
	b.WriteString(fmt.Sprintf("  %s  %s\n", f.label("Устройство:"), d.Model))
	b.WriteString(fmt.Sprintf("    %s RAM Disk | %s %s\n", locale.T("Тип:"), locale.T("Объём:"), f.formatGBValue(d.SizeGB)))
	if len(d.Partitions) > 0 {
		p := d.Partitions[0]
		b.WriteString(fmt.Sprintf("      %-6s %-8s %s %s / %s %s (%d%%)\n",
			p.MountPoint, p.FSType,
			f.formatGBValue(p.TotalGB), locale.T("всего"),
			f.formatGBValue(p.FreeGB), locale.T("свободно"),
			int(p.UsedPct)))
	}
	b.WriteString("\n")
}

func formatGB(gb float64) string {
	if gb >= 1 {
		return fmt.Sprintf("%.2f GB", gb)
	}
	mb := gb * 1024
	if mb >= 1 {
		return fmt.Sprintf("%.0f MB", mb)
	}
	return fmt.Sprintf("%.0f KB", gb*1024*1024)
}

func (f *TextFormatter) formatGPU(b *strings.Builder, section any) {
	info, ok := section.(*gpu.Info)
	if !ok || info == nil {
		return
	}

	hasPhysical := false
	for _, g := range info.GPUs {
		if !g.IsVirtual {
			hasPhysical = true
			break
		}
	}
	if !hasPhysical && len(info.Displays) == 0 {
		return
	}

	b.WriteString(f.sectionTitle("ВИДЕОКАРТЫ (GPU)"))
	for _, g := range info.GPUs {
		if g.IsVirtual {
			continue
		}
		name := orUnknown(g.Name)
		if g.Vendor != "" {
			name = fmt.Sprintf("%s (%s)", name, g.Vendor)
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Модель:", 20), name))
		if g.VRAMMB > 0 {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Видеопамять:", 20), output.FormatMB(float64(g.VRAMMB), f.Units)))
		}
		if g.DriverVersion != "" {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Драйвер:", 20), g.DriverVersion))
		}
		if g.TempC > 0 {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Температура:", 20), f.tempColor(g.TempC, fmt.Sprintf("%.0f°C", g.TempC))))
		}
		if g.GPULoadPct > 0 || (g.TempC > 0 && g.Vendor == "NVIDIA") {
			b.WriteString(fmt.Sprintf("  %s %.1f%%\n", f.paddedLabel("Загрузка GPU:", 20), g.GPULoadPct))
		}
		if g.VRAMLoadPct > 0 {
			b.WriteString(fmt.Sprintf("  %s %.1f%%\n", f.paddedLabel("Загрузка VRAM:", 20), g.VRAMLoadPct))
		}
		if g.FanSpeedRPM > 0 || g.FanSpeedPct > 0 {
			fanStr := ""
			if g.FanSpeedRPM > 0 && g.FanSpeedPct > 0 {
				fanStr = fmt.Sprintf("%d RPM (%.0f%%)", g.FanSpeedRPM, g.FanSpeedPct)
			} else if g.FanSpeedRPM > 0 {
				fanStr = fmt.Sprintf("%d RPM", g.FanSpeedRPM)
			} else {
				fanStr = fmt.Sprintf("%.0f%%", g.FanSpeedPct)
			}
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Кулер:", 20), fanStr))
		} else {
			b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Кулер:", 20), f.dim("N/A (пассивное / нет датчика)")))
		}
		if g.PowerWatts > 0 {
			b.WriteString(fmt.Sprintf("  %s %.1f W\n", f.paddedLabel("Потребление:", 20), g.PowerWatts))
		}
		b.WriteString("\n")
	}

	if len(info.Displays) > 0 {
		b.WriteString(f.sectionTitle("МОНИТОРЫ И ДИСПЛЕИ"))
		for _, d := range info.Displays {
			tag := ""
			if d.IsVirtual {
				tag = " [" + locale.T("Виртуальный/Софтверный") + "]"
			}
			resStr := d.Resolution
			if d.RefreshRate > 0 {
				resStr += fmt.Sprintf(" @ %dHz", d.RefreshRate)
			}
			if resStr != "" {
				b.WriteString(fmt.Sprintf("  %s %s%s\n", f.paddedLabel(d.Name+":", 24), resStr, tag))
			} else {
				b.WriteString(fmt.Sprintf("  %s%s\n", f.paddedLabel(d.Name+":", 24), tag))
			}
		}
		b.WriteString("\n")
	}
}

func (f *TextFormatter) formatNetwork(b *strings.Builder, section any) {
	info, ok := section.(*network.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("СЕТЬ"))
	for _, iface := range info.Interfaces {
		statusRaw := iface.Status
		statusStr := locale.T(statusRaw)
		switch strings.ToLower(statusRaw) {
		case "up":
			statusStr = f.green(statusStr)
		case "down":
			statusStr = f.dim(statusStr)
		default:
			if statusStr == "" {
				statusStr = locale.T("неизвестно")
			}
			statusStr = f.yellow(statusStr)
		}
		b.WriteString(fmt.Sprintf("  %s  %s %s | MTU: %d\n",
			f.label(iface.Name+":"), locale.T("Статус:"), statusStr, iface.MTU))

		if iface.MAC != "" {
			b.WriteString(fmt.Sprintf("    MAC: %s\n", iface.MAC))
		}
		for _, ip := range iface.IPv4 {
			b.WriteString(fmt.Sprintf("    IP:  %s\n", ip))
		}
		if iface.BytesRecv > 0 || iface.BytesSent > 0 {
			b.WriteString(fmt.Sprintf("    RX: %s / TX: %s\n",
				output.FormatBytes(iface.BytesRecv), output.FormatBytes(iface.BytesSent)))
		}
	}
	if len(info.DNSServers) > 0 {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("DNS:", 20), strings.Join(info.DNSServers, ", ")))
	}
}

func (f *TextFormatter) formatMotherboard(b *strings.Builder, section any) {
	info, ok := section.(*motherboard.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("МАТЕРИНСКАЯ ПЛАТА"))
	if info.Manufacturer != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Производитель:", 20), info.Manufacturer))
	}
	if info.Model != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Модель:", 20), info.Model))
	}
	if info.Serial != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Серийный номер:", 20), info.Serial))
	}
	if info.BiosVendor != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("BIOS:", 20), info.BiosVendor))
	}
	if info.BiosVersion != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Версия BIOS:", 20), info.BiosVersion))
	}
	if info.BiosDate != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Дата BIOS:", 20), info.BiosDate))
	}
}

func (f *TextFormatter) formatProcesses(b *strings.Builder, section any) {
	info, ok := section.(*processes.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("ПРОЦЕССЫ"))
	b.WriteString(fmt.Sprintf("  %s %d\n", f.paddedLabel("Всего процессов:", 20), info.TotalCount))
	if info.LoadAvg1 > 0 || info.LoadAvg5 > 0 || info.LoadAvg15 > 0 {
		b.WriteString(fmt.Sprintf("  %s %.2f / %.2f / %.2f\n", f.paddedLabel("Load Average:", 20), info.LoadAvg1, info.LoadAvg5, info.LoadAvg15))
	}

	if len(info.Processes) > 0 {
		b.WriteString(fmt.Sprintf("  %s:\n", f.label("Процессы")))
		hdr := fmt.Sprintf("    %-6s %-20s %-8s %-8s %s", "PID", locale.T("Имя"), "CPU %", "RAM %", locale.T("Пользователь"))
		b.WriteString(f.bold(hdr) + "\n")

		limit := 10
		if f.AllProcesses || len(info.Processes) < limit {
			limit = len(info.Processes)
		}
		for i := 0; i < limit; i++ {
			p := info.Processes[i]
			b.WriteString(fmt.Sprintf("    %-6d %-20s %-8.1f %-8.1f %s\n", p.PID, output.Truncate(p.Name, 20), p.CPU, p.Memory, p.User))
		}
	}
}

func (f *TextFormatter) formatBattery(b *strings.Builder, section any) {
	info, ok := section.(*battery.Info)
	if !ok || info == nil {
		return
	}

	b.WriteString(f.sectionTitle("БАТАРЕЯ"))
	if !info.Present {
		b.WriteString("  " + f.dim(locale.T("Батарея не обнаружена")) + "\n")
		return
	}

	chargeStr := fmt.Sprintf("%.0f%%", info.ChargePct)
	if info.ChargePct < 20 {
		chargeStr = f.red(chargeStr)
	} else if info.ChargePct < 50 {
		chargeStr = f.yellow(chargeStr)
	} else {
		chargeStr = f.green(chargeStr)
	}

	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Статус:", 20), locale.T(info.Status)))
	b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Заряд:", 20), chargeStr))
	if info.TimeRemain != "" {
		b.WriteString(fmt.Sprintf("  %s %s\n", f.paddedLabel("Осталось:", 20), info.TimeRemain))
	}
	if info.HealthPct > 0 {
		b.WriteString(fmt.Sprintf("  %s %.0f%%\n", f.paddedLabel("Здоровье:", 20), info.HealthPct))
	}
	if info.CycleCount > 0 {
		b.WriteString(fmt.Sprintf("  %s %d\n", f.paddedLabel("Циклов:", 20), info.CycleCount))
	}
}

// orUnknown renders an explicit "неизвестно" for values the OS did not provide,
// instead of leaving a blank field.
func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return locale.T("неизвестно")
	}
	return s
}

func (f *TextFormatter) FormatDiagnostic(diag *diagnostic.DiagnosticResult) string {
	if diag == nil {
		return ""
	}
	var b strings.Builder

	b.WriteString(f.sectionTitle("ОТЧЁТ ДИАГНОСТИКИ СИСТЕМЫ И ДАТЧИКОВ"))
	b.WriteString(fmt.Sprintf("  %-22s %s\n", locale.T("Дата и время:"), diag.Timestamp.Format("2006-01-02 15:04:05")))
	b.WriteString(fmt.Sprintf("  %-22s %s (%s)\n", locale.T("Операционная система:"), diag.OS, diag.Kernel))
	b.WriteString(fmt.Sprintf("  %-22s %s\n", locale.T("Имя хоста:"), diag.Hostname))
	if diag.IsAdmin {
		b.WriteString(fmt.Sprintf("  %-22s %s\n\n", locale.T("Права доступа:"), f.green(locale.T("Администратор / root"))))
	} else {
		b.WriteString(fmt.Sprintf("  %-22s %s\n\n", locale.T("Права доступа:"), f.yellow(locale.T("Обычный пользователь"))))
	}

	totalWarnings := 0
	totalErrors := 0

	for _, rep := range diag.Reports {
		b.WriteString(f.sectionTitle(rep.ComponentName))
		for _, ch := range rep.Checks {
			statusStr := ""
			switch ch.Status {
			case diagnostic.StatusOK:
				statusStr = f.green("[ OK ]")
			case diagnostic.StatusWarn:
				statusStr = f.yellow("[" + locale.T("ВНИМАНИЕ") + "]")
				totalWarnings++
			case diagnostic.StatusFail:
				statusStr = f.red("[" + locale.T("ОШИБКА") + "]")
				totalErrors++
			}

			b.WriteString(fmt.Sprintf("  %-42s %s", ch.Name+":", statusStr))
			if ch.Value != "" {
				b.WriteString(fmt.Sprintf("  %s", ch.Value))
			}
			b.WriteString("\n")

			if ch.ErrorMessage != "" {
				b.WriteString(fmt.Sprintf("    %s %s\n", f.bold(locale.T("Симптом")+":"), ch.ErrorMessage))
			}
			if ch.RootCause != "" {
				b.WriteString(fmt.Sprintf("    %s %s\n", f.yellow(locale.T("Причина")+":"), ch.RootCause))
			}
			if ch.Recommendation != "" {
				lines := strings.Split(ch.Recommendation, "\n")
				b.WriteString(fmt.Sprintf("    %s %s\n", f.green(locale.T("Решение")+":"), lines[0]))
				for _, line := range lines[1:] {
					b.WriteString(fmt.Sprintf("             %s\n", line))
				}
			}
			if ch.Status != diagnostic.StatusOK {
				b.WriteString("\n")
			}
		}
		b.WriteString("\n")
	}

	b.WriteString(f.sectionTitle("ИТОГ ДИАГНОСТИКИ"))
	if totalErrors == 0 && totalWarnings == 0 {
		b.WriteString(fmt.Sprintf("  %s Все подсистемы, права и сенсоры работают корректно.\n", f.green("✔ ИДЕАЛЬНО:")))
	} else {
		b.WriteString(fmt.Sprintf("  Обнаружено предупреждений: %s, ошибок: %s\n", f.yellow(fmt.Sprintf("%d", totalWarnings)), f.red(fmt.Sprintf("%d", totalErrors))))
		if !diag.IsAdmin {
			b.WriteString(fmt.Sprintf("\n  %s Запустите SysInfoGo от имени Администратора (или sudo) для доступа ко всем MSR-сенсорам и сырым дискам SMART.\n", f.bold("СОВЕТ:")))
		}
	}

	return b.String()
}
