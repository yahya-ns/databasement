package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"

	"databasement/internal/model"
)

// ---- Telegram ----

type telegramSender struct{ baseURL string }

func (s telegramSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	token := cfgString(channel.Config, "bot_token")
	chatID := cfgString(channel.Config, "chat_id")
	if token == "" || chatID == "" {
		return errors.New("telegram channel missing bot_token or chat_id")
	}
	target := strings.TrimRight(s.baseURL, "/") + "/bot" + token + "/sendMessage"
	_, err := postJSON(ctx, target, buildTelegramPayload(msg, chatID, cfgInt(channel.Config, "topic_id")), nil)
	return err
}

func buildTelegramPayload(msg NotificationMessage, chatID string, topicID int) map[string]any {
	lines := []string{"<b>" + html.EscapeString(msg.Title) + "</b>", "", html.EscapeString(msg.Body), ""}
	for _, f := range msg.Fields {
		lines = append(lines, "<b>"+html.EscapeString(f.Label)+":</b> "+html.EscapeString(f.Value))
	}
	if msg.ErrorMessage != "" {
		lines = append(lines, "", "<b>"+html.EscapeString(msg.ErrorLabel)+":</b>", "<code>"+html.EscapeString(msg.ErrorMessage)+"</code>")
	}
	lines = append(lines, "", "<i>"+html.EscapeString(msg.FooterText)+"</i>")
	payload := map[string]any{
		"chat_id":    chatID,
		"text":       strings.Join(lines, "\n"),
		"parse_mode": "HTML",
	}
	if topicID > 0 {
		payload["message_thread_id"] = topicID
	}
	if msg.ActionURL != "" {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": [][]map[string]any{{
				{"text": msg.ActionText, "url": msg.ActionURL},
			}},
		}
	}
	return payload
}

// ---- Pushover ----

type pushoverSender struct{ endpoint string }

func (s pushoverSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	form := buildPushoverForm(msg, channel.Config)
	return urlPayload(ctx, s.endpoint, form, nil)
}

func buildPushoverForm(msg NotificationMessage, cfg map[string]any) url.Values {
	values := url.Values{}
	values.Set("token", cfgString(cfg, "token"))
	values.Set("user", cfgString(cfg, "user_key"))
	values.Set("title", msg.Title)
	values.Set("message", renderPlainBody(msg))
	if msg.ActionURL != "" {
		values.Set("url", msg.ActionURL)
		values.Set("url_title", msg.ActionText)
	}
	priority := "0"
	if msg.Type != "success" {
		priority = "1"
	}
	values.Set("priority", priority)
	return values
}

func renderPlainBody(msg NotificationMessage) string {
	lines := []string{msg.Body, ""}
	for _, f := range msg.Fields {
		lines = append(lines, f.Label+": "+f.Value)
	}
	if msg.ErrorMessage != "" {
		lines = append(lines, "", msg.ErrorLabel+": "+msg.ErrorMessage)
	}
	return strings.Join(lines, "\n")
}

// urlPayload posts application/x-www-form-urlencoded data.
func urlPayload(ctx context.Context, target string, values url.Values, headers map[string]string) error {
	_, _, err := postEndpoint(ctx, "application/x-www-form-urlencoded", target, []byte(values.Encode()), headers)
	return err
}

// ---- Gotify ----

type gotifySender struct{}

func (gotifySender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	base := cfgString(channel.Config, "url")
	token := cfgString(channel.Config, "token")
	if base == "" || token == "" {
		return errors.New("gotify channel missing url or token")
	}
	target := strings.TrimRight(base, "/") + "/message"
	_, err := postJSON(ctx, target, buildGotifyPayload(msg), map[string]string{"X-Gotify-Key": token})
	return err
}

func buildGotifyPayload(msg NotificationMessage) map[string]any {
	lines := []string{renderPlainBody(msg), "", msg.ActionText + ": " + msg.ActionURL}
	priority := 8
	if msg.Type == "success" {
		priority = 4
	}
	return map[string]any{
		"title":    msg.Title,
		"message":  strings.Join(lines, "\n"),
		"priority": priority,
	}
}

// ---- PushPlus ----

type pushPlusSender struct{ endpoint string }

func (s pushPlusSender) Send(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	token := cfgString(channel.Config, "token")
	if token == "" {
		return errors.New("pushplus channel missing token")
	}
	payload := buildPushPlusPayload(msg, channel.Config, token)
	body, err := postJSON(ctx, s.endpoint, payload, nil)
	if err != nil {
		return err
	}
	var resp struct {
		Code *int   `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return errors.New("pushplus returned an invalid response")
	}
	if resp.Code == nil || *resp.Code != 200 {
		code := "none"
		if resp.Code != nil {
			code = fmt.Sprintf("%d", *resp.Code)
		}
		detail := strings.TrimSpace(resp.Msg)
		if detail == "" {
			detail = strings.TrimSpace(string(body))
			if len(detail) > 200 {
				detail = detail[:200]
			}
		}
		return fmt.Errorf("pushplus rejected the message (code %s): %s", code, detail)
	}
	return nil
}

func buildPushPlusPayload(msg NotificationMessage, cfg map[string]any, token string) map[string]any {
	lines := []string{html.EscapeString(msg.Body), ""}
	for _, f := range msg.Fields {
		lines = append(lines, "<b>"+html.EscapeString(f.Label)+":</b> "+html.EscapeString(f.Value))
	}
	if msg.ErrorMessage != "" {
		escaped := strings.ReplaceAll(html.EscapeString(msg.ErrorMessage), "\n", "<br>")
		lines = append(lines, "", "<b>"+html.EscapeString(msg.ErrorLabel)+":</b> "+escaped)
	}
	lines = append(lines, "", `<a href="`+html.EscapeString(msg.ActionURL)+`">`+html.EscapeString(msg.ActionText)+`</a>`)
	payload := map[string]any{
		"token":    token,
		"title":    msg.Title,
		"content":  strings.Join(lines, "<br>"),
		"template": "html",
	}
	if v := cfgString(cfg, "channel"); v != "" {
		payload["channel"] = v
	}
	if v := cfgString(cfg, "topic"); v != "" {
		payload["topic"] = v
	}
	return payload
}

// ---- Email HTML ----

func buildEmailHTML(msg NotificationMessage) string {
	var b strings.Builder
	esc := html.EscapeString
	b.WriteString(`<h1>` + esc(msg.Title) + `</h1>`)
	b.WriteString(`<p>` + esc(msg.Body) + `</p>`)
	b.WriteString(`<div style="border:1px solid #ddd;padding:12px;margin:12px 0">`)
	for _, f := range msg.Fields {
		b.WriteString(`<p><strong>` + esc(f.Label) + `:</strong> ` + esc(f.Value) + `</p>`)
	}
	b.WriteString(`<p><strong>Time:</strong> ` + esc(msg.FooterText) + `</p></div>`)
	if msg.ErrorMessage != "" {
		b.WriteString(`<h2>` + esc(msg.ErrorLabel) + `</h2>`)
		b.WriteString(`<p style="white-space:pre-wrap">` + esc(msg.ErrorMessage) + `</p>`)
	}
	if msg.ActionURL != "" {
		b.WriteString(`<p><a href="` + esc(msg.ActionURL) + `">` + esc(msg.ActionText) + `</a></p>`)
	}
	b.WriteString(`<hr><p>This is an automated notification from Databasement.</p>`)
	if msg.Type != "success" {
		b.WriteString(`<p>Please investigate the issue and take appropriate action.</p>`)
	}
	return b.String()
}
