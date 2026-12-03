// Package collect is the single registry of system-information sections.
//
// Every section is declared once, in Names (display order) and in registry
// (how to gather it). The CLI, watch, TUI and web front-ends all go through
// Run; none of them keeps its own list of section names.
package collect

import (
	"context"
	"fmt"
	"sync"

	"github.com/user/sysinfogo/internal/battery"
	"github.com/user/sysinfogo/internal/cpu"
	"github.com/user/sysinfogo/internal/gpu"
	"github.com/user/sysinfogo/internal/memory"
	"github.com/user/sysinfogo/internal/motherboard"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/processes"
	"github.com/user/sysinfogo/internal/storage"
	"github.com/user/sysinfogo/internal/summary"
)

// Names lists every section in canonical display order.
var Names = []string{
	"summary", "cpu", "memory", "storage", "gpu",
	"network", "motherboard", "processes", "battery",
}

type collectFunc func(context.Context) (any, []output.Warning)

var registry = map[string]collectFunc{
	"summary":     wrap("summary", summary.Collect),
	"cpu":         wrap("cpu", cpu.Collect),
	"memory":      wrap("memory", memory.Collect),
	"storage":     wrap("storage", storage.Collect),
	"gpu":         wrap("gpu", gpu.Collect),
	"network":     wrap("network", network.Collect),
	"motherboard": wrap("motherboard", motherboard.Collect),
	"processes":   wrap("processes", processes.Collect),
	"battery":     wrap("battery", battery.Collect),
}

// wrap adapts a collector's (*T, warnings, error) signature to collectFunc.
// On error or a nil payload it yields an untyped nil, so callers can rely on
// `results[name] == nil` (a typed-nil pointer would slip through and panic the
// formatters), and surfaces the error as an explicit Warning so failed
// sections never vanish silently.
func wrap[T any](name string, fn func(context.Context) (*T, []output.Warning, error)) collectFunc {
	return func(ctx context.Context) (any, []output.Warning) {
		v, warns, err := fn(ctx)
		if err != nil {
			warns = append(warns, output.Warning{
				Section: name,
				Message: fmt.Sprintf("Не удалось собрать раздел %s: %v", name, err),
			})
			return nil, warns
		}
		if v == nil {
			return nil, warns
		}
		return v, warns
	}
}

// Known reports whether name is a registered section.
func Known(name string) bool {
	_, ok := registry[name]
	return ok
}

// Run gathers the named sections concurrently. Sections that fail to collect
// are omitted from the result map rather than stored as nil.
func Run(ctx context.Context, names []string) (map[string]any, []output.Warning) {
	results := make(map[string]any, len(names))
	var warnings []output.Warning
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, name := range names {
		fn := registry[name]
		if fn == nil {
			continue
		}
		wg.Add(1)
		go func(n string, f collectFunc) {
			defer wg.Done()
			info, warns := f(ctx)
			mu.Lock()
			if info != nil {
				results[n] = info
			}
			warnings = append(warnings, warns...)
			mu.Unlock()
		}(name, fn)
	}
	wg.Wait()
	return results, warnings
}
