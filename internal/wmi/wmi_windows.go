package wmi

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

var (
	cacheMutex sync.RWMutex
	cacheMap   = make(map[string][]map[string]string)

	// comMutex serialises WMI access. COM apartments are per-thread and the
	// collectors query WMI from several goroutines at once; serialising here is
	// simpler and safer than juggling apartments, and WMI calls are cheap.
	comMutex sync.Mutex
)

// HRESULT codes from CoInitializeEx we treat as "COM already usable".
const (
	sFalse          = 0x00000001
	rpcEChangedMode = 0x80010106
)

// comQuery runs a WQL query through go-ole and returns each row as a
// field->string map. It is the single native entry point to WMI.
func comQuery(namespace, wql string, fields []string) ([]map[string]string, error) {
	comMutex.Lock()
	defer comMutex.Unlock()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	needUninit := true
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		oe, ok := err.(*ole.OleError)
		if !ok {
			return nil, err
		}
		switch oe.Code() {
		case sFalse:
			// already initialised on this thread; still balance with Uninitialize
		case rpcEChangedMode:
			needUninit = false // COM up in another mode, use as-is
		default:
			return nil, err
		}
	}
	if needUninit {
		defer ole.CoUninitialize()
	}

	if namespace == "" {
		namespace = `root\cimv2`
	}

	locator, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return nil, err
	}
	defer locator.Release()

	wmiDisp, err := locator.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, err
	}
	defer wmiDisp.Release()

	svcRaw, err := oleutil.CallMethod(wmiDisp, "ConnectServer", ".", namespace)
	if err != nil {
		return nil, err
	}
	service := svcRaw.ToIDispatch()
	if service == nil {
		_ = svcRaw.Clear() // best-effort VARIANT cleanup when non-dispatch
		return nil, fmt.Errorf("wmi: ConnectServer returned nil IDispatch")
	}
	defer service.Release()

	rowsRaw, err := oleutil.CallMethod(service, "ExecQuery", wql)
	if err != nil {
		return nil, err
	}
	rows := rowsRaw.ToIDispatch()
	if rows == nil {
		_ = rowsRaw.Clear() // best-effort VARIANT cleanup when non-dispatch
		return nil, fmt.Errorf("wmi: ExecQuery returned nil IDispatch")
	}
	defer rows.Release()

	countVar, err := oleutil.GetProperty(rows, "Count")
	if err != nil {
		return nil, err
	}
	count := int(countVar.Val)
	_ = countVar.Clear() // best-effort VARIANT cleanup

	records := make([]map[string]string, 0, count)
	for i := 0; i < count; i++ {
		itemRaw, err := oleutil.CallMethod(rows, "ItemIndex", i)
		if err != nil {
			continue
		}
		item := itemRaw.ToIDispatch()
		if item == nil {
			_ = itemRaw.Clear() // best-effort VARIANT cleanup
			continue
		}

		rec := make(map[string]string, len(fields))
		for _, f := range fields {
			prop, err := oleutil.GetProperty(item, f)
			if err != nil {
				continue
			}
			if prop.VT&ole.VT_ARRAY != 0 {
				if arr := prop.ToArray(); arr != nil {
					var parts []string
					for _, elem := range arr.ToValueArray() {
						if elem == nil {
							continue
						}
						if trimmed := strings.TrimSpace(fmt.Sprintf("%v", elem)); trimmed != "" {
							parts = append(parts, trimmed)
						}
					}
					if len(parts) > 0 {
						rec[f] = strings.Join(parts, ",")
					}
				}
			} else if v := prop.Value(); v != nil {
				rec[f] = formatVariantValue(v)
			}
			_ = prop.Clear() // best-effort VARIANT cleanup
		}
		item.Release()

		if len(rec) > 0 {
			records = append(records, rec)
		}
	}
	return records, nil
}

// formatVariantValue converts a go-ole VARIANT value (including SafeArrays
// like DNSServerSearchOrder) into a trimmed string.
func formatVariantValue(v any) string {
	switch val := v.(type) {
	case []string:
		return strings.TrimSpace(strings.Join(val, ","))
	case []any:
		parts := make([]string, 0, len(val))
		for _, elem := range val {
			if elem != nil {
				if s := strings.TrimSpace(fmt.Sprintf("%v", elem)); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, ",")
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
}

// isDynamicQuery returns true for classes whose data changes at runtime and so
// must never be served from the process-lifetime cache.
func isDynamicQuery(class string) bool {
	lower := strings.ToLower(class)
	return strings.Contains(lower, "battery") ||
		strings.Contains(lower, "thermal") ||
		strings.Contains(lower, "temperature") ||
		strings.Contains(lower, "sensor") ||
		strings.Contains(lower, "fan")
}

func splitFields(fields string) []string {
	list := strings.Split(fields, ",")
	for i := range list {
		list[i] = strings.TrimSpace(list[i])
	}
	return list
}

// QueryRecords executes a WMI query and returns each row as a field->string map.
// It is the native replacement for spawning wmic.exe.
//
//   - class:     WMI class name, e.g. "Win32_Processor"
//   - fields:    comma-separated property names, e.g. "L2CacheSize,MaxClockSpeed"
//   - namespace: WMI namespace, e.g. `root\cimv2` (empty defaults to root\cimv2)
//
// Results for static classes are cached for the process lifetime; classes whose
// data changes (battery, sensors, fans) are always queried live. Use
// QueryRecordsLive for data that changes but is not covered by isDynamicQuery
// (e.g. disk topology).
// QueryRecords executes a WMI query and returns each row as a read-only
// field->string map. Static classes are cached for the process lifetime;
// callers must not mutate the returned maps.
func QueryRecords(ctx context.Context, class, fields, namespace string) []map[string]string {
	if isDynamicQuery(class) {
		return QueryRecordsLive(ctx, class, fields, namespace)
	}

	cacheKey := namespace + "|" + class + "|" + fields
	cacheMutex.RLock()
	val, ok := cacheMap[cacheKey]
	cacheMutex.RUnlock()
	if ok {
		return val
	}

	records := QueryRecordsLive(ctx, class, fields, namespace)
	if len(records) > 0 {
		cacheMutex.Lock()
		cacheMap[cacheKey] = records
		cacheMutex.Unlock()
	}
	return records
}

// QueryRecordsLive is QueryRecords without any caching.
func QueryRecordsLive(ctx context.Context, class, fields, namespace string) []map[string]string {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	fieldList := splitFields(fields)
	wql := fmt.Sprintf("SELECT %s FROM %s", strings.Join(fieldList, ", "), class)
	records, err := comQuery(namespace, wql, fieldList)
	if err != nil {
		return nil
	}
	return records
}
