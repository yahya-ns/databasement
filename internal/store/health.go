package store

// HealthStats are the global row counts reported by the debug health endpoint.
type HealthStats struct {
	Organizations int `json:"organizations"`
	Users         int `json:"users"`
	Servers       int `json:"database_servers"`
	Volumes       int `json:"volumes"`
	Snapshots     int `json:"snapshots"`
	Jobs          int `json:"jobs"`
}

// HealthStats counts the main resources across all organizations.
func (s *Store) HealthStats() (HealthStats, error) {
	var stats HealthStats
	row := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM organizations),
		(SELECT COUNT(*) FROM users),
		(SELECT COUNT(*) FROM database_servers),
		(SELECT COUNT(*) FROM volumes),
		(SELECT COUNT(*) FROM snapshots),
		(SELECT COUNT(*) FROM backup_jobs)`)
	if err := row.Scan(&stats.Organizations, &stats.Users, &stats.Servers, &stats.Volumes, &stats.Snapshots, &stats.Jobs); err != nil {
		return HealthStats{}, err
	}
	return stats, nil
}
