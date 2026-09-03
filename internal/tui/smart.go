package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/gpu"
	"github.com/user/sysinfogo/internal/locale"
	"github.com/user/sysinfogo/internal/render"
	"github.com/user/sysinfogo/internal/storage"
)

func (a *App) showSmartData(deviceName, model string) {
	T := locale.T

	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetWrap(true).
		SetWordWrap(true)

	tv.SetBorder(true).
		SetTitle(fmt.Sprintf(" SMART: %s ", model)).
		SetTitleColor(tcell.ColorGreen)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		report := storage.GetSmartReportForDevice(ctx, deviceName)

		select {
		case <-ctx.Done():
			return
		default:
		}
		a.app.QueueUpdateDraw(func() {
			tv.SetText(report)
		})
	}()

	flex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(tv, 0, 1, true).
		AddItem(tview.NewTextView().SetText(" Esc / Enter - "+T("Закрыть")).SetTextAlign(tview.AlignCenter).SetTextColor(tcell.ColorYellow), 1, 1, false)

	popup := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(flex, 0, 8, true).
			AddItem(nil, 0, 1, false), 0, 8, true).
		AddItem(nil, 0, 1, false)

	flex.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || event.Key() == tcell.KeyEnter {
			a.pages.RemovePage("smart_modal")
			a.app.SetFocus(a.storageWidget)
			return nil
		}
		return event
	})

	a.pages.AddPage("smart_modal", popup, true, true)
	a.app.SetFocus(flex)
}

func (a *App) showDisplaysData() {
	T := locale.T

	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetWrap(true)

	tv.SetBorder(true).
		SetTitle(fmt.Sprintf(" %s ", T("Подключенные Дисплеи и Мониторы"))).
		SetTitleColor(tcell.ColorGreen)

	var txt string
	if a.lastData != nil {
		if gInfo, ok := a.lastData["gpu"].(*gpu.Info); ok && len(gInfo.Displays) > 0 {
			for i, d := range gInfo.Displays {
				tag := "[green]Физический[white]"
				if d.IsVirtual {
					tag = "[yellow]Виртуальный/Софтверный[white]"
				}
				resStr := d.Resolution
				if d.RefreshRate > 0 {
					resStr += fmt.Sprintf(" @ %dHz", d.RefreshRate)
				}
				txt += fmt.Sprintf("[yellow]%d. %s[white]\n", i+1, d.Name)
				if resStr != "" {
					txt += fmt.Sprintf("   Разрешение: %s\n", resStr)
				}
				txt += fmt.Sprintf("   Тип: %s\n\n", tag)
			}
		}
	}
	if txt == "" {
		txt = "Информация о дисплеях отсутствует."
	}
	tv.SetText(txt)

	flex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(tv, 0, 1, true).
		AddItem(tview.NewTextView().SetText(" Esc / Enter - "+T("Закрыть")).SetTextAlign(tview.AlignCenter).SetTextColor(tcell.ColorYellow), 1, 1, false)

	popup := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(flex, 0, 8, true).
			AddItem(nil, 0, 1, false), 0, 8, true).
		AddItem(nil, 0, 1, false)

	flex.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || event.Key() == tcell.KeyEnter {
			a.pages.RemovePage("displays_modal")
			a.app.SetFocus(a.gpuWidget)
			return nil
		}
		return event
	})

	a.pages.AddPage("displays_modal", popup, true, true)
	a.app.SetFocus(flex)
}

func (a *App) showDiagnosticModal() {
	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetWrap(true).
		SetWordWrap(true)

	tv.SetBorder(true).
		SetTitle(" Диагностика подсистем и датчиков ").
		SetTitleColor(tcell.ColorYellow)

	tv.SetText("[yellow]Идёт сканирование оборудования, прав и датчиков...[white]")

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		diagResult := diagnostic.Run(ctx)
		formatter := render.NewTextFormatter(false, false, "GB", false)
		reportTxt := formatter.FormatDiagnostic(diagResult)

		// Convert terminal color codes to tview tags
		reportTxt = strings.ReplaceAll(reportTxt, "\x1b[32m", "[green]")
		reportTxt = strings.ReplaceAll(reportTxt, "\x1b[33m", "[yellow]")
		reportTxt = strings.ReplaceAll(reportTxt, "\x1b[31m", "[red]")
		reportTxt = strings.ReplaceAll(reportTxt, "\x1b[1m", "[::b]")
		reportTxt = strings.ReplaceAll(reportTxt, "\x1b[0m", "[white]")

		select {
		case <-ctx.Done():
			return
		default:
		}
		a.app.QueueUpdateDraw(func() {
			tv.SetText(reportTxt)
		})
	}()

	flex := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(tv, 0, 1, true).
		AddItem(tview.NewTextView().SetText(" Esc / Enter - Закрыть").SetTextAlign(tview.AlignCenter).SetTextColor(tcell.ColorYellow), 1, 1, false)

	popup := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(flex, 0, 8, true).
			AddItem(nil, 0, 1, false), 0, 8, true).
		AddItem(nil, 0, 1, false)

	flex.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || event.Key() == tcell.KeyEnter {
			a.pages.RemovePage("diagnostic_modal")
			a.app.SetFocus(a.summaryWidget)
			return nil
		}
		return event
	})

	a.pages.AddPage("diagnostic_modal", popup, true, true)
	a.app.SetFocus(flex)
}
