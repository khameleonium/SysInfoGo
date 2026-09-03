package tui

import (
	"context"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/user/sysinfogo/internal/metrics"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
)

type CollectFn func(ctx context.Context) (map[string]any, []output.Warning)

type App struct {
	app   *tview.Application
	pages *tview.Pages

	collectFn        CollectFn
	interval         time.Duration
	allProcesses     bool
	lastData         map[string]any
	selectedPID      int32
	focusRing        []tview.Primitive
	focusIdx         int
	bgNetHistory     bool
	netHistory       map[string][]float64
	activeGraphIface string
	rates            *metrics.Tracker

	// Widgets
	killModal       *tview.Modal
	graphWidget     *tview.TextView
	headerWidget    *tview.TextView
	summaryWidget   *tview.TextView
	cpuWidget       *tview.TextView
	gpuWidget       *tview.TextView
	memoryWidget    *tview.TextView
	processesWidget *tview.Table
	storageWidget   *tview.Table
	networkWidget   *tview.Table
	batteryWidget   *tview.TextView
	footerWidget    *tview.TextView
}

func NewApp(interval time.Duration, allProcesses bool, bgNetHistory bool, collectFn CollectFn) *App {
	a := &App{
		app:          tview.NewApplication(),
		pages:        tview.NewPages(),
		collectFn:    collectFn,
		interval:     interval,
		allProcesses: allProcesses,
		bgNetHistory: bgNetHistory,
		netHistory:   make(map[string][]float64),
		rates:        metrics.NewTracker(),
	}

	a.initWidgets()
	a.setupLayout()
	a.setupBindings()

	a.app.SetRoot(a.pages, true).EnableMouse(true)
	return a
}

func (a *App) Run(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	go func() {
		<-ctx.Done()
		a.app.Stop()
	}()

	go func() {
		// Initial fetch
		a.updateData(ctx)

		ticker := time.NewTicker(a.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.updateData(ctx)
			}
		}
	}()

	return a.app.Run()
}

func (a *App) updateData(ctx context.Context) {
	data, _ := a.collectFn(ctx)

	// All mutation of shared App state (lastData, netHistory, rates) happens on
	// the tview event-loop goroutine to avoid a data race with the input
	// handlers and updateGraphWidget.
	a.app.QueueUpdateDraw(func() {
		a.lastData = data
		a.recordNetHistory(data)
		a.updateWidgets(data)
	})
}

// recordNetHistory fills per-interface speeds and keeps a bounded ring of the
// last 50 throughput samples per interface. Runs on the event-loop goroutine.
func (a *App) recordNetHistory(data map[string]any) {
	nwInfo, ok := data["network"].(*network.Info)
	if !ok {
		return
	}
	metrics.ApplyNetwork(a.rates, nwInfo, time.Now())

	live := make(map[string]struct{}, len(nwInfo.Interfaces))
	for _, iface := range nwInfo.Interfaces {
		live[iface.Name] = struct{}{}
		hist := append(a.netHistory[iface.Name], iface.SpeedRecvMbps+iface.SpeedSentMbps)
		if len(hist) > 50 {
			hist = hist[1:]
		}
		a.netHistory[iface.Name] = hist
	}
	for name := range a.netHistory {
		if _, ok := live[name]; !ok {
			delete(a.netHistory, name)
		}
	}
}

func (a *App) setupBindings() {
	var lastToggle time.Time
	a.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		frontName, _ := a.pages.GetFrontPage()
		isModalOpen := frontName != "main" && frontName != ""

		switch event.Key() {
		case tcell.KeyRune:
			switch event.Rune() {
			case 'q', 'Q', 'й', 'Й':
				if !isModalOpen {
					a.app.Stop()
					return nil
				}
			case 'p', 'P', 'з', 'З':
				if !isModalOpen {
					if time.Since(lastToggle) < 300*time.Millisecond {
						return event
					}
					lastToggle = time.Now()
					a.allProcesses = !a.allProcesses
					a.updateWidgets(a.lastData)
					return nil
				}
			case 'd', 'D', 'в', 'В':
				if !isModalOpen {
					a.showDiagnosticModal()
					return nil
				}
			}
		case tcell.KeyRight, tcell.KeyTab:
			if !isModalOpen {
				a.focusIdx = (a.focusIdx + 1) % len(a.focusRing)
				a.app.SetFocus(a.focusRing[a.focusIdx])
				return nil
			}
		case tcell.KeyLeft, tcell.KeyBacktab:
			if !isModalOpen {
				a.focusIdx = (a.focusIdx - 1 + len(a.focusRing)) % len(a.focusRing)
				a.app.SetFocus(a.focusRing[a.focusIdx])
				return nil
			}
		case tcell.KeyEscape:
			// can be used to close modals if any
		}
		return event
	})
}
