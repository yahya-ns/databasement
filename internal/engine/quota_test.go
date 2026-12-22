package engine

import (
	"errors"
	"strings"
	"testing"
)

type captureLogger struct {
	entries []string
}

func (l *captureLogger) Log(level, message string) {
	l.entries = append(l.entries, level+": "+message)
}

func int64Ptr(v int64) *int64 { return &v }

func TestCheckStorageQuota(t *testing.T) {
	used := int64Ptr(90)
	vol := VolumeConfig{
		Name:      "Primary",
		Type:      "local",
		Config:    map[string]any{"max_storage_bytes": float64(100)},
		UsedBytes: used,
	}
	err := checkStorageQuota(vol, 20, &captureLogger{})
	if !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("expected ErrStorageQuotaExceeded, got %v", err)
	}
	if !strings.Contains(err.Error(), "Storage limit reached") || !strings.Contains(err.Error(), "Primary") {
		t.Fatalf("unexpected quota message: %v", err)
	}

	// Exactly reaching the limit is allowed.
	vol.UsedBytes = int64Ptr(80)
	if err := checkStorageQuota(vol, 20, &captureLogger{}); err != nil {
		t.Fatalf("projected usage at the limit should be allowed: %v", err)
	}

	// Unknown usage (remote agent) skips enforcement.
	vol.UsedBytes = nil
	if err := checkStorageQuota(vol, 20, &captureLogger{}); err != nil {
		t.Fatalf("unknown usage should skip quota: %v", err)
	}

	// No configured limit skips enforcement.
	vol.UsedBytes = int64Ptr(1000)
	vol.Config = map[string]any{}
	if err := checkStorageQuota(vol, 20, &captureLogger{}); err != nil {
		t.Fatalf("volume without limit should not be blocked: %v", err)
	}
}

func TestCheckStorageQuotaNotifyOnly(t *testing.T) {
	log := &captureLogger{}
	vol := VolumeConfig{
		Name:      "Capped",
		Type:      "local",
		Config:    map[string]any{"max_storage_bytes": int64(10), "max_storage_notify_only": true},
		UsedBytes: int64Ptr(9),
	}
	if err := checkStorageQuota(vol, 5, log); err != nil {
		t.Fatalf("notify-only volume should allow the upload: %v", err)
	}
	if len(log.entries) == 0 || !strings.Contains(log.entries[0], "warning:") || !strings.Contains(log.entries[0], "Notify-only") {
		t.Fatalf("expected a warning log entry, got %v", log.entries)
	}
}
