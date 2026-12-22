package engine

import (
	"errors"
	"fmt"

	"databasement/internal/model"
)

// ErrStorageQuotaExceeded marks a transfer blocked because uploading the
// archive would push the volume past its configured storage limit.
var ErrStorageQuotaExceeded = errors.New("storage quota exceeded")

// storageQuotaError carries the human-readable overage message while matching
// ErrStorageQuotaExceeded through errors.Is.
type storageQuotaError struct {
	message string
}

func (e *storageQuotaError) Error() string { return e.message }

func (e *storageQuotaError) Is(target error) bool {
	return target == ErrStorageQuotaExceeded
}

// storageLimit returns the configured byte limit and whether one is set.
func (v VolumeConfig) storageLimit() (int64, bool) {
	if v.Config == nil {
		return 0, false
	}
	raw, ok := v.Config[model.VolumeConfigMaxStorageBytes]
	if !ok || model.IsBlankStorageLimit(raw) {
		return 0, false
	}
	limit, err := model.ParseMaxStorageBytes(raw)
	if err != nil {
		return 0, false
	}
	return limit, true
}

// storageLimitNotifyOnly reports whether exceeding the limit should only warn
// instead of blocking the upload.
func (v VolumeConfig) storageLimitNotifyOnly() bool {
	if v.Config == nil {
		return false
	}
	raw, ok := v.Config[model.VolumeConfigMaxStorageNotifyOnly]
	if !ok {
		return false
	}
	notifyOnly, err := model.ParseStorageNotifyOnly(raw)
	if err != nil {
		return false
	}
	return notifyOnly
}

// checkStorageQuota enforces a volume's storage limit before an upload. It is
// skipped when no limit is configured or when current usage is unknown. A
// notify-only volume logs a warning and still allows the upload.
func checkStorageQuota(vol VolumeConfig, fileSize int64, log Logger) error {
	limit, ok := vol.storageLimit()
	if !ok || vol.UsedBytes == nil {
		return nil
	}
	projected := *vol.UsedBytes + fileSize
	if projected <= limit {
		return nil
	}
	message := fmt.Sprintf(
		"Storage limit reached for volume %q. This backup (%s) would bring total usage to %s, over the %s limit. The file was not uploaded - free up space by deleting old snapshots.",
		vol.Name, humanSize(fileSize), humanSize(projected), humanSize(limit),
	)
	if vol.storageLimitNotifyOnly() {
		logf(log, "warning", "%s Notify-only mode is enabled, so the backup is uploaded anyway.", message)
		return nil
	}
	return &storageQuotaError{message: message}
}
