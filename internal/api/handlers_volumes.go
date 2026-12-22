package api

import (
	"net/http"
	"strings"

	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/model"
)

type volumeInput struct {
	Name   string         `json:"name"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
}

func validateVolumeInput(orgID string, existing *model.Volume, in *volumeInput) (*model.Volume, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, &jobs.ValidationError{Message: "The name field is required."}
	}
	volType := strings.TrimSpace(in.Type)
	if existing != nil {
		if volType == "" {
			volType = existing.Type
		}
		if volType != existing.Type {
			return nil, &jobs.ValidationError{Message: "The volume type cannot be changed."}
		}
	}
	if volType == "" {
		volType = string(model.VolumeLocal)
	}
	if volType != string(model.VolumeLocal) {
		return nil, &jobs.ValidationError{Message: "Only local storage volumes are supported at the moment."}
	}
	cfg := map[string]any{}
	if existing != nil {
		for k, v := range existing.Config {
			cfg[k] = v
		}
	}
	for k, v := range in.Config {
		// Blank sensitive fields keep the stored secret on update.
		if existing != nil && v == "" && isSensitiveField(model.VolumeType(volType), k) {
			continue
		}
		cfg[k] = v
	}
	path, _ := cfg["path"].(string)
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, &jobs.ValidationError{Message: "The path field is required."}
	}
	cfg["path"] = path
	vol := &model.Volume{
		OrganizationID: orgID,
		Name:           name,
		Type:           volType,
		Config:         cfg,
	}
	if existing != nil {
		vol.ID = existing.ID
	}
	return vol, nil
}

func isSensitiveField(volType model.VolumeType, key string) bool {
	for _, f := range volType.SensitiveFields() {
		if f == key {
			return true
		}
	}
	return false
}

func (s *Server) handleListVolumes(w http.ResponseWriter, r *http.Request, p *principal) {
	volumes, err := s.deps.Store.ListVolumes(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	redactVolumes(volumes)
	if volumes == nil {
		volumes = []model.Volume{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"volumes": volumes})
}

func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	var in volumeInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	vol, err := validateVolumeInput(p.OrgID, nil, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.CreateVolume(vol); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.deps.Store.GetVolume(p.OrgID, vol.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	vols := []model.Volume{*created}
	redactVolumes(vols)
	writeJSON(w, http.StatusCreated, map[string]any{"volume": vols[0]})
}

func (s *Server) handleUpdateVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	existing, err := s.deps.Store.GetVolume(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in volumeInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	vol, err := validateVolumeInput(p.OrgID, existing, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateVolume(vol); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetVolume(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	vols := []model.Volume{*updated}
	redactVolumes(vols)
	writeJSON(w, http.StatusOK, map[string]any{"volume": vols[0]})
}

func (s *Server) handleDeleteVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.GetVolume(p.OrgID, id); err != nil {
		s.writeErr(w, err)
		return
	}
	hasSnapshots, err := s.deps.Store.VolumeHasSnapshots(id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if hasSnapshots {
		writeValidation(w, "This volume still stores snapshot files, so it cannot be deleted.")
		return
	}
	inUse, err := s.deps.Store.BackupUsesVolume(id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if inUse {
		writeValidation(w, "This volume is attached to one or more backup configurations.")
		return
	}
	if err := s.deps.Store.DeleteVolume(p.OrgID, id); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	vol, err := s.deps.Store.GetVolume(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := engine.TestVolume(r.Context(), jobs.VolumeConfig(vol)); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Volume is writable."})
}
