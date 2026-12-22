package jobs

import (
	"context"
	"fmt"
	"sort"
	"time"

	"databasement/internal/model"
)

// ApplyRetention deletes the unlocked snapshots of a backup configuration
// that its retention policy (days, gfs) no longer keeps and returns how many
// were deleted. "forever" and errors while deleting leave snapshots in place.
func (s *Service) ApplyRetention(ctx context.Context, backupID string) int {
	backup, err := s.store.FindBackup(backupID)
	if err != nil {
		s.logger.Printf("retention: load backup %s: %v", backupID, err)
		return 0
	}
	expired := s.expiredSnapshots(backup)
	deleted := 0
	for i := range expired {
		snap := &expired[i]
		ok, err := s.deleteSnapshotNow(ctx, snap, false)
		if err != nil {
			s.logger.Printf("retention: delete snapshot %s (%s): %v", snap.ID, snap.DatabaseName, err)
			continue
		}
		if ok {
			deleted++
		}
	}
	if deleted > 0 {
		s.logger.Printf("retention: backup %s deleted %d expired snapshot(s)", backup.ID, deleted)
	}
	return deleted
}

// ApplyRetentionAll applies every backup configuration's retention policy
// across organizations. With dryRun it only counts the expired snapshots.
func (s *Service) ApplyRetentionAll(ctx context.Context, dryRun bool) (int, error) {
	backups, err := s.store.ListBackupsWithRetention()
	if err != nil {
		return 0, err
	}
	total := 0
	for i := range backups {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		expired := s.expiredSnapshots(&backups[i])
		for j := range expired {
			snap := &expired[j]
			if dryRun {
				total++
				continue
			}
			ok, err := s.deleteSnapshotNow(ctx, snap, false)
			if err != nil {
				s.logger.Printf("retention: delete snapshot %s (%s): %v", snap.ID, snap.DatabaseName, err)
				continue
			}
			if ok {
				total++
			}
		}
	}
	return total, nil
}

func (s *Service) expiredSnapshots(backup *model.Backup) []model.Snapshot {
	policy := backup.RetentionPolicy
	if policy != "days" && policy != "gfs" {
		return nil
	}
	snapshots, err := s.store.ListSnapshotsForBackup(backup.ID)
	if err != nil {
		s.logger.Printf("retention: list snapshots for %s: %v", backup.ID, err)
		return nil
	}
	// Locked and already deleting snapshots are never candidates and never
	// occupy a keep slot.
	candidates := make([]model.Snapshot, 0, len(snapshots))
	for _, snap := range snapshots {
		if !snap.Locked && !snap.Deleting {
			candidates = append(candidates, snap)
		}
	}
	if policy == "gfs" {
		return expiredByGFS(candidates, backup, s.now().UTC())
	}
	return expiredByDays(candidates, backup.RetentionDays, s.now().UTC())
}

func expiredByDays(snapshots []model.Snapshot, retentionDays int, now time.Time) []model.Snapshot {
	if retentionDays <= 0 {
		return nil
	}
	cutoff := now.AddDate(0, 0, -retentionDays)
	var expired []model.Snapshot
	for _, snap := range snapshots {
		created := model.ParseTime(snap.CreatedAt)
		if !created.IsZero() && created.Before(cutoff) {
			expired = append(expired, snap)
		}
	}
	return expired
}

func expiredByGFS(snapshots []model.Snapshot, backup *model.Backup, now time.Time) []model.Snapshot {
	if backup.GfsKeepDaily <= 0 && backup.GfsKeepWeekly <= 0 && backup.GfsKeepMonthly <= 0 {
		return nil
	}
	groups := map[string][]model.Snapshot{}
	for _, snap := range snapshots {
		groups[snap.DatabaseName] = append(groups[snap.DatabaseName], snap)
	}
	keep := map[string]bool{}
	for _, group := range groups {
		// Newest first so "take N" and "first in period" pick recent copies.
		sorted := append([]model.Snapshot(nil), group...)
		sort.SliceStable(sorted, func(i, j int) bool {
			return model.ParseTime(sorted[i].CreatedAt).After(model.ParseTime(sorted[j].CreatedAt))
		})
		if backup.GfsKeepDaily > 0 {
			for i := 0; i < len(sorted) && i < backup.GfsKeepDaily; i++ {
				keep[sorted[i].ID] = true
			}
		}
		if backup.GfsKeepWeekly > 0 {
			for _, snap := range selectForPeriod(sorted, backup.GfsKeepWeekly, now, true) {
				keep[snap.ID] = true
			}
		}
		if backup.GfsKeepMonthly > 0 {
			for _, snap := range selectForPeriod(sorted, backup.GfsKeepMonthly, now, false) {
				keep[snap.ID] = true
			}
		}
	}
	var expired []model.Snapshot
	for _, snap := range snapshots {
		if !keep[snap.ID] {
			expired = append(expired, snap)
		}
	}
	return expired
}

// selectForPeriod picks the newest snapshot inside each of the last `periods`
// weeks (Monday-based) or calendar months, matching the original GFS tiers.
func selectForPeriod(sortedNewestFirst []model.Snapshot, periods int, now time.Time, weekly bool) []model.Snapshot {
	var selected []model.Snapshot
	for i := 0; i < periods; i++ {
		var start, end time.Time
		if weekly {
			day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			offset := (int(day.Weekday()) + 6) % 7 // Monday = 0
			start = day.AddDate(0, 0, -offset-7*i)
			end = start.AddDate(0, 0, 7)
		} else {
			first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -i, 0)
			start = first
			end = first.AddDate(0, 1, 0)
		}
		for _, snap := range sortedNewestFirst {
			created := model.ParseTime(snap.CreatedAt)
			if created.IsZero() {
				continue
			}
			if !created.Before(start) && created.Before(end) {
				selected = append(selected, snap)
				break
			}
		}
	}
	return selected
}

// RetentionDescription is a small helper used by logs and tests.
func RetentionDescription(b *model.Backup) string {
	switch b.RetentionPolicy {
	case "days":
		return fmt.Sprintf("%d days", b.RetentionDays)
	case "gfs":
		return fmt.Sprintf("GFS %dd/%dw/%dm", b.GfsKeepDaily, b.GfsKeepWeekly, b.GfsKeepMonthly)
	default:
		return "forever"
	}
}
