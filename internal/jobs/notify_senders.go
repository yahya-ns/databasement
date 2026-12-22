package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"databasement/internal/mail"
	"databasement/internal/model"
)

const (
	discordAPIBase  = "https://discord.com/api/v10"
	telegramAPIBase = "https://api.telegram.org"
	pushoverAPIURL  = "https://api.pushover.net/1/messages.json"
	pushPlusAPIURL  = "https://www.pushplus.plus/send"
)

var notificationClient = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func defaultChannelSenders(s *Service) map[string]ChannelSender {
	return map[string]ChannelSender{
		string(model.NotificationTypeEmail):          emailSender{svc: s},
		string(model.NotificationTypeSlack):          slackSender{},
		string(model.NotificationTypeDiscord):        discordSender{baseURL: discordAPIBase},
		string(model.NotificationTypeDiscordWebhook): discordWebhookSender{},
		string(model.NotificationTypeTelegram):       telegramSender{baseURL: telegramAPIBase},
		string(model.NotificationTypePushover):       pushoverSender{endpoint: pushoverAPIURL},
		string(model.NotificationTypeGotify):         gotifySender{},
		string(model.NotificationTypePushPlus):       pushPlusSender{endpoint: pushPlusAPIURL},
		string(model.NotificationTypeWebhook):        webhookSender{},
	}
}

func cfgString(cfg map[string]any, key string) string {
	switch v := cfg[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v == math.Trunc(v) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

func cfgInt(cfg map[string]any, key string) int {
	n, _ := strconv.Atoi(cfgString(cfg, key))
	return n
}

func parseEmails(value string) []string {
	out := []string{}
	for _, part := range strings.Split(value, ",") {
		if email := strings.TrimSpace(part); email != "" {
			out = append(out, email)
		}
	}
	return out
}

// postEndpoint sends a request, refuses redirects and converts transport errors
// so URLs containing webhook tokens are never echoed back into errors/logs.
func postEndpoint(ctx context.Context, contentType, target string, body []byte, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("invalid endpoint URL")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := notificationClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			if urlErr.Timeout() {
				return 0, nil, errors.New("request timed out")
			}
			return 0, nil, fmt.Errorf("request failed: %v", urlErr.Err)
		}
		return 0, nil, errors.New("request failed")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, data, fmt.Errorf("endpoint returned redirect (%d)", resp.StatusCode)
	}
	if resp.StatusCode >= 300 {
		return resp.StatusCode, data, fmt.Errorf("endpoint returned %d", resp.StatusCode)
	}
	return resp.StatusCode, data, nil
}

func postJSON(ctx context.Context, target string, payload any, headers map[string]string) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	_, body, err := postEndpoint(ctx, "application/json", target, data, headers)
	return body, err
}

// ---- Slack ----

type slackSender struct{}

func (slackSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	webhookURL := cfgString(channel.Config, "webhook_url")
	if webhookURL == "" {
		return errors.New("slack channel has no webhook_url")
	}
	_, err := postJSON(ctx, webhookURL, buildSlackPayload(msg), nil)
	return err
}

func buildSlackPayload(msg NotificationMessage) map[string]any {
	emoji := ":rotating_light:"
	if msg.Type == "success" {
		emoji = ":white_check_mark:"
	}
	blocks := []map[string]any{
		{"type": "header", "text": map[string]any{"type": "plain_text", "text": msg.Title}},
		{"type": "context", "elements": []map[string]any{{"type": "mrkdwn", "text": msg.FooterText}}},
		{"type": "divider"},
	}
	section := map[string]any{
		"type": "section",
		"text": map[string]any{"type": "mrkdwn", "text": msg.Body},
	}
	if len(msg.Fields) > 0 {
		fields := make([]map[string]any, 0, len(msg.Fields))
		for _, f := range msg.Fields {
			fields = append(fields, map[string]any{"type": "mrkdwn", "text": "*" + f.Label + ":*\n" + f.Value})
		}
		section["fields"] = fields
	}
	blocks = append(blocks, section)
	if msg.ErrorMessage != "" {
		blocks = append(blocks, map[string]any{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": "*" + msg.ErrorLabel + ":*\n```" + msg.ErrorMessage + "```"},
		})
	}
	blocks = append(blocks,
		map[string]any{"type": "divider"},
		map[string]any{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": "<" + msg.ActionURL + "|" + msg.ActionText + ">"},
		},
	)
	return map[string]any{
		"username":   "Databasement",
		"icon_emoji": emoji,
		"text":       emoji + " " + msg.Title,
		"blocks":     blocks,
	}
}

