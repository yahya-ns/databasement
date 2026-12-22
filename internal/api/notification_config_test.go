package api_test

import (
	"net/http"
	"testing"
)

func TestNotificationChannelConfigValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	valid := []map[string]any{
		{"name": "Email", "type": "email", "config": map[string]any{"to": "ops@example.com, dba@example.com"}},
		{"name": "Slack", "type": "slack", "config": map[string]any{"webhook_url": "https://hooks.slack.com/services/T/B/X"}},
		{"name": "Discord", "type": "discord", "config": map[string]any{"token": "bot-token", "channel_id": "12345"}},
		{"name": "Discord Webhook", "type": "discord_webhook", "config": map[string]any{"url": "https://discord.com/api/webhooks/1/abc"}},
		{"name": "Telegram", "type": "telegram", "config": map[string]any{"bot_token": "123:abc", "chat_id": "-100123", "topic_id": 7}},
		{"name": "Pushover", "type": "pushover", "config": map[string]any{"token": "app-token", "user_key": "user-key"}},
		{"name": "Gotify", "type": "gotify", "config": map[string]any{"url": "https://gotify.example.com", "token": "app-token"}},
		{"name": "PushPlus", "type": "pushplus", "config": map[string]any{"token": "pp-token", "channel": "wechat", "topic": "group-1"}},
		{"name": "Webhook", "type": "webhook", "config": map[string]any{"url": "http://127.0.0.1:8080/hook", "secret": "hook-secret"}},
	}
	for _, payload := range valid {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/notification-channels", payload, xhr())
		requireStatus(t, st, http.StatusCreated, raw)
	}

	invalid := []map[string]any{
		{"name": "Email empty", "type": "email", "config": map[string]any{}},
		{"name": "Email bad", "type": "email", "config": map[string]any{"to": "not-an-email"}},
		{"name": "Slack missing", "type": "slack", "config": map[string]any{}},
		{"name": "Slack scheme", "type": "slack", "config": map[string]any{"webhook_url": "ftp://example.com/hook"}},
		{"name": "Slack metadata", "type": "slack", "config": map[string]any{"webhook_url": "http://169.254.169.254/latest/meta-data"}},
		{"name": "Discord missing channel", "type": "discord", "config": map[string]any{"token": "bot-token"}},
		{"name": "Discord webhook bad", "type": "discord_webhook", "config": map[string]any{"url": "not a url"}},
		{"name": "Telegram bad topic", "type": "telegram", "config": map[string]any{"bot_token": "123:abc", "chat_id": "1", "topic_id": "zero"}},
		{"name": "Pushover missing key", "type": "pushover", "config": map[string]any{"token": "app-token"}},
		{"name": "Gotify missing token", "type": "gotify", "config": map[string]any{"url": "https://gotify.example.com"}},
		{"name": "PushPlus bad channel", "type": "pushplus", "config": map[string]any{"token": "pp-token", "channel": "bad channel!"}},
		{"name": "Webhook missing url", "type": "webhook", "config": map[string]any{"secret": "s"}},
		{"name": "Webhook metadata", "type": "webhook", "config": map[string]any{"url": "http://[fd00:ec2::254]/hook"}},
	}
	for _, payload := range invalid {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/notification-channels", payload, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}
}
