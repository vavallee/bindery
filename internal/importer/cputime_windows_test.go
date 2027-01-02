//go:build windows

package importer

import "time"

// processCPUTime falls back to the wall clock where getrusage does not exist.
func processCPUTime() time.Duration { return time.Duration(time.Now().UnixNano()) }
