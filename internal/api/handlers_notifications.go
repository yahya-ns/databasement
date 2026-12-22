package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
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
	if err := validateNotificationConfig(channelType, channel.Config); err != nil {
		return nil, err
	}
	return channel, nil
}

func notificationConfigString(cfg map[string]any, field string) string {
	switch v := cfg[field].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
	case int:
		return strconv.Itoa(v)
	}
	return ""
}

func requireNotificationField(cfg map[string]any, field string, max int) (string, error) {
	value := notificationConfigString(cfg, field)
	if value == "" {
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The config.%s field is required.", field)}
	}
	if len(value) > max {
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The config.%s may not be greater than %d characters.", field, max)}
	}
	return value, nil
}

func optionalNotificationField(cfg map[string]any, field string, max int) (string, error) {
	value := notificationConfigString(cfg, field)
	if len(value) > max {
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The config.%s may not be greater than %d characters.", field, max)}
	}
	return value, nil
}

func validateNotificationURL(field, value string) error {
	if value == "" {
		return &jobs.ValidationError{Message: fmt.Sprintf("The config.%s field is required.", field)}
	}
	if len(value) > 500 {
		return &jobs.ValidationError{Message: fmt.Sprintf("The config.%s may not be greater than 500 characters.", field)}
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Contains(u.Host, "%") {
		return &jobs.ValidationError{Message: fmt.Sprintf("The config.%s must be a valid URL including a scheme and host.", field)}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return &jobs.ValidationError{Message: fmt.Sprintf("The config.%s must use the http or https scheme.", field)}
	}
	host := strings.Trim(u.Hostname(), "[]")
	addresses := []net.IP{}
	if ip := net.ParseIP(host); ip != nil {
		addresses = append(addresses, ip)
	} else if resolved, err := net.LookupIP(host); err == nil {
		addresses = append(addresses, resolved...)
	}
	for _, ip := range addresses {
		if isNotificationMetadataAddress(ip) {
			return &jobs.ValidationError{Message: fmt.Sprintf("The config.%s must not resolve to a link-local or instance metadata address.", field)}
		}
	}
	return nil
}

func isNotificationMetadataAddress(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		return v4.IsLinkLocalUnicast() || v4.Equal(net.IPv4(100, 100, 100, 200))
	}
	return ip.IsLinkLocalUnicast() || ip.Equal(net.ParseIP("fd00:ec2::254"))
}

func validateNotificationConfig(channelType string, cfg map[string]any) error {
	var err error
	var value string
	switch model.NotificationChannelType(channelType) {
	case model.NotificationTypeEmail:
		value, err = requireNotificationField(cfg, "to", 1000)
		if err != nil {
			return err
		}
		emails := []string{}
		for _, part := range strings.Split(value, ",") {
			if email := strings.TrimSpace(part); email != "" {
				emails = append(emails, email)
			}
		}
		if len(emails) == 0 {
			return &jobs.ValidationError{Message: "At least one email address is required."}
		}
		for _, email := range emails {
			if _, parseErr := mail.ParseAddress(email); parseErr != nil {
				return &jobs.ValidationError{Message: fmt.Sprintf("%s is not a valid email address.", email)}
			}
		}
	case model.NotificationTypeSlack:
		if value, err = requireNotificationField(cfg, "webhook_url", 500); err != nil {
			return err
		}
		return validateNotificationURL("webhook_url", value)
	case model.NotificationTypeDiscord:
		if _, err = requireNotificationField(cfg, "token", 500); err != nil {
			return err
		}
		if _, err = requireNotificationField(cfg, "channel_id", 100); err != nil {
			return err
		}
	case model.NotificationTypeDiscordWebhook:
		if value, err = requireNotificationField(cfg, "url", 500); err != nil {
			return err
		}
		return validateNotificationURL("url", value)
	case model.NotificationTypeTelegram:
		if _, err = requireNotificationField(cfg, "bot_token", 500); err != nil {
			return err
		}
		if _, err = requireNotificationField(cfg, "chat_id", 100); err != nil {
			return err
		}
		if raw := notificationConfigString(cfg, "topic_id"); raw != "" {
			if n, convErr := strconv.Atoi(raw); convErr != nil || n < 1 {
				return &jobs.ValidationError{Message: "The config.topic_id must be an integer greater than or equal to 1."}
			}
		}
	case model.NotificationTypePushover:
		if _, err = requireNotificationField(cfg, "token", 500); err != nil {
			return err
		}
		if _, err = requireNotificationField(cfg, "user_key", 500); err != nil {
			return err
		}
	case model.NotificationTypeGotify:
		if value, err = requireNotificationField(cfg, "url", 500); err != nil {
			return err
		}
		if _, err = requireNotificationField(cfg, "token", 500); err != nil {
			return err
		}
		return validateNotificationURL("url", value)
	case model.NotificationTypePushPlus:
		if _, err = requireNotificationField(cfg, "token", 500); err != nil {
			return err
		}
		if value, err = optionalNotificationField(cfg, "channel", 50); err != nil {
			return err
		}
		if value != "" {
			for _, r := range value {
				if !(r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
					return &jobs.ValidationError{Message: "The config.channel may only contain letters, numbers, dashes and underscores."}
				}
			}
		}
		if _, err = optionalNotificationField(cfg, "topic", 100); err != nil {
			return err
		}
	case model.NotificationTypeWebhook:
		if value, err = requireNotificationField(cfg, "url", 500); err != nil {
			return err
		}
		if _, err = optionalNotificationField(cfg, "secret", 500); err != nil {
			return err
		}
		return validateNotificationURL("url", value)
	}
	return nil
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
