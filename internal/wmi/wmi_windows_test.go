package wmi

import (
	"reflect"
	"testing"
)

func TestParseList(t *testing.T) {
	raw := "Name=Test\r\nValue=123\r\n\r\nName=Test2\r\nValue=456\r\n\r\n"
	records := ParseList(raw)

	if len(records) != 2 {
		t.Fatalf("Expected 2 records, got %d", len(records))
	}

	expected1 := map[string]string{"Name": "Test", "Value": "123"}
	if !reflect.DeepEqual(records[0], expected1) {
		t.Errorf("First record mismatch: expected %v, got %v", expected1, records[0])
	}

	expected2 := map[string]string{"Name": "Test2", "Value": "456"}
	if !reflect.DeepEqual(records[1], expected2) {
		t.Errorf("Second record mismatch: expected %v, got %v", expected2, records[1])
	}
}

func TestParseListEmpty(t *testing.T) {
	raw := "\r\n\r\n"
	records := ParseList(raw)
	if len(records) != 0 {
		t.Errorf("Expected 0 records, got %d", len(records))
	}
}

func TestParseWmicArgs(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantClass string
		wantField string
		wantNS    string
	}{
		{
			name:      "standard path query",
			args:      []string{"path", "Win32_Processor", "get", "L2CacheSize,L3CacheSize"},
			wantClass: "Win32_Processor",
			wantField: "L2CacheSize,L3CacheSize",
			wantNS:    "",
		},
		{
			name:      "namespace:class format",
			args:      []string{"path", "root\\OpenHardwareMonitor:Sensor", "get", "Name,Value,SensorType"},
			wantClass: "Sensor",
			wantField: "Name,Value,SensorType",
			wantNS:    "root\\OpenHardwareMonitor",
		},
		{
			name:      "baseboard alias",
			args:      []string{"baseboard", "get", "Manufacturer,Product,SerialNumber"},
			wantClass: "Win32_BaseBoard",
			wantField: "Manufacturer,Product,SerialNumber",
			wantNS:    "",
		},
		{
			name:      "bios alias",
			args:      []string{"bios", "get", "Manufacturer,SMBIOSBIOSVersion,ReleaseDate"},
			wantClass: "Win32_BIOS",
			wantField: "Manufacturer,SMBIOSBIOSVersion,ReleaseDate",
			wantNS:    "",
		},
		{
			name:      "empty args",
			args:      []string{},
			wantClass: "",
			wantField: "",
			wantNS:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			class, fields, ns := parseWmicArgs(tt.args)
			if class != tt.wantClass {
				t.Errorf("class: got %q, want %q", class, tt.wantClass)
			}
			if fields != tt.wantField {
				t.Errorf("fields: got %q, want %q", fields, tt.wantField)
			}
			if ns != tt.wantNS {
				t.Errorf("namespace: got %q, want %q", ns, tt.wantNS)
			}
		})
	}
}
