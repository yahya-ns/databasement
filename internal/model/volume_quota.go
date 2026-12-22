package model

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Volume config keys for the optional storage quota, mirroring the original
// application. Values are stored in the volume's config map.
const (
	VolumeConfigMaxStorageBytes      = "max_storage_bytes"
	VolumeConfigMaxStorageNotifyOnly = "max_storage_notify_only"
)

// MaxVolumeStorageBytesLimit caps the accepted quota at 1 EiB so projected
// usage calculations cannot overflow int64.
const MaxVolumeStorageBytesLimit int64 = 1 << 60

// IsBlankStorageLimit reports whether a submitted quota value means "no limit"
// (null or an empty string).
func IsBlankStorageLimit(raw any) bool {
	if raw == nil {
		return true
	}
	s, ok := raw.(string)
	return ok && strings.TrimSpace(s) == ""
}

// ParseMaxStorageBytes converts a submitted or stored quota value into bytes.
// It accepts JSON numbers, integer strings and integer Go types, rejecting
// zero, negative, fractional, non-numeric or out-of-range values.
func ParseMaxStorageBytes(raw any) (int64, error) {
	var value int64
	switch v := raw.(type) {
	case int:
		value = int64(v)
	case int64:
		value = v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v > float64(MaxVolumeStorageBytesLimit) || v < float64(math.MinInt64) {
			return 0, fmt.Errorf("maximum storage must be a whole number of bytes")
		}
		value = int64(v)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("maximum storage must be a whole number of bytes")
		}
		value = parsed
	default:
		return 0, fmt.Errorf("maximum storage must be a whole number of bytes")
	}
	if value <= 0 {
		return 0, fmt.Errorf("maximum storage must be greater than 0")
	}
	if value > MaxVolumeStorageBytesLimit {
		return 0, fmt.Errorf("maximum storage is too large")
	}
	return value, nil
}

// ParseStorageNotifyOnly converts a submitted or stored notify-only flag into
// a boolean. Blank values mean false.
func ParseStorageNotifyOnly(raw any) (bool, error) {
	if IsBlankStorageLimit(raw) {
		return false, nil
	}
	switch v := raw.(type) {
	case bool:
		return v, nil
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return false, fmt.Errorf("storage notify-only must be true or false")
		}
		return parsed, nil
	default:
		return false, fmt.Errorf("storage notify-only must be true or false")
	}
}
