package color

import (
	"testing"

	fatihcolor "github.com/fatih/color"
)

func TestNewRespectsColorMode(t *testing.T) {
	for _, tt := range []struct {
		name    string
		noColor string
		mode    string
		want    bool
	}{
		{"auto without NO_COLOR", "", "auto", false},
		{"always without NO_COLOR", "", "always", true},
		{"auto with NO_COLOR", "1", "auto", false},
		{"always with NO_COLOR", "1", "always", true},
		{"never with NO_COLOR", "1", "never", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.noColor == "" {
				t.Setenv("NO_COLOR", "")
			} else {
				t.Setenv("NO_COLOR", tt.noColor)
			}
			oldNoColor := fatihcolor.NoColor
			defer func() { fatihcolor.NoColor = oldNoColor }()
			fatihcolor.NoColor = tt.mode != "always"
			SetMode(tt.mode)
			defer SetMode("auto")
			got := New(fatihcolor.FgRed).Sprint("test")
			if hasANSI := got != "test"; hasANSI != tt.want {
				t.Fatalf("ANSI output = %v, want %v: %q", hasANSI, tt.want, got)
			}
		})
	}
}
