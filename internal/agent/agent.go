// Package agent implements the remote agent loop: authenticate with an agent
// token, claim jobs from the server, run them with the shared engine and
// report the outcome.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"databasement/internal/engine"
	"databasement/internal/model"
)

// APIError is a non-2xx response from the server.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("server returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("server returned HTTP %d: %s", e.StatusCode, e.Message)
}

// ClaimedJob is one job handed to the agent.
type ClaimedJob struct {
	ID           string           `json:"id"`
	Kind         string           `json:"kind"`
	LeaseSeconds int              `json:"lease_seconds"`
	WorkOrder    engine.WorkOrder `json:"work_order"`
}

// ClaimResponse wraps the claim result.
type ClaimResponse struct {
	Job *ClaimedJob `json:"job"`
}

// AckPayload is sent to acknowledge a successful job.
type AckPayload struct {
	Logs         []model.LogEntry           `json:"logs"`
	DurationMs   int64                      `json:"duration_ms"`
	BackupResult *engine.BackupResult       `json:"backup_result,omitempty"`
	Databases    []string                   `json:"databases,omitempty"`
	Files        []engine.CleanupFileResult `json:"files,omitempty"`
}

// FailPayload is sent when a job fails.
type FailPayload struct {
	ErrorMessage string                     `json:"error_message"`
	Logs         []model.LogEntry           `json:"logs"`
	DurationMs   int64                      `json:"duration_ms"`
	Files        []engine.CleanupFileResult `json:"files,omitempty"`
}

// Client talks to the Databasement server on behalf of one agent.
type Client struct {
	BaseURL           string
	Token             string
	Version           string
	Commit            string
	HTTP              *http.Client
	Log               *log.Logger
	Engine            *engine.Engine
	HeartbeatInterval time.Duration
	PollInterval      time.Duration

	// runJobHook overrides job execution in tests.
	runJobHook func(ctx context.Context, job *ClaimedJob, logger engine.Logger) (AckPayload, error)
}

// NewClient creates an agent client with sensible defaults.
func NewClient(baseURL, token, version, commit string, logger *log.Logger) *Client {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Client{
		BaseURL:           strings.TrimRight(baseURL, "/"),
		Token:             token,
		Version:           version,
		Commit:            commit,
		HTTP:              &http.Client{Timeout: 60 * time.Second},
		Log:               logger,
		Engine:            engine.New(),
		HeartbeatInterval: 30 * time.Second,
		PollInterval:      3 * time.Second,
	}
}

type errorBody struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Databasement-Version", c.Version)
	req.Header.Set("X-Databasement-Commit", c.Commit)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var eb errorBody
		_ = json.Unmarshal(raw, &eb)
		msg := eb.Message
		if msg == "" {
			msg = eb.Error
		}
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return &APIError{StatusCode: resp.StatusCode, Message: msg}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response from %s: %w", path, err)
		}
	}
	return nil
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) engine() *engine.Engine {
	if c.Engine != nil {
		return c.Engine
	}
	return engine.New()
}

// Heartbeat reports liveness and version to the server.
func (c *Client) Heartbeat(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/v1/agent/heartbeat", map[string]string{
		"version":     c.Version,
		"commit_hash": c.Commit,
	}, nil)
}

// RunnerJobTypes are the job types this agent can run, advertised to the
// server when claiming so it never hands over a type the agent cannot run.
func (c *Client) RunnerJobTypes() []string {
	return []string{model.JobKindBackup, model.JobKindDiscover, model.JobKindRestore, model.JobKindCleanup}
}

// Claim asks the server for the next pending job.
func (c *Client) Claim(ctx context.Context) (*ClaimedJob, error) {
	var resp ClaimResponse
	if err := c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{"job_types": c.RunnerJobTypes()}, &resp); err != nil {
		return nil, err
	}
	return resp.Job, nil
}

// ReportDiscoveredDatabases reports the database list of a discovery job.
func (c *Client) ReportDiscoveredDatabases(ctx context.Context, jobID string, databases []string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/discovered-databases", map[string]any{
		"databases": databases,
	}, nil)
}

// HeartbeatJob extends the lease of a running job.
func (c *Client) HeartbeatJob(ctx context.Context, jobID string) error {
	return c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/heartbeat", map[string]any{}, nil)
}

// Ack reports a successful job.
func (c *Client) Ack(ctx context.Context, jobID string, payload AckPayload) error {
	return c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/ack", payload, nil)
}

// Fail reports a failed job.
func (c *Client) Fail(ctx context.Context, jobID string, payload FailPayload) error {
	return c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/fail", payload, nil)
}

func (c *Client) heartbeatInterval() time.Duration {
	if c.HeartbeatInterval > 0 {
		return c.HeartbeatInterval
	}
	return 30 * time.Second
}

func (c *Client) pollInterval() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return 3 * time.Second
}

