package engine

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultPostScriptTimeout bounds how long a post-backup or post-restore hook
// script may run before its process group is killed.
const DefaultPostScriptTimeout = 60 * time.Second

const maxPostScriptOutput = 64 * 1024

// postScriptBuffer retains a bounded slice of a script's combined output.
type postScriptBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	truncated bool
}

func (b *postScriptBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := maxPostScriptOutput - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *postScriptBuffer) lines() ([]string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw := strings.TrimRight(b.buf.String(), "\r\n")
	if raw == "" {
		return nil, b.truncated
	}
	out := make([]string, 0)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out, b.truncated
}

func (e *Engine) postScriptTimeout() time.Duration {
	if e.PostScriptTimeout > 0 {
		return e.PostScriptTimeout
	}
	return DefaultPostScriptTimeout
}

// runPostScript writes script to a temporary file in workDir and runs it with
// sh, passing env. Output is captured into the job log, bounded to keep large
// scripts from growing the log indefinitely. Failures, timeouts and
// cancellation are logged as warnings: the surrounding backup or restore has
// already succeeded and its status must not change.
func (e *Engine) runPostScript(ctx context.Context, script, name, workDir string, env []string, log Logger) {
	script = strings.TrimSpace(script)
	if script == "" {
		return
	}
	log = loggerOrNop(log)
	label := strings.ReplaceAll(name, "-", " ")
	title := ucfirst(label)

	scriptPath := filepath.Join(workDir, name+".sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		logf(log, "warning", "%s could not be written: %v", title, err)
		return
	}

	logf(log, "info", "Running %s", label)
	var output postScriptBuffer
	cmd := exec.Command("sh", scriptPath)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = &output
	cmd.Stderr = &output
	preparePostScriptCommand(cmd)
	if err := cmd.Start(); err != nil {
		logf(log, "warning", "%s could not be started: %v", title, err)
		return
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	timeout := e.postScriptTimeout()
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var waitErr error
	timedOut := false
	interrupted := false
	select {
	case waitErr = <-done:
	case <-timer.C:
		timedOut = true
		killPostScriptCommand(cmd)
		<-done
	case <-ctx.Done():
		interrupted = true
		killPostScriptCommand(cmd)
		<-done
	}

	logPostScriptOutput(log, &output, title)
	if timedOut {
		logf(log, "warning", "%s timed out after %s and was killed", title, timeout)
		return
	}
	if interrupted {
		logf(log, "warning", "%s was interrupted: %v", title, ctx.Err())
		return
	}
	if waitErr != nil {
		logf(log, "warning", "%s failed with a non-zero exit code", title)
		return
	}
	logf(log, "success", "%s completed successfully", title)
}

func logPostScriptOutput(log Logger, output *postScriptBuffer, title string) {
	lines, truncated := output.lines()
	for _, line := range lines {
		log.Log("info", line)
	}
	if truncated {
		logf(log, "warning", "%s output was truncated after %d bytes", title, maxPostScriptOutput)
	}
}

func ucfirst(value string) string {
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}
