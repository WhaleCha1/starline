//go:build !windows

package coexist

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Without an owner lookup, conservatively keep reporting occupied ports.
func managedListener(port, pid int) bool { return false }

func defaultListProcesses() ([]ProcessInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		// Non-procfs platforms (e.g. macOS) gracefully degrade to empty list.
		return nil, nil
	}
	out := make([]ProcessInfo, 0, 64)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(data))
		if name != "" {
			out = append(out, ProcessInfo{PID: pid, Name: name})
		}
	}
	return out, nil
}
