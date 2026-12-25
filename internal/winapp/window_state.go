package winapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const windowStateFileName = "window-state.json"

// WindowRect holds a desktop window rectangle in virtual-screen coordinates.
type WindowRect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

func (r WindowRect) valid() bool {
	return r.Right > r.Left && r.Bottom > r.Top
}

// WindowState stores the persisted native window bounds and maximized flag.
type WindowState struct {
	NormalRect WindowRect `json:"normal_rect"`
	Maximized  bool       `json:"maximized"`
}

func resolveAppDataDir(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base != "" {
		return base
	}
	if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
		return filepath.Join(lad, "starline")
	}
	return filepath.Join(os.TempDir(), "starline")
}

func windowStatePath(dataDir string) string {
	return filepath.Join(resolveAppDataDir(dataDir), windowStateFileName)
}

func loadWindowState(path string) (WindowState, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return WindowState{}, false
	}
	var st WindowState
	if err := json.Unmarshal(raw, &st); err != nil {
		return WindowState{}, false
	}
	if !st.NormalRect.valid() {
		return WindowState{}, false
	}
	return st, true
}

func saveWindowStateAtomic(path string, st WindowState) error {
	if !st.NormalRect.valid() {
		return fmt.Errorf("invalid window rect: %+v", st.NormalRect)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, "window-state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// clampWindowRect ensures rect fits inside workArea with at least minW x minH
// (capped by workArea dimensions). It keeps the window reachable after a
// secondary monitor is disconnected or display scaling changes.
func clampWindowRect(rect, workArea WindowRect, minW, minH int32) WindowRect {
	workW := workArea.Right - workArea.Left
	workH := workArea.Bottom - workArea.Top
	if workW <= 0 || workH <= 0 {
		return rect
	}

	w := rect.Right - rect.Left
	h := rect.Bottom - rect.Top
	if minW > 0 && w < minW {
		w = minW
	}
	if minH > 0 && h < minH {
		h = minH
	}
	if w > workW {
		w = workW
	}
	if h > workH {
		h = workH
	}

	left := rect.Left
	if left < workArea.Left {
		left = workArea.Left
	} else if left+w > workArea.Right {
		left = workArea.Right - w
	}

	top := rect.Top
	if top < workArea.Top {
		top = workArea.Top
	} else if top+h > workArea.Bottom {
		top = workArea.Bottom - h
	}

	return WindowRect{
		Left:   left,
		Top:    top,
		Right:  left + w,
		Bottom: top + h,
	}
}
