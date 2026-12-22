package store

import (
	"time"

	"databasement/internal/model"
)

// DashboardStats is the summary shown on the dashboard cards.
type DashboardStats struct {
	Servers          int   `json:"servers"`
	Snapshots        int   `json:"snapshots"`
	StorageBytes     int64 `json:"storage_bytes"`
	JobsLast24h      int   `json:"jobs_last_24h"`
	FailedJobsLast7d int   `json:"failed_jobs_last_7d"`
	Schedules        int   `json:"schedules"`
}

// DailyPoint is one day of the dashboard activity chart.
type DailyPoint struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

// Dashboard aggregates stats, chart points and recent activity for an org.
func (s *Store) Dashboard(orgID string) (DashboardStats, []DailyPoint, []model.Snapshot, []model.Job, error) {
	var stats DashboardStats
	now := time.Now().UTC()

	if err := s.db.QueryRow(`SELECT COUNT(*) FROM database_servers WHERE organization_id = ?`, orgID).Scan(&stats.Servers); err != nil {
		return stats, nil, nil, nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(file_size), 0) FROM snapshots WHERE organization_id = ?`, orgID).
		Scan(&stats.Snapshots, &stats.StorageBytes); err != nil {
		return stats, nil, nil, nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM backup_jobs WHERE organization_id = ? AND created_at >= ?`,
		orgID, now.Add(-24*time.Hour).Format(model.TimeFormat)).Scan(&stats.JobsLast24h); err != nil {
		return stats, nil, nil, nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM backup_jobs WHERE organization_id = ? AND status = 'failed' AND created_at >= ?`,
		orgID, now.Add(-7*24*time.Hour).Format(model.TimeFormat)).Scan(&stats.FailedJobsLast7d); err != nil {
		return stats, nil, nil, nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM backup_schedules WHERE organization_id = ?`, orgID).Scan(&stats.Schedules); err != nil {
		return stats, nil, nil, nil, err
	}

	// Last 14 days of snapshot activity, filled for days without snapshots.
	points := make([]DailyPoint, 14)
	byDate := map[string]int{}
	totals := map[string]int64{}
	start := now.AddDate(0, 0, -13)
	for i := 0; i < 14; i++ {
		day := start.AddDate(0, 0, i).Format("2006-01-02")
		points[i].Date = day
	}
	rows, err := s.db.Query(`SELECT substr(created_at, 1, 10) AS day, COUNT(*), COALESCE(SUM(file_size), 0)
		FROM snapshots WHERE organization_id = ? AND created_at >= ?
		GROUP BY day`, orgID, start.Format(model.TimeFormat))
	if err != nil {
		return stats, nil, nil, nil, err
	}
	for rows.Next() {
		var day string
		var count int
		var bytes int64
		if err := rows.Scan(&day, &count, &bytes); err != nil {
			rows.Close()
			return stats, nil, nil, nil, err
		}
		byDate[day] = count
		totals[day] = bytes
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stats, nil, nil, nil, err
	}
	for i := range points {
		points[i].Count = byDate[points[i].Date]
		points[i].Bytes = totals[points[i].Date]
	}

	recentSnapshots, err := s.ListSnapshots(orgID, SnapshotFilter{Limit: 6})
	if err != nil {
		return stats, nil, nil, nil, err
	}
	recentJobs, err := s.ListJobs(orgID, JobFilter{Limit: 8})
	if err != nil {
		return stats, nil, nil, nil, err
	}
	return stats, points, recentSnapshots, recentJobs, nil
}
