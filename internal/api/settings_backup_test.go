package api

import (
	"context"
	"testing"
)

func TestValidateSettingValue_Backup(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		ok         bool
	}{
		{SettingBackupSchedule, "", true},
		{SettingBackupSchedule, "off", true},
		{SettingBackupSchedule, "daily", true},
		{SettingBackupSchedule, "weekly", true},
		{SettingBackupSchedule, "hourly", false},
		{SettingBackupKeep, "1", true},
		{SettingBackupKeep, "365", true},
		{SettingBackupKeep, "0", false},
		{SettingBackupKeep, "366", false},
	} {
		if err := validateSettingValue(tc.key, tc.value); (err == nil) != tc.ok {
			t.Errorf("%s=%q: err = %v, want ok=%v", tc.key, tc.value, err, tc.ok)
		}
	}
}

type fakeBackupStatus struct {
	enabled bool
	failure string
}

func (f fakeBackupStatus) Status(context.Context) (bool, string) { return f.enabled, f.failure }

func TestSystemHealth_Backups(t *testing.T) {
	for _, tc := range []struct {
		status        fakeBackupStatus
		checks, total int
	}{
		{fakeBackupStatus{enabled: false}, 0, 0},
		{fakeBackupStatus{enabled: true}, 0, 1},
		{fakeBackupStatus{enabled: true, failure: "disk full"}, 1, 1},
	} {
		got := NewSystemHealthHandler(SystemHealthDeps{Backups: tc.status}).evaluate(context.Background())
		if len(got.Checks) != tc.checks || got.Total != tc.total {
			t.Errorf("%+v: checks=%d total=%d, want %d and %d", tc.status, len(got.Checks), got.Total, tc.checks, tc.total)
		}
		if tc.checks == 1 && (got.Checks[0].Code != "backup.failed" || got.Checks[0].Params["error"] != "disk full") {
			t.Errorf("check = %+v", got.Checks[0])
		}
	}
}
