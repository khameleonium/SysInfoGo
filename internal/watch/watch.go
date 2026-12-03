package watch

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/user/sysinfogo/internal/metrics"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/render"
	"github.com/user/sysinfogo/internal/storage"
)

type Watch struct {
	interval     time.Duration
	jsonMode     bool
	noColor      bool
	verbose      bool
	units        string
	logger       *CSVLogger
	sectionOrder []string
	rates        *metrics.Tracker
	allProcesses bool
}

func New(interval time.Duration, jsonMode, noColor, verbose bool, units, logPath string, logAppend bool, sectionOrder []string, allProcesses bool) (*Watch, error) {
	w := &Watch{interval: interval, jsonMode: jsonMode, noColor: noColor, verbose: verbose, units: units, sectionOrder: sectionOrder, allProcesses: allProcesses, rates: metrics.NewTracker()}

	if logPath != "" {
		l, err := NewLogger(logPath, logAppend)
		if err != nil {
			return nil, fmt.Errorf("log file %s: %w", logPath, err)
		}
		w.logger = l
	}

	return w, nil
}

type CollectFn func(ctx context.Context) (map[string]any, []output.Warning)

func (w *Watch) Run(ctx context.Context, collect CollectFn) {
	defer w.cleanup()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	w.render(ctx, collect)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sigCh:
			return
		case <-ticker.C:
			w.render(ctx, collect)
		}
	}
}

func (w *Watch) render(parentCtx context.Context, collect CollectFn) {
	timeout := w.interval - 100*time.Millisecond
	if timeout <= 0 {
		timeout = w.interval / 2
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	data, warnings := collect(ctx)

	if !w.jsonMode && !w.noColor {
		clearScreen()
		fmt.Print("\033[?25l")
	}

	now := time.Now()
	if netInfo, ok := data["network"].(*network.Info); ok {
		metrics.ApplyNetwork(w.rates, netInfo, now)
	}
	if storageInfo, ok := data["storage"].(*storage.Info); ok {
		metrics.ApplyStorage(w.rates, storageInfo, now)
	}

	if w.logger != nil {
		if err := w.logger.WriteRow(now, data); err != nil {
			fmt.Fprintf(os.Stderr, "log error: %v\n", err)
		}
	}

	aggr := &output.AggregatedData{
		Timestamp:    now.UTC().Format(time.RFC3339),
		SectionOrder: w.sectionOrder,
		Sections:     data,
		Warnings:     warnings,
	}

	var formatter output.Formatter
	if w.jsonMode {
		formatter = output.NewJSONFormatter(false)
	} else {
		formatter = render.NewTextFormatter(!w.noColor, w.verbose, w.units, w.allProcesses)
	}

	fmt.Print(formatter.Format(aggr))
}

func (w *Watch) cleanup() {
	if !w.jsonMode && !w.noColor {
		fmt.Print("\033[?25h")
	}

	if w.logger != nil {
		w.logger.Close()
	}
}
