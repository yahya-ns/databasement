package jobs

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"databasement/internal/engine"
	"databasement/internal/model"
)

// VerifyResult summarises one snapshot file verification pass.
type VerifyResult struct {
	Snapshots    int `json:"snapshots"`
	Files        int `json:"files"`
	MissingFiles int `json:"missing_files"`
	NewlyMissing int `json:"newly_missing"`
}

const (
	envVerifyFiles     = "DATABASEMENT_VERIFY_FILES"
	envVerifyFilesCron = "DATABASEMENT_VERIFY_FILES_CRON"
)

// verificationPolicy resolves whether scheduled verification runs and on which
// cron expression. The environment overrides the stored setting; the defaults
// are enabled with a daily 05:00 run.
func (s *Service) verificationPolicy() (bool, string) {
	enabled := true
	cronExpr := model.DefaultVerifyFilesCron
	if raw := strings.TrimSpace(os.Getenv(envVerifyFiles)); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			enabled = parsed
		}
	} else if raw, ok, err := s.store.GetSetting(model.SettingVerifyFiles); err == nil && ok {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			enabled = parsed
		}
	}
	if raw := strings.TrimSpace(os.Getenv(envVerifyFilesCron)); raw != "" {
		cronExpr = raw
	} else if raw, ok, err := s.store.GetSetting(model.SettingVerifyFilesCron); err == nil && ok && strings.TrimSpace(raw) != "" {
		cronExpr = strings.TrimSpace(raw)
	}
	return enabled, cronExpr
}

// RunDueSnapshotVerification checks every organization's snapshot files when
// the configured cron occurrence has passed since the last run. The watermark
// is stored in the settings table so restarts do not trigger extra runs.
func (s *Service) RunDueSnapshotVerification(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	enabled, expr := s.verificationPolicy()
	if !enabled {
		return
	}
	parser, err := cron.ParseStandard(expr)
	if err != nil {
		s.logger.Printf("verify: invalid cron expression %q: %v", expr, err)
		return
	}
	now := s.now().UTC()
	last := now.Add(-time.Minute)
	if raw, ok, err := s.store.GetSetting(model.SettingVerifyFilesLastRun); err == nil && ok {
		if parsed := model.ParseTime(raw); !parsed.IsZero() {
			last = parsed
		}
	}
	if parser.Next(last).After(now) {
		return
	}
	orgs, err := s.store.ListOrganizations()
	if err != nil {
		s.logger.Printf("verify: list organizations: %v", err)
		return
	}
	for _, org := range orgs {
		if ctx.Err() != nil {
			return
		}
		if _, err := s.VerifySnapshotFiles(ctx, org.ID); err != nil {
			s.logger.Printf("verify: organization %s: %v", org.ID, err)
		}
	}
	if err := s.store.SetSetting(model.SettingVerifyFilesLastRun, now.Format(model.TimeFormat)); err != nil {
		s.logger.Printf("verify: record last run: %v", err)
	}
}

// VerifySnapshotFiles checks that every completed snapshot file still exists
// on its volume and records the result. An empty orgID covers all
// organizations. Files on unreachable volumes keep their previous state and
// only get a verification timestamp.
func (s *Service) VerifySnapshotFiles(ctx context.Context, orgID string) (VerifyResult, error) {
	result := VerifyResult{}
	snaps, err := s.store.ListSnapshotsForVerification(orgID)
	if err != nil {
		return result, err
	}
	verifiedAt := s.now().UTC().Format(model.TimeFormat)
	volumes := map[string]*model.Volume{}
	for i := range snaps {
		snap := &snaps[i]
		result.Snapshots++
		wasExisting := snap.HasExistingFile()
		for j := range snap.Files {
			file := &snap.Files[j]
			if file.Status != "completed" || file.VolumeID == nil {
				continue
			}
			result.Files++
			vol, cached := volumes[*file.VolumeID]
			if !cached {
				loaded, findErr := s.store.FindVolume(*file.VolumeID)
				if findErr != nil {
					s.logger.Printf("verify: load volume %s: %v", *file.VolumeID, findErr)
					loaded = nil
				}
				volumes[*file.VolumeID] = loaded
				vol = loaded
			}
			if vol == nil {
				_ = s.store.MarkSnapshotFileVerified(file.ID, verifiedAt)
				file.FileVerifiedAt = &verifiedAt
				continue
			}
			exists, checkErr := engine.FileExists(ctx, VolumeConfig(vol), snap.Filename)
			if checkErr != nil {
				s.logger.Printf("verify: check %s on volume %s: %v", snap.Filename, vol.Name, checkErr)
				_ = s.store.MarkSnapshotFileVerified(file.ID, verifiedAt)
				file.FileVerifiedAt = &verifiedAt
				continue
			}
			if err := s.store.SetSnapshotFileVerification(file.ID, exists, verifiedAt); err != nil {
				return result, err
			}
			file.FileExists = exists
			file.FileVerifiedAt = &verifiedAt
			if !exists {
				result.MissingFiles++
			}
		}
		snap.FileMissing = len(snap.Files) > 0 && !snap.HasExistingFile()
		if wasExisting && !snap.HasExistingFile() {
			result.NewlyMissing++
			s.logger.Printf("verify: snapshot %s (%s) has no remaining copy on any volume", snap.ID, snap.Filename)
		}
	}
	s.logger.Printf("verify: %d snapshot(s) checked, %d file(s) verified, %d missing (%d newly missing)",
		result.Snapshots, result.Files, result.MissingFiles, result.NewlyMissing)
	return result, nil
}
