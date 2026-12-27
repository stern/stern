package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cast"
)

func toTime(a any) time.Time {
	t, _ := toTimeE(a)
	return t
}

func toTimeE(a any) (time.Time, error) {
	switch v := a.(type) {
	case string:
		if t, ok := parseUnixTimeNanoString(v); ok {
			return t, nil
		}
	case json.Number:
		if t, ok := parseUnixTimeNanoString(v.String()); ok {
			return t, nil
		}
	case float64:
		// parseJSON decodes numbers as float64; format without an exponent
		// so the same Unix timestamp handling applies as for string input.
		if t, ok := parseUnixTimeNanoString(strconv.FormatFloat(v, 'f', -1, 64)); ok {
			return t, nil
		}
	}
	return cast.ToTimeE(a)
}

func parseUnixTimeNanoString(num string) (time.Time, bool) {
	parts := strings.Split(num, ".")
	if len(parts) > 2 {
		return time.Time{}, false
	}

	sec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, false
	}

	var nsec int64
	if len(parts) == 2 {
		// convert fraction part to nanoseconds
		const digits = 9
		frac := parts[1]
		if len(frac) > digits {
			frac = frac[:digits]
		} else if len(frac) < digits {
			frac = frac + strings.Repeat("0", digits-len(frac))
		}
		nsec, err = strconv.ParseInt(frac, 10, 64)
		if err != nil {
			return time.Time{}, false
		}
	}
	if strings.HasPrefix(num, "-") {
		nsec = -nsec
	}
	return time.Unix(sec, nsec), true
}

// maxLocations limits the cache in loadLocation, because a template can take
// the time zone name from the log message.
const maxLocations = 100

var (
	locationsMu sync.RWMutex
	locations   = map[string]*time.Location{}
)

// loadLocation is time.LoadLocation with a cache. time.LoadLocation reads and
// parses the time zone file on every call, and templates call this for every
// log line, from the goroutines of all tails.
func loadLocation(name string) (*time.Location, error) {
	locationsMu.RLock()
	loc, ok := locations[name]
	locationsMu.RUnlock()
	if ok {
		return loc, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locationsMu.Lock()
	defer locationsMu.Unlock()
	if len(locations) < maxLocations {
		locations[name] = loc
	}
	return loc, nil
}

// expandHomeDir expands a leading "~" in path to the current user's home directory.
func expandHomeDir(path string) (string, error) {
	if len(path) == 0 || path[0] != '~' {
		return path, nil
	}

	if len(path) > 1 && path[1] != '/' && path[1] != '\\' {
		return "", errors.New("cannot expand user-specific home dir")
	}

	dir, err := os.UserHomeDir()
	if err != nil {
		u, uerr := user.Current()
		if uerr != nil || u.HomeDir == "" {
			return "", err
		}
		dir = u.HomeDir
	}

	return filepath.Join(dir, path[1:]), nil
}
