package tui

import (
	"context"
	"sync"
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

	runCtx           context.Context
	collectFn        CollectFn
	interval         time.Duration
	allProcesses     bool
	lastData         map[string]any
	lastWarnings     []output.Warning
	selectedPID      int32
	focusRing        []tview.Primitive
	focusIdx         int
	bgNetHistory     bool
	netHistory       map[string][]float64
	activeGraphIface string
	rates            *metrics.Tracker

	// Widgets
	killModal       *tview.Modal
	infoModal       *tview.Modal
	graphWidget     *tview.TextView
	headerWidget    *tview.TextView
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
	if interval <= 0 {
		interval = 2 * time.Second
	}
	a := &App{
		app:          tview.NewApplication(),
		pages:        tview.NewPages(),
		runCtx:       context.Background(),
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

func (a *App) context() context.Context {
	if a.runCtx != nil {
		return a.runCtx
	}
	return context.Background()
}

func (a *App) syncFocusIdx(p tview.Primitive) {
	for i, item := range a.focusRing {
		if item == p {
			a.focusIdx = i
			return
		}
	}
}

func (a *App) restoreFocus() {
	if len(a.focusRing) == 0 {
		return
	}
	if a.focusIdx < 0 || a.focusIdx >= len(a.focusRing) {
		a.focusIdx = 0
	}
	a.app.SetFocus(a.focusRing[a.focusIdx])
}

func (a *App) Run(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	a.runCtx = ctx

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		a.app.Stop()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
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

	err := a.app.Run()
	cancel()
	wg.Wait()
	return err
}

func (a *App) updateData(ctx context.Context) {
	data, warnings := a.collectFn(ctx)
	if ctx.Err() != nil {
		return
	}

	// All mutation of shared App state (lastData, lastWarnings, netHistory,
	// rates) happens on the tview event-loop goroutine to prevent data races.
	a.app.QueueUpdateDraw(func() {
		a.lastData = data
		a.lastWarnings = warnings
		a.recordNetHistory(data)
		a.updateWidgets(data)
	})
}

// recordNetHistory fills per-interface speeds and keeps a bounded ring of the
// last 50 throughput samples. Runs on the event-loop goroutine.
func (a *App) recordNetHistory(data map[string]any) {
	nwInfo, ok := data["network"].(*network.Info)
	if !ok || nwInfo == nil {
		return
	}
	metrics.ApplyNetwork(a.rates, nwInfo, time.Now())

	live := make(map[string]struct{}, len(nwInfo.Interfaces))
	for _, iface := range nwInfo.Interfaces {
		live[iface.Name] = struct{}{}
		if !a.bgNetHistory && iface.Name != a.activeGraphIface {
			continue
		}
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
						return nil
					}
					lastToggle = time.Now()
					a.allProcesses = !a.allProcesses
					a.updateFooter()
					if a.lastData != nil {
						a.updateWidgets(a.lastData)
					}
					return nil
				}
			case 'd', 'D', 'в', 'В':
				if !isModalOpen {
					a.showDiagnosticModal()
					return nil
				}
			}
		case tcell.KeyTab:
			if !isModalOpen && len(a.focusRing) > 0 {
				a.focusIdx = (a.focusIdx + 1) % len(a.focusRing)
				a.app.SetFocus(a.focusRing[a.focusIdx])
				return nil
			}
		case tcell.KeyBacktab:
			if !isModalOpen && len(a.focusRing) > 0 {
				a.focusIdx = (a.focusIdx - 1 + len(a.focusRing)) % len(a.focusRing)
				a.app.SetFocus(a.focusRing[a.focusIdx])
				return nil
			}
		case tcell.KeyRight:
			if !isModalOpen && len(a.focusRing) > 0 {
				if _, isTable := a.app.GetFocus().(*tview.Table); !isTable {
					a.focusIdx = (a.focusIdx + 1) % len(a.focusRing)
					a.app.SetFocus(a.focusRing[a.focusIdx])
					return nil
				}
			}
		case tcell.KeyLeft:
			if !isModalOpen && len(a.focusRing) > 0 {
				if _, isTable := a.app.GetFocus().(*tview.Table); !isTable {
					a.focusIdx = (a.focusIdx - 1 + len(a.focusRing)) % len(a.focusRing)
					a.app.SetFocus(a.focusRing[a.focusIdx])
					return nil
				}
			}
		case tcell.KeyEscape:
			if !isModalOpen {
				a.app.Stop()
				return nil
			}
		}
		return event
	})
}
