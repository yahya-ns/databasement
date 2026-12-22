package jobs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"databasement/internal/model"
)

func sampleFailureMessage() NotificationMessage {
	return NotificationMessage{
		Event:        "BackupFailedNotification",
		Type:         "failure",
		Title:        "Backup Failed: SQLite",
		Body:         "A backup job has failed & needs attention.",
		ActionText:   "View Job Details",
		ActionURL:    "/jobs?job=1",
		FooterText:   "2026-01-02T03:04:05Z",
		Fields:       []NotificationField{{Label: "Server", Value: "SQLite"}, {Label: "Database", Value: "app"}},
		ErrorLabel:   "Error Details",
		ErrorMessage: "boom <script>",
		Timestamp:    "2026-01-02T03:04:05Z",
	}
}

func TestDefaultChannelSendersCoverAllTypes(t *testing.T) {
	svc := New(nil, nil, nil, 1)
	for _, typ := range model.NotificationChannelTypes {
		if svc.ChannelSenders[string(typ)] == nil {
			t.Fatalf("missing sender for %s", typ)
		}
	}
	if len(svc.ChannelSenders) != len(model.NotificationChannelTypes) {
		t.Fatalf("senders = %d, want %d", len(svc.ChannelSenders), len(model.NotificationChannelTypes))
	}
}

func readJSONMap(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, _ := io.ReadAll(r.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode request body %q: %v", string(raw), err)
	}
	return out
}

func TestWebhookSenderPayloadAndSecretHeader(t *testing.T) {
	var got map[string]any
	var token, contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("X-Webhook-Token")
		contentType = r.Header.Get("Content-Type")
		got = readJSONMap(t, r)
	}))
	defer srv.Close()

	msg := sampleFailureMessage()
	channel := &model.NotificationChannel{Type: "webhook", Config: map[string]any{"url": srv.URL + "/hook", "secret": "shh"}}
	if err := (webhookSender{}).Send(context.Background(), channel, msg); err != nil {
		t.Fatalf("send webhook: %v", err)
	}
	if token != "shh" || !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("token=%q contentType=%q", token, contentType)
	}
	if got["event"] != "BackupFailedNotification" || got["title"] != msg.Title || got["action_url"] != msg.ActionURL {
		t.Fatalf("unexpected webhook payload: %v", got)
	}
	fields, _ := got["fields"].(map[string]any)
	if fields["Server"] != "SQLite" || fields["Database"] != "app" || got["error"] != msg.ErrorMessage {
		t.Fatalf("unexpected webhook fields/error: %v", got)
	}
}

func TestWebhookSenderRefusesRedirectAndHidesURLSecrets(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.test/elsewhere", http.StatusFound)
	}))
	defer redirect.Close()
	channel := &model.NotificationChannel{Type: "webhook", Config: map[string]any{"url": redirect.URL + "/secret-path-token"}}
	err := (webhookSender{}).Send(context.Background(), channel, sampleFailureMessage())
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected redirect error, got %v", err)
	}

	bad := &model.NotificationChannel{Type: "slack", Config: map[string]any{"webhook_url": "http://127.0.0.1:1/secret-path-token"}}
	err = (slackSender{}).Send(context.Background(), bad, sampleFailureMessage())
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), "secret-path-token") {
		t.Fatalf("error leaked webhook URL secret: %v", err)
	}
}

func TestSlackSenderPayload(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = readJSONMap(t, r)
	}))
	defer srv.Close()
	channel := &model.NotificationChannel{Type: "slack", Config: map[string]any{"webhook_url": srv.URL}}
	if err := (slackSender{}).Send(context.Background(), channel, sampleFailureMessage()); err != nil {
		t.Fatalf("send slack: %v", err)
	}
	if got["username"] != "Databasement" || got["text"] != ":rotating_light: Backup Failed: SQLite" {
		t.Fatalf("unexpected slack payload: %v", got)
	}
	raw, _ := json.Marshal(got["blocks"])
	if !strings.Contains(string(raw), "Backup Failed: SQLite") || !strings.Contains(string(raw), "Error Details") || !strings.Contains(string(raw), "/jobs?job=1") {
		t.Fatalf("slack blocks missing content: %s", raw)
	}
}

func TestDiscordSendersPayload(t *testing.T) {
	var got map[string]any
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		got = readJSONMap(t, r)
	}))
	defer srv.Close()
	channel := &model.NotificationChannel{Type: "discord", Config: map[string]any{"token": "bot-token", "channel_id": "12345"}}
	if err := (discordSender{baseURL: srv.URL}).Send(context.Background(), channel, sampleFailureMessage()); err != nil {
		t.Fatalf("send discord: %v", err)
	}
	if path != "/channels/12345/messages" || auth != "Bot bot-token" {
		t.Fatalf("path=%q auth=%q", path, auth)
	}
	if got["content"] != "A backup job has failed & needs attention." {
		t.Fatalf("unexpected discord content: %v", got)
	}
	embeds, _ := got["embeds"].([]any)
	if len(embeds) != 1 {
		t.Fatalf("discord embeds = %v", got["embeds"])
	}
	embed := embeds[0].(map[string]any)
	if embed["title"] != "Backup Failed: SQLite" || embed["color"] != float64(15158332) {
		t.Fatalf("unexpected discord embed: %v", embed)
	}
	raw, _ := json.Marshal(embed["fields"])
	if !strings.Contains(string(raw), "Error Details") || !strings.Contains(string(raw), "Job Details") {
		t.Fatalf("discord embed fields missing details: %s", raw)
	}
	success := buildDiscordPayload(NotificationMessage{Type: "success", Title: "ok"})
	if success["embeds"].([]map[string]any)[0]["color"] != 3066993 {
		t.Fatalf("success color mismatch: %v", success)
	}
}

