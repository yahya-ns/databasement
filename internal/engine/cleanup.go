package engine

import (
	"context"
	"fmt"
	"strings"
)

// Cleanup removes each copy listed in the work order from its volume and
// reports the outcome per copy. A missing file counts as removed.
func (e *Engine) Cleanup(ctx context.Context, wo *WorkOrder, log Logger) ([]CleanupFileResult, error) {
	log = loggerOrNop(log)
	if wo.Cleanup == nil {
		return nil, fmt.Errorf("cleanup work order is empty")
	}
	results := make([]CleanupFileResult, 0, len(wo.Cleanup.Files))
	var failures []string
	for _, file := range wo.Cleanup.Files {
		if ctx.Err() != nil {
			results = append(results, CleanupFileResult{ID: file.ID, Error: ctx.Err().Error()})
			failures = append(failures, fmt.Sprintf("%s: %v", file.Volume.Name, ctx.Err()))
			continue
		}
		if err := DeleteFile(ctx, file.Volume, wo.Cleanup.Filename); err != nil {
			results = append(results, CleanupFileResult{ID: file.ID, Error: err.Error()})
			failures = append(failures, fmt.Sprintf("%s: %v", file.Volume.Name, err))
			logf(log, "error", "Could not delete %s from %s: %v", wo.Cleanup.Filename, file.Volume.Name, err)
			continue
		}
		results = append(results, CleanupFileResult{ID: file.ID})
	}
	if len(failures) > 0 {
		return results, fmt.Errorf("could not delete the file from every volume (%s)", strings.Join(failures, "; "))
	}
	logf(log, "success", "Cleanup completed: %s", wo.Cleanup.Filename)
	return results, nil
}
