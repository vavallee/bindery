package api

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/backup"
)

// Scheduled database backup settings (#4425).
const (
	SettingBackupSchedule = backup.SettingSchedule
	SettingBackupKeep     = backup.SettingKeep
)

// validateScalarSetting checks a value that its descriptor fully describes: an
// int against Min and Max, an enum against Values. Empty is the default.
func validateScalarSetting(d SettingDescriptor, value string) error {
	if d.Type != SettingTypeEnum {
		return validateIntSetting(d, value)
	}
	if value == "" || slices.Contains(d.Values, value) {
		return nil
	}
	return fmt.Errorf("%s %q is not one of: %s", d.Key, value, strings.Join(d.Values, ", "))
}
