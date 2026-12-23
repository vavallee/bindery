package api

import "context"

// healthBackupStatus is the scheduled backup as the health list sees it
// (#4425).
type healthBackupStatus interface {
	Status(ctx context.Context) (enabled bool, failure string)
}

// checkBackups lists scheduled backups that failed to be written or rotated. With
// scheduled backups off there is nothing to check.
func (h *SystemHealthHandler) checkBackups(ctx context.Context) ([]HealthCheck, int) {
	if h.deps.Backups == nil {
		return nil, 0
	}
	enabled, failure := h.deps.Backups.Status(ctx)
	if !enabled {
		return nil, 0
	}
	if failure == "" {
		return nil, 1
	}
	msg := clip(failure)
	return []HealthCheck{{
		Source: HealthSourceBackup, Code: "backup.failed", Severity: HealthSeverityError,
		Message: "Scheduled database backups have a problem: " + msg,
		Fix:     "Check the free space and permissions of the backups folder and read the logs. If the disk is full, delete old backups by hand; Bindery does not remove any to make room.",
		Link:    "/settings?tab=logs", Params: map[string]string{"error": msg},
	}}, 1
}
