package tui

import (
	"reflect"
	"slices"
	"testing"
)

func TestSchemes(t *testing.T) {
	names := SchemeNames()
	want := []string{
		"default", "catppuccin", "catppuccin-latte", "everforest", "everforest-light",
		"gruvbox", "gruvbox-light", "kanagawa", "kanagawa-lotus", "nord", "onedark",
		"rose-pine", "rose-pine-dawn", "tokyonight", "tokyonight-day",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("SchemeNames() = %v", names)
	}
	def := DefaultTheme()
	for _, n := range names {
		th, ok := Scheme(n)
		if !ok {
			t.Fatalf("Scheme(%q): not found", n)
		}
		if err := th.Validate(); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		// Every role is set, so no default ANSI color shows through.
		for r := range def {
			if _, ok := th[r]; !ok {
				t.Errorf("%s: no role %q", n, r)
			}
		}
	}
	if th, _ := Scheme(DefaultScheme); !reflect.DeepEqual(th, def) {
		t.Errorf("default scheme = %v", th)
	}
	if _, ok := Scheme("solarized"); ok {
		t.Errorf("Scheme(solarized): found")
	}
}
