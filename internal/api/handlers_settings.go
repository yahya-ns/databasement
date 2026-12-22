package api

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/robfig/cron/v3"

	"databasement/internal/model"
)

// environmentRow is one read-only environment variable shown on the
// Configuration screen.
type environmentRow struct {
	Env         string `json:"env"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

func envRow(env, value, description string) environmentRow {
	if value == "" {
		value = "-"
	}
	return environmentRow{Env: env, Value: value, Description: description}
}

func (s *Server) applicationEnvironmentRows() []environmentRow {
	workers := s.deps.Workers
	if s.deps.Jobs != nil {
		workers = s.deps.Jobs.WorkerCount()
	}
	return []environmentRow{
		envRow("DATABASEMENT_DEBUG", strconv.FormatBool(s.deps.Debug), "Enable debug mode. Should be false in production."),
		envRow("DATABASEMENT_ADDR", s.deps.Addr, "HTTP listen address for the server."),
		envRow("DATABASEMENT_DATA_DIR", s.deps.DataDir, "Directory for the SQLite database, generated app key and job temp files."),
		envRow("DATABASEMENT_DB_PATH", s.deps.DBPath, "SQLite database file path."),
		envRow("DATABASEMENT_APP_URL", s.deps.AppURL, "Public base URL used in emailed password reset and verification links."),
		envRow("DATABASEMENT_WORKERS", strconv.Itoa(workers), "Number of embedded job worker goroutines."),
	}
}

func (s *Server) writeApplicationSettings(w http.ResponseWriter, p *principal) {
	settings, err := s.deps.Store.ApplicationSettings()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"environment": s.applicationEnvironmentRows(),
		"settings":    settings,
		"can":         map[string]bool{"manage": p.IsSuperAdmin},
	})
}

func (s *Server) handleGetApplicationSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	s.writeApplicationSettings(w, p)
}

func (s *Server) handleUpdateApplicationSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		AdminerEnabled *bool `json:"adminer_enabled"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if in.AdminerEnabled == nil {
		writeValidation(w, "The adminer_enabled field is required.")
		return
	}
	settings := model.ApplicationSettings{AdminerEnabled: *in.AdminerEnabled}
	if err := s.deps.Store.UpdateApplicationSettings(settings); err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeApplicationSettings(w, p)
}

// backupSettingsView is the API shape for backup settings. Hook scripts are
// only included for super admins because they run as shell on the host.
type backupSettingsView struct {
	JobTries          int     `json:"job_tries"`
	JobTimeout        int     `json:"job_timeout"`
	JobBackoff        int     `json:"job_backoff"`
	VerifyFiles       bool    `json:"verify_files"`
	VerifyFilesCron   string  `json:"verify_files_cron"`
	PostBackupScript  *string `json:"post_backup_script"`
	PostRestoreScript *string `json:"post_restore_script"`
}

func newBackupSettingsView(settings model.BackupSettings, includeScripts bool) backupSettingsView {
	view := backupSettingsView{
		JobTries:        settings.JobTries,
		JobTimeout:      settings.JobTimeout,
		JobBackoff:      settings.JobBackoff,
		VerifyFiles:     settings.VerifyFiles,
		VerifyFilesCron: settings.VerifyFilesCron,
	}
	if includeScripts {
		backup := settings.PostBackupScript
		restore := settings.PostRestoreScript
		view.PostBackupScript = &backup
		view.PostRestoreScript = &restore
	}
	return view
}

func (s *Server) writeBackupSettings(w http.ResponseWriter, p *principal, settings model.BackupSettings) {
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": newBackupSettingsView(settings, p.IsSuperAdmin),
		"can": map[string]bool{
			"manage":              p.Can(model.AbilityManageBackupSettings),
			"manage_post_scripts": p.IsSuperAdmin,
		},
	})
}

func (s *Server) handleGetBackupSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	settings, err := s.deps.Store.BackupSettings()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeBackupSettings(w, p, settings)
}

