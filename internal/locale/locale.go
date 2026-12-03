package locale

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

var (
	mu           sync.RWMutex
	translations map[string]string
)

// Load reads optional sysinfogo_locale.json, checking the current working
// directory first and then the directory containing the executable.
func Load() error {
	loaded := make(map[string]string)

	candidates := []string{"sysinfogo_locale.json"}
	if exe, err := os.Executable(); err == nil {
		exePath := filepath.Join(filepath.Dir(exe), "sysinfogo_locale.json")
		candidates = append(candidates, exePath)
	}

	var lastErr error
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				lastErr = err
			}
			continue
		}
		if err := json.Unmarshal(data, &loaded); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		break
	}

	mu.Lock()
	translations = loaded
	mu.Unlock()
	return lastErr
}

// T translates key using the loaded dictionary, falling back to key when
// missing or mapped to an empty string.
func T(key string) string {
	mu.RLock()
	val, ok := translations[key]
	mu.RUnlock()
	if ok && val != "" {
		return val
	}
	return key
}

// GetDictionary returns a safe copy of the currently loaded translation map.
func GetDictionary() map[string]string {
	mu.RLock()
	defer mu.RUnlock()
	out := make(map[string]string, len(translations))
	for k, v := range translations {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// SaveDefault writes DefaultDictionary to path as pretty-printed JSON.
func SaveDefault(path string) error {
	data, err := json.MarshalIndent(DefaultDictionary, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
