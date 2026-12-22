package api

import (
	"net/http"

	"databasement/internal/model"
)

func (s *Server) routes() {
	m := http.NewServeMux()

	// ---- Health (unauthenticated) ----
	m.HandleFunc("GET /health", s.handleHealth)
	m.HandleFunc("GET /health/debug", s.handleHealthDebug)

	// ---- Auth & account ----
	m.HandleFunc("GET /api/v1/auth/state", s.handleAuthState)
	m.HandleFunc("POST /api/v1/auth/setup", s.handleSetup)
	m.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	m.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	m.HandleFunc("POST /api/v1/auth/forgot-password", s.handleForgotPassword)
	m.HandleFunc("POST /api/v1/auth/reset-password", s.handleResetPassword)
	m.HandleFunc("POST /api/v1/auth/verify-email", s.handleVerifyEmail)
	m.HandleFunc("GET /api/v1/auth/invitation", s.handleShowInvitation)
	m.HandleFunc("POST /api/v1/auth/invitation", s.handleAcceptInvitation)
	m.HandleFunc("POST /api/v1/auth/email/verification-notification", s.authed(s.handleResendVerification))
	m.HandleFunc("PUT /api/v1/auth/profile", s.authed(s.handleProfile))
	m.HandleFunc("PUT /api/v1/auth/password", s.authed(s.handlePassword))
	m.HandleFunc("PUT /api/v1/auth/organization", s.authed(s.handleSwitchOrganization))
	m.HandleFunc("GET /api/v1/tokens", s.authed(s.handleListTokens))
	m.HandleFunc("POST /api/v1/tokens", s.authed(s.handleCreateToken))
	m.HandleFunc("DELETE /api/v1/tokens/{id}", s.authed(s.handleDeleteToken))

	// ---- Dashboard ----
	m.HandleFunc("GET /api/v1/dashboard", s.authed(s.handleDashboard))

	// ---- Database servers ----
	m.HandleFunc("GET /api/v1/servers", s.authed(s.handleListServers))
	m.HandleFunc("POST /api/v1/servers", s.ability(model.AbilityManageDatabaseServers, s.handleCreateServer))
	m.HandleFunc("POST /api/v1/servers/test", s.ability(model.AbilityManageDatabaseServers, s.handleTestServerInput))
	m.HandleFunc("POST /api/v1/servers/discover", s.ability(model.AbilityManageDatabaseServers, s.handleDiscoverServerInput))
	m.HandleFunc("GET /api/v1/servers/{id}", s.authed(s.handleGetServer))
	m.HandleFunc("PUT /api/v1/servers/{id}", s.ability(model.AbilityManageDatabaseServers, s.handleUpdateServer))
	m.HandleFunc("DELETE /api/v1/servers/{id}", s.ability(model.AbilityManageDatabaseServers, s.handleDeleteServer))
	m.HandleFunc("POST /api/v1/servers/{id}/test", s.ability(model.AbilityManageDatabaseServers, s.handleTestServer))
	m.HandleFunc("POST /api/v1/servers/{id}/backup", s.ability(model.AbilityRunBackups, s.handleServerBackup))

	// ---- Volumes ----
	m.HandleFunc("GET /api/v1/volumes", s.authed(s.handleListVolumes))
	m.HandleFunc("POST /api/v1/volumes", s.ability(model.AbilityManageVolumes, s.handleCreateVolume))
	m.HandleFunc("PUT /api/v1/volumes/{id}", s.ability(model.AbilityManageVolumes, s.handleUpdateVolume))
	m.HandleFunc("DELETE /api/v1/volumes/{id}", s.ability(model.AbilityManageVolumes, s.handleDeleteVolume))
	m.HandleFunc("POST /api/v1/volumes/{id}/test", s.ability(model.AbilityManageVolumes, s.handleTestVolume))

	// ---- Schedules ----
	m.HandleFunc("GET /api/v1/schedules", s.authed(s.handleListSchedules))
	m.HandleFunc("POST /api/v1/schedules", s.ability(model.AbilityManageBackupSettings, s.handleCreateSchedule))
	m.HandleFunc("PUT /api/v1/schedules/{id}", s.ability(model.AbilityManageBackupSettings, s.handleUpdateSchedule))
	m.HandleFunc("DELETE /api/v1/schedules/{id}", s.ability(model.AbilityManageBackupSettings, s.handleDeleteSchedule))

	// ---- Snapshots ----
	m.HandleFunc("GET /api/v1/snapshots", s.authed(s.handleListSnapshots))
	m.HandleFunc("POST /api/v1/snapshots/verify", s.ability(model.AbilityManageBackupSettings, s.handleVerifySnapshotFiles))
	m.HandleFunc("POST /api/v1/snapshots/bulk-delete", s.ability(model.AbilityDeleteSnapshots, s.handleBulkDeleteSnapshots))
	m.HandleFunc("GET /api/v1/snapshots/{id}", s.authed(s.handleGetSnapshot))
	m.HandleFunc("DELETE /api/v1/snapshots/{id}", s.ability(model.AbilityDeleteSnapshots, s.handleDeleteSnapshot))
	m.HandleFunc("POST /api/v1/snapshots/{id}/comment", s.ability(model.AbilityRunBackups, s.handleSnapshotComment))
	m.HandleFunc("POST /api/v1/snapshots/{id}/lock", s.ability(model.AbilityDeleteSnapshots, s.handleSnapshotLock))
	m.HandleFunc("GET /api/v1/snapshots/{id}/download", s.ability(model.AbilityDownloadSnapshots, s.handleSnapshotDownload))
	m.HandleFunc("POST /api/v1/snapshots/{id}/restore", s.ability(model.AbilityOperateRestores, s.handleSnapshotRestore))

	// ---- Restores ----
	m.HandleFunc("GET /api/v1/restores", s.authed(s.handleListRestores))
	m.HandleFunc("GET /api/v1/restores/preview", s.authed(s.handlePreviewRestore))
	m.HandleFunc("POST /api/v1/restores", s.ability(model.AbilityOperateRestores, s.handleCreateRestore))
	m.HandleFunc("GET /api/v1/restores/{id}", s.authed(s.handleGetRestore))
	m.HandleFunc("POST /api/v1/restores/{id}/cancel", s.ability(model.AbilityOperateRestores, s.handleCancelRestore))

	// ---- Jobs ----
	m.HandleFunc("GET /api/v1/jobs", s.authed(s.handleListJobs))
	m.HandleFunc("GET /api/v1/jobs/{id}", s.authed(s.handleGetJob))
	m.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.authed(s.handleCancelJob))

	// ---- Agents ----
	m.HandleFunc("GET /api/v1/agents", s.authed(s.handleListAgents))
	m.HandleFunc("POST /api/v1/agents", s.ability(model.AbilityManageAgents, s.handleCreateAgent))
	m.HandleFunc("PUT /api/v1/agents/{id}", s.ability(model.AbilityManageAgents, s.handleUpdateAgent))
	m.HandleFunc("DELETE /api/v1/agents/{id}", s.ability(model.AbilityManageAgents, s.handleDeleteAgent))
	m.HandleFunc("POST /api/v1/agents/{id}/regenerate-token", s.ability(model.AbilityManageAgents, s.handleRegenerateAgentToken))

	// ---- Users ----
	m.HandleFunc("GET /api/v1/users", s.authed(s.handleListUsers))
	m.HandleFunc("POST /api/v1/users", s.ability(model.AbilityManageUsers, s.handleCreateUser))
	m.HandleFunc("PUT /api/v1/users/{id}", s.ability(model.AbilityManageUsers, s.handleUpdateUser))
	m.HandleFunc("DELETE /api/v1/users/{id}", s.ability(model.AbilityManageUsers, s.handleDeleteUser))

	// ---- Roles & abilities ----
	m.HandleFunc("GET /api/v1/roles", s.authed(s.handleListRoles))
	m.HandleFunc("POST /api/v1/roles", s.superAdmin(s.handleCreateRole))
	m.HandleFunc("PUT /api/v1/roles/{id}", s.superAdmin(s.handleUpdateRole))
	m.HandleFunc("DELETE /api/v1/roles/{id}", s.superAdmin(s.handleDeleteRole))
	m.HandleFunc("GET /api/v1/abilities", s.authed(s.handleListAbilities))

	// ---- Invitations ----
	m.HandleFunc("GET /api/v1/invitations", s.authed(s.handleListInvitations))
	m.HandleFunc("POST /api/v1/invitations", s.ability(model.AbilityManageUsers, s.handleCreateInvitation))
	m.HandleFunc("POST /api/v1/invitations/{id}/resend", s.ability(model.AbilityManageUsers, s.handleResendInvitation))
	m.HandleFunc("DELETE /api/v1/invitations/{id}", s.ability(model.AbilityManageUsers, s.handleDeleteInvitation))

	// ---- Notification channels ----
	m.HandleFunc("GET /api/v1/notification-channels", s.authed(s.handleListNotificationChannels))
	m.HandleFunc("POST /api/v1/notification-channels", s.ability(model.AbilityManageNotifications, s.handleCreateNotificationChannel))
	m.HandleFunc("PUT /api/v1/notification-channels/{id}", s.ability(model.AbilityManageNotifications, s.handleUpdateNotificationChannel))
	m.HandleFunc("DELETE /api/v1/notification-channels/{id}", s.ability(model.AbilityManageNotifications, s.handleDeleteNotificationChannel))
	m.HandleFunc("POST /api/v1/notification-channels/{id}/test", s.ability(model.AbilityManageNotifications, s.handleTestNotificationChannel))

	// ---- Settings ----
	m.HandleFunc("GET /api/v1/settings/application", s.authed(s.handleGetApplicationSettings))
	m.HandleFunc("PUT /api/v1/settings/application", s.superAdmin(s.handleUpdateApplicationSettings))
	m.HandleFunc("GET /api/v1/settings/backup", s.authed(s.handleGetBackupSettings))
	m.HandleFunc("PUT /api/v1/settings/backup", s.ability(model.AbilityManageBackupSettings, s.handleUpdateBackupSettings))

	// ---- Agent protocol (agent bearer token) ----
	m.HandleFunc("POST /api/v1/agent/heartbeat", s.handleAgentHeartbeat)
	m.HandleFunc("POST /api/v1/agent/jobs/claim", s.handleAgentClaim)
	m.HandleFunc("POST /api/v1/agent/jobs/{id}/heartbeat", s.handleAgentJobHeartbeat)
	m.HandleFunc("POST /api/v1/agent/jobs/{id}/ack", s.handleAgentJobAck)
	m.HandleFunc("POST /api/v1/agent/jobs/{id}/fail", s.handleAgentJobFail)
	m.HandleFunc("POST /api/v1/agent/jobs/{id}/discovered-databases", s.handleAgentDiscoveredDatabases)

	// ---- Embedded SPA ----
	m.HandleFunc("/", s.handleStatic)
	s.mux = m
}