func (s *Server) handleUpdateBackupSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		JobTries          *int    `json:"job_tries"`
		JobTimeout        *int    `json:"job_timeout"`
		JobBackoff        *int    `json:"job_backoff"`
		VerifyFiles       *bool   `json:"verify_files"`
		VerifyFilesCron   *string `json:"verify_files_cron"`
		PostBackupScript  *string `json:"post_backup_script"`
		PostRestoreScript *string `json:"post_restore_script"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	switch {
	case in.JobTries == nil:
		writeValidation(w, "The job_tries field is required.")
		return
	case *in.JobTries < model.MinJobTries || *in.JobTries > model.MaxJobTries:
		writeValidation(w, "The job tries must be between "+strconv.Itoa(model.MinJobTries)+" and "+strconv.Itoa(model.MaxJobTries)+".")
		return
	case in.JobTimeout == nil:
		writeValidation(w, "The job_timeout field is required.")
		return
	case *in.JobTimeout < model.MinJobTimeoutSeconds || *in.JobTimeout > model.MaxJobTimeoutSeconds:
		writeValidation(w, "The job timeout must be between "+strconv.Itoa(model.MinJobTimeoutSeconds)+" and "+strconv.Itoa(model.MaxJobTimeoutSeconds)+".")
		return
	case in.JobBackoff == nil:
		writeValidation(w, "The job_backoff field is required.")
		return
	case *in.JobBackoff < model.MinJobBackoffSeconds || *in.JobBackoff > model.MaxJobBackoffSeconds:
		writeValidation(w, "The job backoff must be between "+strconv.Itoa(model.MinJobBackoffSeconds)+" and "+strconv.Itoa(model.MaxJobBackoffSeconds)+".")
		return
	case in.VerifyFiles == nil:
		writeValidation(w, "The verify_files field is required.")
		return
	}
	cronExpr := ""
	if in.VerifyFilesCron != nil {
		cronExpr = strings.TrimSpace(*in.VerifyFilesCron)
	}
	if cronExpr == "" {
		writeValidation(w, "The verify_files_cron field is required.")
		return
	}
	if len(cronExpr) > 100 {
		writeValidation(w, "The verify_files_cron may not be greater than 100 characters.")
		return
	}
	if _, err := cron.ParseStandard(cronExpr); err != nil {
		writeValidation(w, "The verify_files_cron is not a valid cron expression: "+err.Error())
		return
	}
	maxScript := strconv.Itoa(model.MaxPostScriptLength)
	if in.PostBackupScript != nil && utf8.RuneCountInString(*in.PostBackupScript) > model.MaxPostScriptLength {
		writeValidation(w, "The post_backup_script may not be greater than "+maxScript+" characters.")
		return
	}
	if in.PostRestoreScript != nil && utf8.RuneCountInString(*in.PostRestoreScript) > model.MaxPostScriptLength {
		writeValidation(w, "The post_restore_script may not be greater than "+maxScript+" characters.")
		return
	}
	existing, err := s.deps.Store.BackupSettings()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	postBackup := existing.PostBackupScript
	postRestore := existing.PostRestoreScript
	if p.IsSuperAdmin {
		postBackup = ""
		if in.PostBackupScript != nil {
			postBackup = *in.PostBackupScript
		}
		postRestore = ""
		if in.PostRestoreScript != nil {
			postRestore = *in.PostRestoreScript
		}
	}
	settings := model.BackupSettings{
		JobTries:          *in.JobTries,
		JobTimeout:        *in.JobTimeout,
		JobBackoff:        *in.JobBackoff,
		VerifyFiles:       *in.VerifyFiles,
		VerifyFilesCron:   cronExpr,
		PostBackupScript:  postBackup,
		PostRestoreScript: postRestore,
	}
	if err := s.deps.Store.UpdateBackupSettings(settings); err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeBackupSettings(w, p, settings)
}
