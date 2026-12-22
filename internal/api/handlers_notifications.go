package api

import (
	"errors"
	"net/http"
	"strings"

	"databasement/internal/jobs"
	"databasement/internal/model"
)

type notificationChannelInput struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Config  map[string]any `json:"config"`
	Enabled *bool          `json:"enabled"`
}

type notificationTypeView struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type notificationChannelView struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	TypeLabel      string         `json:"type_label"`
	Config         map[string]any `json:"config"`
	Enabled        bool           `json:"enabled"`
	StoredSecrets  []string       `json:"stored_secrets"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

func notificationTypes() []notificationTypeView {
	out := make([]notificationTypeView, 0, len(model.NotificationChannelTypes))
	for _, t := range model.NotificationChannelTypes {
		out = append(out, notificationTypeView{Value: string(t), Label: t.Label()})
	}
	return out
}

func notificationChannelViewFor(channel *model.NotificationChannel) notificationChannelView {
	channelType := model.NotificationChannelType(channel.Type)
	cfg := make(map[string]any, len(channel.Config))
	storedSecrets := []string{}
	for k, v := range channel.Config {
		cfg[k] = v
	}
	for _, field := range channelType.SensitiveFields() {
		if value, ok := channel.Config[field].(string); ok && value != "" {
			storedSecrets = append(storedSecrets, field)
			cfg[field] = ""
		}
	}
	return notificationChannelView{
		ID:             channel.ID,
		OrganizationID: channel.OrganizationID,
		Name:           channel.Name,
		Type:           channel.Type,
		TypeLabel:      channelType.Label(),
		Config:         cfg,
		Enabled:        channel.Enabled,
		StoredSecrets:  storedSecrets,
		CreatedAt:      channel.CreatedAt,
		UpdatedAt:      channel.UpdatedAt,
	}
}

func buildNotificationChannel(orgID string, existing *model.NotificationChannel, in *notificationChannelInput) (*model.NotificationChannel, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, &jobs.ValidationError{Message: "The name field is required."}
	}
	if len(name) > 255 {
		return nil, &jobs.ValidationError{Message: "The name may not be greater than 255 characters."}
	}
	channelType := strings.TrimSpace(in.Type)
	if existing != nil {
		if channelType == "" {
			channelType = existing.Type
		}
		if channelType != existing.Type {
			return nil, &jobs.ValidationError{Message: "The notification channel type cannot be changed."}
		}
	}
	if channelType == "" {
		return nil, &jobs.ValidationError{Message: "The type field is required."}
	}
	if !model.ValidNotificationChannelType(channelType) {
		return nil, &jobs.ValidationError{Message: "The selected notification channel type is invalid."}
	}
	cfg := map[string]any{}
	if existing != nil {
		for k, v := range existing.Config {
			cfg[k] = v
		}
	}
	for k, v := range in.Config {
		if existing != nil && v == "" && isNotificationSensitiveField(channelType, k) {
			continue
		}
		if v == nil || v == "" {
			delete(cfg, k)
			continue
		}
		cfg[k] = v
	}
	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	channel := &model.NotificationChannel{
		OrganizationID: orgID,
		Name:           name,
		Type:           channelType,
		Config:         cfg,
		Enabled:        enabled,
	}
	if existing != nil {
		channel.ID = existing.ID
		channel.CreatedAt = existing.CreatedAt
	}
	return channel, nil
}

func isNotificationSensitiveField(channelType, key string) bool {
	for _, f := range model.NotificationChannelType(channelType).SensitiveFields() {
		if f == key {
			return true
		}
	}
	return false
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request, p *principal) {
	channels, err := s.deps.Store.ListNotificationChannels(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	views := make([]notificationChannelView, 0, len(channels))
	for i := range channels {
		views = append(views, notificationChannelViewFor(&channels[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"channels": views,
		"types":    notificationTypes(),
		"can":      map[string]bool{"manage": p.Can(model.AbilityManageNotifications)},
	})
}

func (s *Server) handleCreateNotificationChannel(w http.ResponseWriter, r *http.Request, p *principal) {
	var in notificationChannelInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	channel, err := buildNotificationChannel(p.OrgID, nil, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.CreateNotificationChannel(channel); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.deps.Store.GetNotificationChannel(p.OrgID, channel.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"channel": notificationChannelViewFor(created)})
}

func (s *Server) handleUpdateNotificationChannel(w http.ResponseWriter, r *http.Request, p *principal) {
	existing, err := s.deps.Store.GetNotificationChannel(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in notificationChannelInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	channel, err := buildNotificationChannel(p.OrgID, existing, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateNotificationChannel(channel); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetNotificationChannel(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": notificationChannelViewFor(updated)})
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteNotificationChannel(p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request, p *principal) {
	channel, err := s.deps.Store.GetNotificationChannel(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Jobs.SendTestNotification(r.Context(), channel); err != nil {
		if errors.Is(err, jobs.ErrNotificationDisabled) {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "Notification channel is disabled."})
			return
		}
		s.deps.Logger.Printf("notification test failed channel_id=%s channel_type=%s: %v", channel.ID, channel.Type, err)
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "Failed to send test notification."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Test notification sent to: " + channel.Name})
}
