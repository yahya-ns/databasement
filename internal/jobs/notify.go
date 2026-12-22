package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"databasement/internal/model"
)

// NotificationField is one labeled detail line in a notification message.
type NotificationField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// NotificationMessage is the channel-independent message produced for a job
// event or a channel test. Channel senders format it for their provider.
type NotificationMessage struct {
	Event        string              `json:"event"`
	Type         string              `json:"type"`
	Title        string              `json:"title"`
	Body         string              `json:"body"`
	ActionText   string              `json:"action_text"`
	ActionURL    string              `json:"action_url"`
	FooterText   string              `json:"footer_text"`
	Fields       []NotificationField `json:"fields"`
	ErrorLabel   string              `json:"error_label,omitempty"`
	ErrorMessage string              `json:"error_message,omitempty"`
	Timestamp    string              `json:"timestamp"`
}

// ChannelSender delivers a notification message through one channel type.
// Implementations receive the decrypted channel config and must not leak
// secrets in returned errors.
type ChannelSender interface {
	Send(ctx context.Context, channel *model.NotificationChannel, message NotificationMessage) error
}

var (
	errNoSender = errors.New("no sender registered for channel type")
	// ErrNotificationDisabled is returned when testing a disabled channel.
	ErrNotificationDisabled = errors.New("notification channel is disabled")
)

// SendTestNotification sends a sample failed-backup message through one
// channel. Errors are returned to the caller; background notifications
// swallow and log them.
func (s *Service) SendTestNotification(ctx context.Context, channel *model.NotificationChannel) error {
	if !channel.Enabled {
		return ErrNotificationDisabled
	}
	now := time.Now().UTC()
	msg := NotificationMessage{
		Event:      "BackupFailedNotification",
		Type:       "failure",
		Title:      "Backup Failed: [TEST] Production Database",
		Body:       "A backup job has failed and requires your attention.",
		ActionText: "View Job Details",
		ActionURL:  "/jobs",
		FooterText: now.Format(time.RFC3339),
		Fields: []NotificationField{
			{Label: "Server", Value: "[TEST] Production Database"},
			{Label: "Database", Value: "app_production"},
		},
		ErrorLabel:   "Error Details",
		ErrorMessage: "SQLSTATE[HY000] [2002] Connection refused (This is a test notification)",
		Timestamp:    now.Format(time.RFC3339),
	}
	return s.dispatchToChannel(ctx, channel, msg)
}

func (s *Service) dispatchToChannel(ctx context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	sender := s.ChannelSenders[channel.Type]
	if sender == nil {
		return fmt.Errorf("%w: %s", errNoSender, channel.Type)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return sender.Send(ctx, channel, msg)
}

// notifyJobEvent sends a notification for a completed or failed backup/restore
// job. Notification failures are logged and never fail the job.
func (s *Service) notifyJobEvent(job *model.Job, event string, cause error, snapshot *model.Snapshot) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Printf("notification: panic while dispatching job %s: %v", job.ID, r)
		}
	}()
	if job == nil || (job.Kind != model.JobKindBackup && job.Kind != model.JobKindRestore) {
		return
	}
	if job.DatabaseServerID == nil || *job.DatabaseServerID == "" {
		return
	}
	server, err := s.store.FindServer(*job.DatabaseServerID)
	if err != nil {
		s.logger.Printf("notification: load server for job %s: %v", job.ID, err)
		return
	}
	trigger := model.NotificationTrigger(server.NotificationTrigger)
	if !trigger.ShouldNotifyOn(event) {
		return
	}
	channels, err := s.resolveNotificationChannels(server)
	if err != nil {
		s.logger.Printf("notification: resolve channels for server %s: %v", server.ID, err)
		return
	}
	if len(channels) == 0 {
		return
	}
	msg := s.buildJobNotification(job, event, cause, snapshot, server)
	ctx := context.Background()
	for i := range channels {
		channel := &channels[i]
		if !channel.Enabled {
			continue
		}
		if err := s.dispatchToChannel(ctx, channel, msg); err != nil {
			s.logger.Printf("notification: send failed channel_id=%s channel_type=%s job=%s: %v",
				channel.ID, channel.Type, job.ID, err)
		}
	}
}

func (s *Service) resolveNotificationChannels(server *model.DatabaseServer) ([]model.NotificationChannel, error) {
	if model.NotificationChannelSelection(server.NotificationChannelSelection) == model.NotificationChannelSelectionSelected {
		return s.store.ListServerNotificationChannels(server.ID)
	}
	return s.store.ListNotificationChannels(server.OrganizationID)
}

func (s *Service) buildJobNotification(job *model.Job, event string, cause error, snapshot *model.Snapshot, server *model.DatabaseServer) NotificationMessage {
	now := time.Now().UTC().Format(time.RFC3339)
	msg := NotificationMessage{
		Type:       event,
		ActionText: "View Job Details",
		FooterText: now,
		Timestamp:  now,
	}
	fail := event == "failure"
	if fail {
		msg.ErrorLabel = "Error Details"
		if cause != nil {
			msg.ErrorMessage = cause.Error()
		}
	}
	serverName := server.Name
	database := job.DatabaseName
	switch job.Kind {
	case model.JobKindBackup:
		if fail {
			msg.Event = "BackupFailedNotification"
			msg.Title = "Backup Failed: " + serverName
			msg.Body = "A backup job has failed and requires your attention."
		} else {
			msg.Event = "BackupSuccessNotification"
			msg.Title = "Backup Succeeded: " + serverName
			msg.Body = "A backup job completed successfully."
		}
		if snapshot != nil {
			if snapshot.DatabaseName != "" {
				database = snapshot.DatabaseName
			}
			msg.ActionURL = "/snapshots?job=" + url.QueryEscape(job.ID)
		} else {
			msg.ActionURL = "/jobs"
		}
		msg.Fields = []NotificationField{
			{Label: "Server", Value: serverName},
			{Label: "Database", Value: database},
		}
	case model.JobKindRestore:
		if fail {
			msg.Event = "RestoreFailedNotification"
			msg.Title = "Restore Failed: " + serverName
			msg.Body = "A restore job has failed and requires your attention."
		} else {
			msg.Event = "RestoreSuccessNotification"
			msg.Title = "Restore Succeeded: " + serverName
			msg.Body = "A restore job completed successfully."
		}
		msg.ActionURL = "/jobs?job=" + url.QueryEscape(job.ID)
		sourceFilename := "Unknown"
		if snapshot == nil {
			var payload model.JobPayload
			if job.Payload != "" && json.Unmarshal([]byte(job.Payload), &payload) == nil && payload.SnapshotID != "" {
				if snap, err := s.store.FindSnapshot(payload.SnapshotID); err == nil {
					snapshot = snap
				}
			}
		}
		if snapshot != nil && snapshot.Filename != "" {
			sourceFilename = snapshot.Filename
		}
		msg.Fields = []NotificationField{
			{Label: "Target Server", Value: serverName},
			{Label: "Target Database", Value: database},
			{Label: "Source Snapshot", Value: sourceFilename},
		}
	}
	return msg
}
