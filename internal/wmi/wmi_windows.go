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
	defer service.Release()

	rowsRaw, err := oleutil.CallMethod(service, "ExecQuery", wql)
	if err != nil {
		return nil, err
	}
	rows := rowsRaw.ToIDispatch()
	defer rows.Release()

	countVar, err := oleutil.GetProperty(rows, "Count")
	if err != nil {
		return nil, err
	}
	count := int(countVar.Val)

	var records []map[string]string
	for i := 0; i < count; i++ {
		itemRaw, err := oleutil.CallMethod(rows, "ItemIndex", i)
		if err != nil {
			continue
		}
		item := itemRaw.ToIDispatch()

		rec := make(map[string]string, len(fields))
		for _, f := range fields {
			prop, err := oleutil.GetProperty(item, f)
			if err != nil {
				continue
			}
			if v := prop.Value(); v != nil {
				rec[f] = strings.TrimSpace(fmt.Sprintf("%v", v))
			}
			prop.Clear()
		}
		item.Release()

		if len(rec) > 0 {
			records = append(records, rec)
		}
	}
	return records, nil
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
func QueryRecordsLive(_ context.Context, class, fields, namespace string) []map[string]string {
	fieldList := splitFields(fields)
	wql := fmt.Sprintf("SELECT %s FROM %s", strings.Join(fieldList, ", "), class)
	records, err := comQuery(namespace, wql, fieldList)
	if err != nil {
		return nil
	}
	return records
}

// QueryList is a backward-compatible wrapper that translates wmic.exe-style arguments
// into a native WMI query. It returns raw text in key=value format for ParseList.
//
// Deprecated: Use QueryRecords directly for better performance and type safety.
//
// Supported argument patterns:
//   - "path", "Win32_ClassName", "get", "Field1,Field2"              (standard)
//   - "path", "namespace:ClassName", "get", "Field1,Field2"          (custom namespace)
//   - "baseboard", "get", "Field1,Field2"                            (wmic alias)
//   - "bios", "get", "Field1,Field2"                                 (wmic alias)
func QueryList(ctx context.Context, args ...string) string {
	class, fields, namespace := parseWmicArgs(args)
	if class == "" || fields == "" {
		return ""
	}

	records := QueryRecords(ctx, class, fields, namespace)
	if len(records) == 0 {
		return ""
	}

	// Convert records back to wmic-style text for backward compatibility
	var sb strings.Builder
	for _, rec := range records {
		for k, v := range rec {
			sb.WriteString(k)
			sb.WriteByte('=')
			sb.WriteString(v)
			sb.WriteByte('\n')
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

// parseWmicArgs translates wmic.exe command-line arguments into WQL components.
func parseWmicArgs(args []string) (class, fields, namespace string) {
	namespace = "" // default: root\cimv2

	// Handle wmic aliases: "baseboard get ..." -> Win32_BaseBoard
	if len(args) >= 3 {
		alias := strings.ToLower(args[0])
		if alias == "baseboard" && strings.ToLower(args[1]) == "get" {
			return "Win32_BaseBoard", args[2], namespace
		}
		if alias == "bios" && strings.ToLower(args[1]) == "get" {
			return "Win32_BIOS", args[2], namespace
		}
	}

	// Handle "path" prefix: "path", "ClassName", "get", "Fields"
	if len(args) >= 4 && strings.ToLower(args[0]) == "path" && strings.ToLower(args[2]) == "get" {
		classArg := args[1]
		fields = args[3]

		// Check for namespace:class format (e.g. "root\OpenHardwareMonitor:Sensor")
		if idx := strings.LastIndex(classArg, ":"); idx > 0 {
			namespace = classArg[:idx]
			class = classArg[idx+1:]
		} else {
			class = classArg
		}
		return class, fields, namespace
	}

	return "", "", ""
}

// ParseList parses a block of key=value text output into a list of maps.
// Kept for backward compatibility with callers that haven't migrated to QueryRecords.
func ParseList(raw string) []map[string]string {
	var results []map[string]string
	var current map[string]string

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(current) > 0 {
				results = append(results, current)
				current = nil
			}
			continue
		}
		if current == nil {
			current = make(map[string]string)
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			current[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	if len(current) > 0 {
		results = append(results, current)
	}
	return results
}