// Run heartbeats and polls for jobs until ctx is cancelled.
func (c *Client) Run(ctx context.Context) error {
	if c.BaseURL == "" {
		return errors.New("agent mode requires DATABASEMENT_URL")
	}
	if c.Token == "" {
		return errors.New("agent mode requires DATABASEMENT_AGENT_TOKEN")
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.heartbeatLoop(ctx)
	}()
	// Stop the heartbeat goroutine on every return path, including an
	// authentication failure when the caller's context stays live.
	defer func() {
		cancel()
		wg.Wait()
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		job, err := c.Claim(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
				return fmt.Errorf("agent authentication failed: %w", err)
			}
			c.Log.Printf("agent: claim failed: %v", err)
			if !sleep(ctx, c.pollInterval()) {
				return nil
			}
			continue
		}
		if job == nil {
			if !sleep(ctx, c.pollInterval()) {
				return nil
			}
			continue
		}
		c.RunJob(ctx, job)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Client) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(c.heartbeatInterval())
	defer ticker.Stop()
	for {
		if err := c.Heartbeat(ctx); err != nil && ctx.Err() == nil {
			c.Log.Printf("agent: heartbeat failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type logCollector struct {
	mu      sync.Mutex
	entries []model.LogEntry
}

func (l *logCollector) add(level, message string) {
	l.mu.Lock()
	l.entries = append(l.entries, model.LogEntry{
		Time:    time.Now().UTC().Format(model.TimeFormat),
		Level:   level,
		Message: message,
	})
	l.mu.Unlock()
}

func (l *logCollector) snapshot() []model.LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]model.LogEntry, len(l.entries))
	copy(out, l.entries)
	return out
}

// RunJob executes a claimed job and reports the outcome. A lease heartbeat
// runs in the background and cancels the job if the server no longer accepts
// heartbeats (for example after a cancellation).
func (c *Client) RunJob(parent context.Context, job *ClaimedJob) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	done := make(chan struct{})
	var hbWg sync.WaitGroup
	hbWg.Add(1)
	go func() {
		defer hbWg.Done()
		interval := c.heartbeatInterval()
		if job.LeaseSeconds > 0 && time.Duration(job.LeaseSeconds)*time.Second/3 < interval {
			interval = time.Duration(job.LeaseSeconds) * time.Second / 3
		}
		if interval < time.Second {
			interval = time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := c.HeartbeatJob(ctx, job.ID); err != nil {
					var apiErr *APIError
					if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusConflict) {
						c.Log.Printf("agent: job %s is no longer active: %v", job.ID, err)
						cancel()
						return
					}
					if ctx.Err() == nil {
						c.Log.Printf("agent: job heartbeat failed: %v", err)
					}
				}
			}
		}
	}()

	logs := &logCollector{}
	started := time.Now()
	ack := AckPayload{}
	var cleanupFiles []engine.CleanupFileResult
	var runErr error
	logger := engine.FuncLogger(logs.add)

	if c.runJobHook != nil {
		ack, runErr = c.runJobHook(ctx, job, logger)
	} else {
		switch job.Kind {
		case model.JobKindBackup:
			var res *engine.BackupResult
			res, runErr = c.engine().Backup(ctx, &job.WorkOrder, logger)
			if runErr == nil {
				ack.BackupResult = res
			}
		case model.JobKindRestore:
			runErr = c.engine().Restore(ctx, &job.WorkOrder, logger)
		case model.JobKindDiscover:
			var names []string
			names, runErr = c.engine().Discover(ctx, &job.WorkOrder, logger)
			if runErr == nil {
				if names == nil {
					names = []string{}
				}
				ack.Databases = names
				logs.add("info", fmt.Sprintf("Discovered %d database(s)", len(names)))
			}
		case model.JobKindCleanup:
			cleanupFiles, runErr = c.engine().Cleanup(ctx, &job.WorkOrder, logger)
		default:
			runErr = fmt.Errorf("unsupported job kind: %s", job.Kind)
		}
	}
	duration := time.Since(started).Milliseconds()
	close(done)
	hbWg.Wait()

	reportCtx, reportCancel := context.WithTimeout(parent, 60*time.Second)
	defer reportCancel()
	if runErr != nil {
		message := runErr.Error()
		if errors.Is(ctx.Err(), context.Canceled) {
			message = "Job cancelled or lease lost: " + message
		}
		logs.add("error", message)
		payload := FailPayload{ErrorMessage: message, Logs: logs.snapshot(), DurationMs: duration, Files: cleanupFiles}
		if err := c.Fail(reportCtx, job.ID, payload); err != nil {
			c.Log.Printf("agent: report failure for job %s: %v", job.ID, err)
		}
		return
	}
	if job.Kind == model.JobKindDiscover {
		err := c.ReportDiscoveredDatabases(reportCtx, job.ID, ack.Databases)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				ack.Logs = logs.snapshot()
				ack.DurationMs = duration
				err = c.Ack(reportCtx, job.ID, ack)
			}
		}
		if err != nil {
			c.Log.Printf("agent: report discovered databases for job %s: %v", job.ID, err)
		}
		return
	}
	ack.Files = cleanupFiles
	ack.Logs = logs.snapshot()
	ack.DurationMs = duration
	if err := c.Ack(reportCtx, job.ID, ack); err != nil {
		c.Log.Printf("agent: acknowledge job %s: %v", job.ID, err)
	}
}
