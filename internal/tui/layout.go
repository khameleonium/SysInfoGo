package tui

import (
	"fmt"
	"os"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/user/sysinfogo/internal/locale"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/storage"
)

func (a *App) createBox(title string) *tview.TextView {
	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetWrap(true)
	tv.SetBorder(true).
		SetBorderColor(tcell.ColorDefault).
		SetTitle(fmt.Sprintf(" %s ", title)).
		SetTitleColor(tcell.ColorGreen)
	tv.SetText("[yellow]" + locale.T("Загрузка…") + "[-]")

	tv.SetFocusFunc(func() {
		tv.SetBorderColor(tcell.ColorYellow)
		a.syncFocusIdx(tv)
	})
	tv.SetBlurFunc(func() {
		tv.SetBorderColor(tcell.ColorDefault)
	})
	return tv
}

func (a *App) createTable(title string) *tview.Table {
	table := tview.NewTable().
		SetBorders(false).
		SetSelectable(true, false)
	table.SetBorder(true).
		SetBorderColor(tcell.ColorDefault).
		SetTitle(fmt.Sprintf(" %s ", title)).
		SetTitleColor(tcell.ColorGreen)

	table.SetFocusFunc(func() {
		table.SetBorderColor(tcell.ColorYellow)
		a.syncFocusIdx(table)
	})
	table.SetBlurFunc(func() {
		table.SetBorderColor(tcell.ColorDefault)
	})
	return table
}

func (a *App) updateFooter() {
	T := locale.T
	procMode := "ТОП-10"
	if a.allProcesses {
		procMode = "ВСЕ"
	}
	a.footerWidget.SetText(fmt.Sprintf(
		"[yellow]%s:[-] Tab - панели | Enter - действие | p - %s [%s] | d - %s | q/Esc - %s",
		T("Горячие клавиши"), T("Процессы"), procMode, T("Диагностика"), T("Выход"),
	))
}

func (a *App) showInfoModal(msg string, returnFocus tview.Primitive) {
	a.infoModal.SetText(msg).SetDoneFunc(func(_ int, _ string) {
		a.pages.HidePage("info_modal")
		if returnFocus != nil {
			a.app.SetFocus(returnFocus)
		} else {
			a.restoreFocus()
		}
	})
	a.pages.ShowPage("info_modal")
	a.app.SetFocus(a.infoModal)
}

func (a *App) initWidgets() {
	T := locale.T

	a.headerWidget = tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignCenter).
		SetText("[green::b]SysInfoGo[-] | [yellow]" + T("Загрузка…") + "[-]")

	a.cpuWidget = a.createBox(T("Процессор"))
	a.gpuWidget = a.createBox(T("Видеокарта"))
	a.gpuWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			a.showDisplaysData()
			return nil
		}
		return event
	})
	a.memoryWidget = a.createBox(T("Оперативная память"))
	a.batteryWidget = a.createBox(T("Батарея"))

	a.processesWidget = a.createTable(T("Процессы"))
	a.processesWidget.SetSelectedFunc(func(row, column int) {
		if row == 0 {
			return
		}
		cell := a.processesWidget.GetCell(row, 0)
		if cell == nil || cell.Text == "" {
			return
		}
		var pid int32
		if _, err := fmt.Sscanf(cell.Text, "%d", &pid); err != nil || pid <= 0 {
			return
		}
		if int(pid) == os.Getpid() {
			a.showInfoModal("Нельзя завершить сам процесс SysInfoGo.", a.processesWidget)
			return
		}

		nameCell := a.processesWidget.GetCell(row, 1)
		name := ""
		if nameCell != nil {
			name = nameCell.Text
		}

		a.selectedPID = pid
		a.killModal.SetText(fmt.Sprintf("%s %s (PID: %d)?\n(Принудительное завершение)", T("Завершить процесс"), name, pid))

		// Button 0 is "Нет" (safe default); Button 1 is "Да".
		a.killModal.SetDoneFunc(func(buttonIndex int, _ string) {
			a.pages.HidePage("kill_modal")
			if buttonIndex == 1 {
				proc, err := process.NewProcess(a.selectedPID)
				if err == nil {
					err = proc.Kill()
				}
				if err != nil {
					a.showInfoModal(fmt.Sprintf("Не удалось завершить процесс %s (PID %d):\n%v", name, a.selectedPID, err), a.processesWidget)
					return
				}
			}
			a.app.SetFocus(a.processesWidget)
		})
		a.pages.ShowPage("kill_modal")
		a.app.SetFocus(a.killModal)
	})

	a.storageWidget = a.createTable(T("Накопители"))
	a.storageWidget.SetSelectedFunc(func(row, column int) {
		if row == 0 {
			return
		}
		if a.lastData != nil {
			if sInfo, ok := a.lastData["storage"].(*storage.Info); ok {
				idx := row - 1
				if idx >= 0 && idx < len(sInfo.Disks) {
					disk := sInfo.Disks[idx]
					if disk.IsRAMDisk || disk.DeviceName == "" {
						a.showInfoModal("SMART недоступен для данного накопителя.", a.storageWidget)
						return
					}
					a.showSmartData(disk.DeviceName, disk.Model)
				}
			}
		}
	})

	a.networkWidget = a.createTable(T("Сеть"))
	a.networkWidget.SetSelectedFunc(func(row, column int) {
		if row == 0 {
			return
		}
		if a.lastData != nil {
			if nInfo, ok := a.lastData["network"].(*network.Info); ok {
				idx := row - 1
				if idx >= 0 && idx < len(nInfo.Interfaces) {
					iface := nInfo.Interfaces[idx]
					a.showNetworkGraph(iface.Name)
				}
			}
		}
	})

	a.footerWidget = tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignCenter)
	a.updateFooter()

	// Safe default button first ("Нет"), destructive action second ("Да").
	a.killModal = tview.NewModal().
		AddButtons([]string{T("Нет"), T("Да")})
	a.infoModal = tview.NewModal().
		AddButtons([]string{T("Закрыть")})
}

func (a *App) setupLayout() {
	grid := tview.NewGrid().
		SetRows(3, 0, 0, 1).
		SetColumns(0, 0, 0).
		SetBorders(false)

	grid.AddItem(a.headerWidget, 0, 0, 1, 3, 0, 0, false)

	grid.AddItem(a.cpuWidget, 1, 0, 1, 1, 0, 0, false)
	grid.AddItem(a.gpuWidget, 1, 1, 1, 1, 0, 0, false)
	grid.AddItem(a.processesWidget, 1, 2, 2, 1, 0, 0, true)

	leftSplit := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.memoryWidget, 0, 1, false).
		AddItem(a.batteryWidget, 0, 1, false)

	midSplit := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.storageWidget, 0, 1, false).
		AddItem(a.networkWidget, 0, 1, false)

	grid.AddItem(leftSplit, 2, 0, 1, 1, 0, 0, false)
	grid.AddItem(midSplit, 2, 1, 1, 1, 0, 0, false)

	grid.AddItem(a.footerWidget, 3, 0, 1, 3, 0, 0, false)

	a.focusRing = []tview.Primitive{
		a.processesWidget,
		a.cpuWidget,
		a.gpuWidget,
		a.storageWidget,
		a.networkWidget,
		a.memoryWidget,
		a.batteryWidget,
	}
	a.focusIdx = 0

	a.pages.AddPage("main", grid, true, true)
	a.pages.AddPage("kill_modal", a.killModal, false, false)
	a.pages.AddPage("info_modal", a.infoModal, false, false)
}