func TestTelegramSenderPayload(t *testing.T) {
	var got map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		got = readJSONMap(t, r)
	}))
	defer srv.Close()
	channel := &model.NotificationChannel{Type: "telegram", Config: map[string]any{"bot_token": "t0k", "chat_id": "-100", "topic_id": "7"}}
	if err := (telegramSender{baseURL: srv.URL}).Send(context.Background(), channel, sampleFailureMessage()); err != nil {
		t.Fatalf("send telegram: %v", err)
	}
	if path != "/bott0k/sendMessage" {
		t.Fatalf("telegram path = %q", path)
	}
	text, _ := got["text"].(string)
	if got["parse_mode"] != "HTML" || got["chat_id"] != "-100" || got["message_thread_id"] != float64(7) {
		t.Fatalf("unexpected telegram payload: %v", got)
	}
	if !strings.Contains(text, "&lt;script&gt;") || strings.Contains(text, "<script>") {
		t.Fatalf("telegram HTML not escaped: %s", text)
	}
	if _, ok := got["reply_markup"]; !ok {
		t.Fatalf("telegram reply_markup missing: %v", got)
	}
}

func TestPushoverGotifyPushPlusPayloads(t *testing.T) {
	var form url.Values
	var gotify map[string]any
	var gotifyKey, gotifyPath string
	var pushPlus map[string]any
	pushPlusCode := 200

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pushover":
			_ = r.ParseForm()
			form = r.PostForm
		case "/gotify/message":
			gotifyPath = r.URL.Path
			gotifyKey = r.Header.Get("X-Gotify-Key")
			gotify = readJSONMap(t, r)
		case "/pushplus":
			pushPlus = readJSONMap(t, r)
			if pushPlusCode == 200 {
				_, _ = w.Write([]byte(`{"code":200,"msg":"ok"}`))
			} else {
				_, _ = w.Write([]byte(`{"code":903,"msg":"bad token"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	msg := sampleFailureMessage()
	po := pushoverSender{endpoint: srv.URL + "/pushover"}
	if err := po.Send(context.Background(), &model.NotificationChannel{Config: map[string]any{"token": "app-token", "user_key": "user-key"}}, msg); err != nil {
		t.Fatalf("send pushover: %v", err)
	}
	if form.Get("token") != "app-token" || form.Get("user") != "user-key" || form.Get("priority") != "1" || form.Get("url") != msg.ActionURL {
		t.Fatalf("unexpected pushover form: %v", form)
	}
	if !strings.Contains(form.Get("message"), "Error Details: boom <script>") {
		t.Fatalf("pushover message missing error: %q", form.Get("message"))
	}
	successForm := buildPushoverForm(NotificationMessage{Type: "success", Title: "ok"}, map[string]any{"token": "t", "user_key": "u"})
	if successForm.Get("priority") != "0" {
		t.Fatalf("success pushover priority = %q", successForm.Get("priority"))
	}

	g := gotifySender{}
	if err := g.Send(context.Background(), &model.NotificationChannel{Config: map[string]any{"url": srv.URL + "/gotify/", "token": "gotify-token"}}, msg); err != nil {
		t.Fatalf("send gotify: %v", err)
	}
	if gotifyPath != "/gotify/message" || gotifyKey != "gotify-token" || gotify["priority"] != float64(8) || gotify["title"] != msg.Title {
		t.Fatalf("unexpected gotify payload path=%q key=%q body=%v", gotifyPath, gotifyKey, gotify)
	}
	if !strings.Contains(gotify["message"].(string), "View Job Details: /jobs?job=1") {
		t.Fatalf("gotify message missing action: %v", gotify["message"])
	}
	if buildGotifyPayload(NotificationMessage{Type: "success"})["priority"] != 4 {
		t.Fatal("success gotify priority should be 4")
	}

	p := pushPlusSender{endpoint: srv.URL + "/pushplus"}
	channel := &model.NotificationChannel{Config: map[string]any{"token": "pp-token", "channel": "wechat", "topic": "grp"}}
	if err := p.Send(context.Background(), channel, msg); err != nil {
		t.Fatalf("send pushplus: %v", err)
	}
	if pushPlus["token"] != "pp-token" || pushPlus["channel"] != "wechat" || pushPlus["topic"] != "grp" || pushPlus["template"] != "html" || pushPlus["title"] != msg.Title {
		t.Fatalf("unexpected pushplus payload: %v", pushPlus)
	}
	content, _ := pushPlus["content"].(string)
	if !strings.Contains(content, "&lt;script&gt;") || !strings.Contains(content, `href="/jobs?job=1"`) {
		t.Fatalf("unexpected pushplus content: %s", content)
	}
	pushPlusCode = 903
	err := p.Send(context.Background(), channel, msg)
	if err == nil || !strings.Contains(err.Error(), "903") || strings.Contains(err.Error(), "pp-token") {
		t.Fatalf("unexpected pushplus rejection error: %v", err)
	}
}

func TestBuildEmailHTML(t *testing.T) {
	htmlBody := buildEmailHTML(sampleFailureMessage())
	if !strings.Contains(htmlBody, "&lt;script&gt;") || strings.Contains(htmlBody, "<script>") {
		t.Fatalf("email HTML not escaped: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, `<a href="/jobs?job=1">View Job Details</a>`) || !strings.Contains(htmlBody, "Error Details") {
		t.Fatalf("email HTML missing action/error: %s", htmlBody)
	}
}