// ---- Discord (bot + webhook share the same embed payload) ----

type discordSender struct{ baseURL string }

func (s discordSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	token := cfgString(channel.Config, "token")
	channelID := cfgString(channel.Config, "channel_id")
	if token == "" || channelID == "" {
		return errors.New("discord channel missing token or channel_id")
	}
	target := strings.TrimRight(s.baseURL, "/") + "/channels/" + url.PathEscape(channelID) + "/messages"
	_, err := postJSON(ctx, target, buildDiscordPayload(msg), map[string]string{"Authorization": "Bot " + token})
	return err
}

type discordWebhookSender struct{}

func (discordWebhookSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	target := cfgString(channel.Config, "url")
	if target == "" {
		return errors.New("discord webhook channel has no url")
	}
	_, err := postJSON(ctx, target, buildDiscordPayload(msg), nil)
	return err
}

func buildDiscordPayload(msg NotificationMessage) map[string]any {
	color := 15158332 // red
	if msg.Type == "success" {
		color = 3066993 // green
	}
	fields := make([]map[string]any, 0, len(msg.Fields)+2)
	for _, f := range msg.Fields {
		fields = append(fields, map[string]any{"name": f.Label, "value": f.Value, "inline": true})
	}
	if msg.ErrorMessage != "" {
		fields = append(fields, map[string]any{
			"name": msg.ErrorLabel, "value": "```" + msg.ErrorMessage + "```", "inline": false,
		})
	}
	fields = append(fields, map[string]any{
		"name": "Job Details", "value": fmt.Sprintf("[%s](%s)", msg.ActionText, msg.ActionURL), "inline": false,
	})
	embed := map[string]any{
		"title":  msg.Title,
		"color":  color,
		"fields": fields,
		"footer": map[string]any{"text": msg.FooterText},
	}
	return map[string]any{
		"content": msg.Body,
		"embeds":  []map[string]any{embed},
	}
}

// ---- Webhook ----

type webhookSender struct{}

func (webhookSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	target := cfgString(channel.Config, "url")
	if target == "" {
		return errors.New("webhook channel has no url")
	}
	headers := map[string]string{}
	if secret := cfgString(channel.Config, "secret"); secret != "" {
		headers["X-Webhook-Token"] = secret
	}
	_, err := postJSON(ctx, target, buildWebhookPayload(msg), headers)
	return err
}

func buildWebhookPayload(msg NotificationMessage) map[string]any {
	fields := map[string]string{}
	for _, f := range msg.Fields {
		fields[f.Label] = f.Value
	}
	timestamp := msg.Timestamp
	if timestamp == "" {
		timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	payload := map[string]any{
		"event":      msg.Event,
		"title":      msg.Title,
		"body":       msg.Body,
		"fields":     fields,
		"action_url": msg.ActionURL,
		"timestamp":  timestamp,
	}
	if msg.ErrorMessage != "" {
		payload["error"] = msg.ErrorMessage
	}
	return payload
}

// ---- Email ----

type emailSender struct{ svc *Service }

func (s emailSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	recipients := parseEmails(cfgString(channel.Config, "to"))
	if len(recipients) == 0 {
		return errors.New("email channel has no recipients")
	}
	subject := msg.Title
	if subject == "" {
		subject = "Databasement notification"
	}
	return mail.Send(ctx, s.svc.MailConfig, mail.Message{
		To:      recipients,
		Subject: subject,
		HTML:    buildEmailHTML(msg),
	})
}
