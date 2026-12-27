package cmd

import (
	"encoding/json"
	"fmt"
	"os/user"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestToTimeE(t *testing.T) {
	base := time.Date(2006, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		arg       any
		expected  time.Time
		wantError bool
	}{
		// nanoseconds
		{"1136171045", base, false},
		{"1136171045.0", base, false},
		{"1136171045.1", base.Add(1e8 * time.Nanosecond), false},
		{json.Number("1136171045.1"), base.Add(1e8 * time.Nanosecond), false},
		{"1136171056.02", base.Add(11*time.Second + 2e7*time.Nanosecond), false},
		{"1136171045.000000001", base.Add(1 * time.Nanosecond), false},
		{"1136171045.123456789", base.Add(123456789 * time.Nanosecond), false},
		{"1136171045.12345678912345", base.Add(123456789 * time.Nanosecond), false},
		// negative Unix timestamps
		{"-1", time.Unix(-1, 0).UTC(), false},
		{"-1.25", time.Unix(-2, 750000000).UTC(), false},
		{json.Number("-1.25"), time.Unix(-2, 750000000).UTC(), false},
		{"-0.5", time.Unix(-1, 500000000).UTC(), false},
		{json.Number("-0.5"), time.Unix(-1, 500000000).UTC(), false},
		{"-0.000000001", time.Unix(-1, 999999999).UTC(), false},
		{"-1.12345678912345", time.Unix(-2, 876543211).UTC(), false},
		// parseJSON decodes numbers as float64
		{float64(1136171045), base, false},
		{float64(1136171045) + 0.5, base.Add(500000000 * time.Nanosecond), false},
		{float64(-1.25), time.Unix(-2, 750000000).UTC(), false},
		// cast.ToTimeE
		{1136171045, base, false},
		{"2006-01-02T03:04:05.123456789", base.Add(123456789 * time.Nanosecond), false},
		// error
		{"", time.Time{}, true},
		{".", time.Time{}, true},
		{"a.b", time.Time{}, true},
		{"1.a", time.Time{}, true},
		{"abc", time.Time{}, true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%v", tt.arg), func(t *testing.T) {
			tm, err := toTimeE(tt.arg)
			if tt.wantError {
				if err == nil {
					t.Errorf("expected error, but got no error")
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %+v", err)
				return
			}
			if !tt.expected.Equal(tm) {
				t.Errorf("expected %v, but actual %v", tt.expected, tm.UTC())
			}
		})
	}
}

func TestLoadLocation(t *testing.T) {
	for _, name := range []string{"", "UTC", "Local", "America/New_York", "Europe/Paris"} {
		want, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		first, err := loadLocation(name)
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", name, err)
		}
		if first.String() != want.String() {
			t.Errorf("%q: expected %v, but got %v", name, want, first)
		}
		// time.LoadLocation returns a new pointer each time it reads a zone file.
		if second, _ := loadLocation(name); second != first {
			t.Errorf("%q: expected the loaded location to be reused", name)
		}
	}

	for range 2 {
		if loc, err := loadLocation("No/Such_Zone"); err == nil {
			t.Errorf("expected an error, but got %v", loc)
		}
	}
}

func TestLoadLocationLimit(t *testing.T) {
	saved := locations
	t.Cleanup(func() { locations = saved })
	locations = map[string]*time.Location{}
	for i := range maxLocations {
		locations[strconv.Itoa(i)] = time.UTC
	}

	loc, err := loadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	if loc.String() != "Europe/Paris" {
		t.Errorf("expected Europe/Paris, but got %v", loc)
	}
	if len(locations) != maxLocations {
		t.Errorf("expected %d locations, but got %d", maxLocations, len(locations))
	}
}

func TestExpandHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	tests := []struct {
		name      string
		path      string
		want      string
		wantError bool
	}{
		{"empty", "", "", false},
		{"absolute", "/etc/stern/config.yaml", "/etc/stern/config.yaml", false},
		{"relative", "config.yaml", "config.yaml", false},
		{"tilde in middle", "foo/~/bar", "foo/~/bar", false},
		{"tilde only", "~", home, false},
		{"tilde slash", "~/", home, false},
		{"tilde subpath", "~/.config/stern/config.yaml", filepath.Join(home, ".config/stern/config.yaml"), false},
		{"other user with path", "~someone/config.yaml", "", true},
		{"other user without slash", "~someone", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandHomeDir(tt.path)
			if tt.wantError {
				if err == nil {
					t.Errorf("expected error, but got no error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("expected %q, but got %q", tt.want, got)
			}
		})
	}
}

func TestExpandHomeDirFallback(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skip("user.Current() unavailable")
	}

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	got, err := expandHomeDir("~/.config/stern/config.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(u.HomeDir, ".config/stern/config.yaml")
	if got != want {
		t.Errorf("expected %q, but got %q", want, got)
	}
}
