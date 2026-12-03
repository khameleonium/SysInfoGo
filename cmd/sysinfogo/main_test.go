package main

import (
	"reflect"
	"testing"
)

func TestNormalizeSmartArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"bare -smart", []string{"sysinfogo", "-smart"}, []string{"sysinfogo", "-smart=all"}},
		{"bare --sm", []string{"sysinfogo", "--sm"}, []string{"sysinfogo", "-smart=all"}},
		{"smart with target", []string{"sysinfogo", "--smart", "a"}, []string{"sysinfogo", "--smart", "a"}},
		{"smart followed by flag", []string{"sysinfogo", "-sm", "-j"}, []string{"sysinfogo", "-smart=all", "-j"}},
		{"smart negative index not treated as flag", []string{"sysinfogo", "-smart", "-1"}, []string{"sysinfogo", "-smart", "-1"}},
		{"value of --html not rewritten", []string{"sysinfogo", "--html", "-smart"}, []string{"sysinfogo", "--html", "-smart"}},
		{"stop at --", []string{"sysinfogo", "--", "-smart"}, []string{"sysinfogo", "--", "-smart"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeSmartArgs(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("normalizeSmartArgs(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
