//go:build windows

package power

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Thin syscall bindings to wevtapi.dll — the modern Windows Event Log API
// (EvtQuery/EvtNext/EvtRender). This talks to the OS API directly; it never
// shells out to wevtutil.exe or parses `Get-WinEvent` text output.
var (
	modWevtapi    = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery  = modWevtapi.NewProc("EvtQuery")
	procEvtNext   = modWevtapi.NewProc("EvtNext")
	procEvtRender = modWevtapi.NewProc("EvtRender")
	procEvtClose  = modWevtapi.NewProc("EvtClose")
)

const (
	evtQueryChannelPath      = 0x1
	evtQueryReverseDirection = 0x200
	evtQueryTolerateErrors   = 0x1000

	evtRenderEventXml = 1

	// maxEventXMLBytes bounds EvtRender buffer allocation for a single event.
	maxEventXMLBytes = 16 << 20 // 16 MiB
)

type evtHandle uintptr

// evtAvailable reports whether wevtapi.dll's exports resolved. It is false on
// the (very unlikely) system that lacks the modern Event Log API entirely, so
// callers can fall back cleanly instead of crashing on a nil proc call.
func evtAvailable() bool {
	return modWevtapi.Load() == nil &&
		procEvtQuery.Find() == nil && procEvtNext.Find() == nil &&
		procEvtRender.Find() == nil && procEvtClose.Find() == nil
}

// evtQuery runs an XPath/structured-XML query against live channels (Path is
// unused and must be empty for a <QueryList> query; the channels it selects
// are named inside the query itself).
func evtQuery(query string) (evtHandle, error) {
	qPtr, err := windows.UTF16PtrFromString(query)
	if err != nil {
		return 0, err
	}
	// Reverse direction (newest-first) ensures that if maxWinEvents is hit on
	// a busy log, the most recent session and incidents are preserved.
	flags := uintptr(evtQueryChannelPath | evtQueryReverseDirection | evtQueryTolerateErrors)
	r, _, e := procEvtQuery.Call(0, 0, uintptr(unsafe.Pointer(qPtr)), flags)
	if r == 0 {
		return 0, normalizeEvtErr(e)
	}
	return evtHandle(r), nil
}

// evtNext pulls up to `count` result handles from a query. It returns
// (nil, nil) once the result set is exhausted.
func evtNext(query evtHandle, count int) ([]evtHandle, error) {
	if count <= 0 {
		return nil, nil
	}
	raw := make([]uintptr, count)
	var returned uint32
	r, _, e := procEvtNext.Call(
		uintptr(query), uintptr(count), uintptr(unsafe.Pointer(&raw[0])),
		2000, 0, uintptr(unsafe.Pointer(&returned)),
	)
	if r == 0 {
		// Close any handles that may have been populated before a partial error.
		n := int(returned)
		if n > count {
			n = count
		}
		for i := 0; i < n; i++ {
			evtClose(evtHandle(raw[i]))
		}
		err := normalizeEvtErr(e)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return nil, nil
		}
		return nil, err
	}
	n := int(returned)
	if n > count {
		n = count
	}
	out := make([]evtHandle, n)
	for i := range out {
		out[i] = evtHandle(raw[i])
	}
	return out, nil
}

// evtRenderXML renders one event handle to its full XML representation.
func evtRenderXML(event evtHandle) (string, error) {
	var used, propCount uint32
	// First call with a zero buffer just to learn the required size.
	_, _, e1 := procEvtRender.Call(0, uintptr(event), evtRenderEventXml, 0, 0,
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&propCount)))
	if used == 0 {
		if err := normalizeEvtErr(e1); err != nil && !errors.Is(err, windows.ERROR_SUCCESS) {
			return "", err
		}
		return "", errors.New("power: EvtRender reported zero size")
	}
	if used > maxEventXMLBytes {
		return "", errors.New("power: EvtRender size exceeds safety cap")
	}

	buf := make([]uint16, used/2+1)
	r, _, e := procEvtRender.Call(0, uintptr(event), evtRenderEventXml,
		uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&propCount)))
	if r == 0 {
		return "", normalizeEvtErr(e)
	}
	return windows.UTF16ToString(buf), nil
}

func evtClose(h evtHandle) {
	if h != 0 {
		procEvtClose.Call(uintptr(h))
	}
}

// normalizeEvtErr turns the raw syscall return into a windows.Errno so
// callers can compare against documented constants (ERROR_ACCESS_DENIED,
// ERROR_NO_MORE_ITEMS, ...).
func normalizeEvtErr(e error) error {
	if errno, ok := e.(syscall.Errno); ok {
		return windows.Errno(errno)
	}
	return e
}
