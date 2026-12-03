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
		SetTitle(fmt.Sprintf(" SMART: %s ", tview.Escape(model))).
		SetTitleColor(tcell.ColorGreen)
	tv.SetText("[yellow]" + T("Загрузка…") + "[-]")

	modalCtx, cancelModal := context.WithTimeout(a.context(), 8*time.Second)

	go func() {
		defer cancelModal()
		report := storage.GetSmartReportForDevice(modalCtx, deviceName)
		if modalCtx.Err() == context.DeadlineExceeded {
			a.app.QueueUpdateDraw(func() {
				tv.SetText("[red]Превышено время ожидания smartctl (8с).[-]")
			})
			return
		}
		if modalCtx.Err() != nil {
			return
		}
		escaped := tview.Escape(report)
		a.app.QueueUpdateDraw(func() {
			tv.SetText(escaped)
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
			cancelModal()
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

	var txt strings.Builder
	if a.lastData != nil {
		if gInfo, ok := a.lastData["gpu"].(*gpu.Info); ok && gInfo != nil && len(gInfo.Displays) > 0 {
			for i, d := range gInfo.Displays {
				tag := "[green]" + T("Физический") + "[-]"
				if d.IsVirtual {
					tag = "[yellow]" + T("Виртуальный/Софтверный") + "[-]"
				}
				resStr := d.Resolution
				if d.RefreshRate > 0 {
					resStr += fmt.Sprintf(" @ %dHz", d.RefreshRate)
				}
				fmt.Fprintf(&txt, "[yellow]%d. %s[-]\n", i+1, tview.Escape(d.Name))
				if resStr != "" {
					fmt.Fprintf(&txt, "   %s: %s\n", T("Разрешение"), tview.Escape(resStr))
				}
				fmt.Fprintf(&txt, "   %s: %s\n\n", T("Тип"), tag)
			}
		}
	}
	if txt.Len() == 0 {
		txt.WriteString("Информация о дисплеях отсутствует.")
	}
	tv.SetText(txt.String())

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
	T := locale.T

	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetWrap(true).
		SetWordWrap(true)

	tv.SetBorder(true).
		SetTitle(" " + T("Диагностика системы и сенсоров") + " ").
		SetTitleColor(tcell.ColorYellow)

	tv.SetText("[yellow]" + T("Сканирование…") + "[-]")

	modalCtx, cancelModal := context.WithTimeout(a.context(), 15*time.Second)

	go func() {
		defer cancelModal()
		diagResult := diagnostic.Run(modalCtx)
		if modalCtx.Err() == context.DeadlineExceeded {
			a.app.QueueUpdateDraw(func() {
				tv.SetText("[red]Превышено время ожидания диагностики (15с).[-]")
			})
			return
		}
		if modalCtx.Err() != nil {
			return
		}

		// Render plain text (no ANSI escapes), escape brackets for tview, then
		// highlight known status badges cleanly with tview tags.
		formatter := render.NewTextFormatter(false, false, "auto", false)
		plain := tview.Escape(formatter.FormatDiagnostic(diagResult))
		plain = strings.ReplaceAll(plain, tview.Escape("[ OK ]"), "[green]"+tview.Escape("[ OK ]")+"[-]")
		warnBadge := "[" + T("ВНИМАНИЕ") + "]"
		failBadge := "[" + T("ОШИБКА") + "]"
		plain = strings.ReplaceAll(plain, tview.Escape(warnBadge), "[yellow]"+tview.Escape(warnBadge)+"[-]")
		plain = strings.ReplaceAll(plain, tview.Escape(failBadge), "[red]"+tview.Escape(failBadge)+"[-]")

		a.app.QueueUpdateDraw(func() {
			tv.SetText(plain)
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
			cancelModal()
			a.pages.RemovePage("diagnostic_modal")
			a.restoreFocus()
			return nil
		}
		return event
	})

	a.pages.AddPage("diagnostic_modal", popup, true, true)
	a.app.SetFocus(flex)
}
