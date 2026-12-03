package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/user/sysinfogo/internal/battery"
	"github.com/user/sysinfogo/internal/cpu"
	"github.com/user/sysinfogo/internal/gpu"
	"github.com/user/sysinfogo/internal/locale"
	mem "github.com/user/sysinfogo/internal/memory"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/processes"
	"github.com/user/sysinfogo/internal/storage"
	"github.com/user/sysinfogo/internal/summary"
)

func makeProgressBar(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int((pct / 100.0) * float64(width))
	if filled > width {
		filled = width
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	color := "[green]"
	if pct >= 85 {
		color = "[red]"
	} else if pct >= 65 {
		color = "[yellow]"
	}
	return fmt.Sprintf("%s[%s][-] %.1f%%", color, bar, pct)
}

func (a *App) updateWidgets(data map[string]any) {
	if data == nil {
		return
	}
	T := locale.T

	if s, ok := data["summary"].(*summary.Info); ok && s != nil {
		line1 := fmt.Sprintf("[green::b]SysInfoGo[-] | [green]%s[-] %s | [green]%s[-] %s",
			T("Хост:"), tview.Escape(s.Hostname), T("ОС:"), tview.Escape(s.OS))
		if s.Kernel != "" {
			line1 += fmt.Sprintf(" %s", tview.Escape(s.Kernel))
		}
		if s.Arch != "" {
			line1 += fmt.Sprintf(" (%s)", tview.Escape(s.Arch))
		}

		line2 := fmt.Sprintf("[yellow]%s[-] | [green]%s:[-] %s",
			time.Now().Format("15:04:05"), T("Время работы"), tview.Escape(s.Uptime))
		if s.BootTime != "" {
			line2 += fmt.Sprintf(" | [green]%s:[-] %s", T("Запуск"), tview.Escape(s.BootTime))
		}
		if s.Motherboard != "" {
			line2 += fmt.Sprintf(" | [green]%s:[-] %s", T("Материнская плата"), tview.Escape(s.Motherboard))
		}
		if len(a.lastWarnings) > 0 {
			line2 += fmt.Sprintf(" | [yellow]%s: %d[-]", T("Предупреждения"), len(a.lastWarnings))
		}

		a.headerWidget.SetText(fmt.Sprintf("%s\n%s", line1, line2))
	}

	if c, ok := data["cpu"].(*cpu.Info); ok && c != nil {
		cpuBar := makeProgressBar(c.UsagePercent, 12)
		tempText := "N/A (" + T("нет доступа к датчику") + ")"
		if c.PackageTemp > 0 {
			tempText = fmt.Sprintf("%.1f°C", c.PackageTemp)
		}

		physStr := T("неизвестно")
		if c.PhysicalCores > 0 {
			physStr = fmt.Sprintf("%d", c.PhysicalCores)
		}
		cpuTxt := fmt.Sprintf(
			"[green]%s[-] %s\n[green]%s[-] %s %s / %d %s\n",
			T("Модель:"), tview.Escape(c.Model),
			T("Ядра:"), physStr, T("физических"), c.LogicalCores, T("логических"),
		)
		if c.CurrentSpeedGHz > 0 {
			cpuTxt += fmt.Sprintf("[green]%s:[-] %.2f GHz", T("Частота"), c.CurrentSpeedGHz)
			if c.MaxSpeedGHz > 0 {
				cpuTxt += fmt.Sprintf(" (макс. %.2f GHz)", c.MaxSpeedGHz)
			}
			cpuTxt += "\n"
		}
		if c.CacheL2KB > 0 || c.CacheL3KB > 0 {
			if c.CacheL2KB > 0 {
				cpuTxt += fmt.Sprintf("[green]L2:[-] %d KB ", c.CacheL2KB)
			}
			if c.CacheL3KB > 0 {
				cpuTxt += fmt.Sprintf("[green]L3:[-] %d KB", c.CacheL3KB)
			}
			cpuTxt += "\n"
		}
		cpuTxt += fmt.Sprintf("[green]%s[-] %s\n[green]%s[-] %s\n", T("Загрузка:"), cpuBar, T("Температура:"), tempText)
		if c.FanSpeedRPM > 0 {
			cpuTxt += fmt.Sprintf("[green]%s[-] %d RPM\n", T("Кулер CPU:"), c.FanSpeedRPM)
		} else {
			cpuTxt += fmt.Sprintf("[green]%s[-] N/A (%s)\n", T("Кулер CPU:"), T("нет датчика"))
		}

		a.cpuWidget.SetText(cpuTxt)
	}

	if g, ok := data["gpu"].(*gpu.Info); ok && g != nil && (len(g.GPUs) > 0 || len(g.Displays) > 0) {
		var txt strings.Builder
		count := 0
		for _, item := range g.GPUs {
			if item.IsVirtual {
				continue
			}
			count++
			fmt.Fprintf(&txt, "[green]%s[-] %s\n", T("Модель:"), tview.Escape(item.Name))
			var specs []string
			if item.VRAMMB > 0 {
				specs = append(specs, fmt.Sprintf("[green]VRAM:[-] %d MB", item.VRAMMB))
			}
			if item.TempC > 0 {
				specs = append(specs, fmt.Sprintf("[green]Temp:[-] %.0f°C", item.TempC))
			}
			if item.FanSpeedRPM > 0 && item.FanSpeedPct > 0 {
				specs = append(specs, fmt.Sprintf("[green]%s[-] %d RPM (%.0f%%)", T("Кулер:"), item.FanSpeedRPM, item.FanSpeedPct))
			} else if item.FanSpeedRPM > 0 {
				specs = append(specs, fmt.Sprintf("[green]%s[-] %d RPM", T("Кулер:"), item.FanSpeedRPM))
			} else if item.FanSpeedPct > 0 {
				specs = append(specs, fmt.Sprintf("[green]%s[-] %.0f%%", T("Кулер:"), item.FanSpeedPct))
			}
			if len(specs) > 0 {
				txt.WriteString(strings.Join(specs, " | ") + "\n")
			}
			if item.GPULoadPct > 0 || (item.TempC > 0 && item.Vendor == "NVIDIA") {
				gpuBar := makeProgressBar(item.GPULoadPct, 12)
				fmt.Fprintf(&txt, "[green]%s[-] %s\n", T("Загрузка:"), gpuBar)
			}
		}
		if count == 0 {
			txt.WriteString("[yellow]Физический GPU не обнаружен[-]\n")
		}
		if len(g.Displays) > 0 {
			fmt.Fprintf(&txt, "\n[yellow]%s (%d):[-]\n", T("Мониторы и Дисплеи"), len(g.Displays))
			for _, d := range g.Displays {
				resStr := d.Resolution
				if d.RefreshRate > 0 {
					resStr += fmt.Sprintf(" @ %dHz", d.RefreshRate)
				}
				tag := ""
				if d.IsVirtual {
					tag = " [Вирт.]"
				}
				fmt.Fprintf(&txt, " • %s %s%s\n", tview.Escape(d.Name), tview.Escape(resStr), tag)
			}
		}
		a.gpuWidget.SetText(txt.String())
	} else if s, ok := data["summary"].(*summary.Info); ok && s != nil && (len(s.GPUs) > 0 || s.GPUModel != "") {
		if len(s.GPUs) > 0 {
			gItem := s.GPUs[0]
			var txt strings.Builder
			fmt.Fprintf(&txt, "[green]%s[-] %s\n", T("Модель:"), tview.Escape(gItem.Name))
			var specs []string
			if gItem.VRAMMB > 0 {
				specs = append(specs, fmt.Sprintf("[green]VRAM:[-] %d MB", gItem.VRAMMB))
			}
			if gItem.TempC > 0 {
				specs = append(specs, fmt.Sprintf("[green]Temp:[-] %.0f°C", gItem.TempC))
			}
			if len(specs) > 0 {
				txt.WriteString(strings.Join(specs, " | ") + "\n")
			}
			if gItem.GPULoadPct > 0 {
				fmt.Fprintf(&txt, "[green]%s[-] %s\n", T("Загрузка:"), makeProgressBar(gItem.GPULoadPct, 12))
			}
			a.gpuWidget.SetText(txt.String())
		} else {
			a.gpuWidget.SetText(fmt.Sprintf("[green]%s[-] %s\n", T("Модель:"), tview.Escape(s.GPUModel)))
		}
	} else {
		a.gpuWidget.SetText("[yellow]Данные о GPU недоступны[-]")
	}

	if m, ok := data["memory"].(*mem.Info); ok && m != nil {
		ramBar := makeProgressBar(m.UsagePercent, 12)
		specStr := m.Spec
		if specStr == "" && m.Type != "" {
			specStr = strings.TrimSpace(m.FormFactor + " " + m.Type)
			if m.SpeedMTs > 0 {
				specStr += fmt.Sprintf("-%d", m.SpeedMTs)
			}
		}
		memTxt := fmt.Sprintf(
			"[green]%s[-] %.1f GB | [green]%s[-] %.1f GB\n[green]%s[-] %s\n",
			T("Всего:"), m.TotalGB, T("Занято:"), m.UsedGB, T("Загрузка:"), ramBar,
		)
		if specStr != "" {
			memTxt += fmt.Sprintf("[green]%s[-] %s\n", T("Спецификация:"), tview.Escape(specStr))
		}
		a.memoryWidget.SetText(memTxt)
	}

	if b, ok := data["battery"].(*battery.Info); ok && b != nil {
		if b.Present {
			batTxt := fmt.Sprintf("[green]%s[-] %s\n[green]%s[-] %.0f%%\n",
				T("Статус:"), tview.Escape(T(b.Status)), T("Заряд:"), b.ChargePct)
			if b.TimeRemain != "" {
				batTxt += fmt.Sprintf("[green]%s[-] %s\n", T("Осталось:"), tview.Escape(b.TimeRemain))
			}
			if b.HealthPct > 0 {
				batTxt += fmt.Sprintf("[green]%s[-] %.0f%%\n", T("Здоровье:"), b.HealthPct)
			}
			a.batteryWidget.SetText(batTxt)
		} else {
			a.batteryWidget.SetText(T("Батарея не обнаружена"))
		}
	}

	if p, ok := data["processes"].(*processes.Info); ok && p != nil {
		row, column := a.processesWidget.GetSelection()
		rowOffset, colOffset := a.processesWidget.GetOffset()

		a.processesWidget.Clear()
		a.processesWidget.SetCell(0, 0, tview.NewTableCell("PID").SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.processesWidget.SetCell(0, 1, tview.NewTableCell(T("Имя")).SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.processesWidget.SetCell(0, 2, tview.NewTableCell("CPU%").SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.processesWidget.SetCell(0, 3, tview.NewTableCell("MEM%").SetTextColor(tcell.ColorYellow).SetSelectable(false))

		limit := 10
		if a.allProcesses || len(p.Processes) < limit {
			limit = len(p.Processes)
		}

		for i := 0; i < limit; i++ {
			proc := p.Processes[i]
			a.processesWidget.SetCell(i+1, 0, tview.NewTableCell(fmt.Sprintf("%d", proc.PID)))
			a.processesWidget.SetCell(i+1, 1, tview.NewTableCell(output.Truncate(proc.Name, 16)))
			a.processesWidget.SetCell(i+1, 2, tview.NewTableCell(fmt.Sprintf("%.1f", proc.CPU)))
			a.processesWidget.SetCell(i+1, 3, tview.NewTableCell(fmt.Sprintf("%.1f", proc.Memory)))
		}

		if limit > 0 {
			if row < 1 {
				row = 1
			}
			if row > limit {
				row = limit
			}
			if rowOffset > limit {
				rowOffset = 0
			}
			a.processesWidget.Select(row, column)
			a.processesWidget.SetOffset(rowOffset, colOffset)
		}
	}

	if st, ok := data["storage"].(*storage.Info); ok && st != nil {
		row, column := a.storageWidget.GetSelection()
		rowOffset, colOffset := a.storageWidget.GetOffset()

		a.storageWidget.Clear()
		a.storageWidget.SetCell(0, 0, tview.NewTableCell(T("Накопители")).SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.storageWidget.SetCell(0, 1, tview.NewTableCell(T("Объём")).SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.storageWidget.SetCell(0, 2, tview.NewTableCell(T("Свободно:")).SetTextColor(tcell.ColorYellow).SetSelectable(false))

		for i, d := range st.Disks {
			label := d.Model
			if label == "" {
				label = d.DeviceName
			}
			var freeGB float64
			hasFree := false
			for _, pt := range d.Partitions {
				if !pt.Hidden && pt.MountPoint != "" {
					freeGB += pt.FreeGB
					hasFree = true
				}
			}
			freeStr := "-"
			if hasFree {
				freeStr = fmt.Sprintf("%.1f GB", freeGB)
			}
			a.storageWidget.SetCell(i+1, 0, tview.NewTableCell(output.Truncate(label, 14)))
			a.storageWidget.SetCell(i+1, 1, tview.NewTableCell(fmt.Sprintf("%.1f GB", d.SizeGB)))
			a.storageWidget.SetCell(i+1, 2, tview.NewTableCell(freeStr))
		}

		if len(st.Disks) > 0 {
			if row < 1 {
				row = 1
			}
			if row > len(st.Disks) {
				row = len(st.Disks)
			}
			if rowOffset > len(st.Disks) {
				rowOffset = 0
			}
			a.storageWidget.Select(row, column)
			a.storageWidget.SetOffset(rowOffset, colOffset)
		}
	}

	if nw, ok := data["network"].(*network.Info); ok && nw != nil {
		row, column := a.networkWidget.GetSelection()
		rowOffset, colOffset := a.networkWidget.GetOffset()

		a.networkWidget.Clear()
		a.networkWidget.SetCell(0, 0, tview.NewTableCell(T("Сеть")).SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.networkWidget.SetCell(0, 1, tview.NewTableCell("IP").SetTextColor(tcell.ColorYellow).SetSelectable(false))
		a.networkWidget.SetCell(0, 2, tview.NewTableCell("TX/RX").SetTextColor(tcell.ColorYellow).SetSelectable(false))

		for i, iface := range nw.Interfaces {
			ip := "-"
			if len(iface.IPv4) > 0 {
				ip = iface.IPv4[0]
			}
			txrx := fmt.Sprintf("%s / %s", output.FormatBytes(iface.BytesSent), output.FormatBytes(iface.BytesRecv))

			a.networkWidget.SetCell(i+1, 0, tview.NewTableCell(output.Truncate(iface.Name, 14)))
			a.networkWidget.SetCell(i+1, 1, tview.NewTableCell(ip))
			a.networkWidget.SetCell(i+1, 2, tview.NewTableCell(txrx))
		}

		if len(nw.Interfaces) > 0 {
			if row < 1 {
				row = 1
			}
			if row > len(nw.Interfaces) {
				row = len(nw.Interfaces)
			}
			if rowOffset > len(nw.Interfaces) {
				rowOffset = 0
			}
			a.networkWidget.Select(row, column)
			a.networkWidget.SetOffset(rowOffset, colOffset)
		}
	}

	a.updateGraphWidget()
}
