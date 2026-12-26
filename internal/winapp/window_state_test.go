package winapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowStateJSONAndFileRoundTrip(t *testing.T) {
	want := WindowState{
		NormalRect: WindowRect{Left: 120, Top: 80, Right: 1400, Bottom: 920},
		Maximized:  true,
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var gotJSON WindowState
	if err := json.Unmarshal(raw, &gotJSON); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if gotJSON != want {
		t.Fatalf("JSON round-trip = %+v, want %+v", gotJSON, want)
	}

	dir := t.TempDir()
	path := windowStatePath(dir)
	if filepath.Base(path) != windowStateFileName || filepath.Dir(path) != dir {
		t.Fatalf("unexpected windowStatePath(%q) = %q", dir, path)
	}

	if _, ok := loadWindowState(path); ok {
		t.Fatalf("expected missing file to return ok=false")
	}

	if err := saveWindowStateAtomic(path, want); err != nil {
		t.Fatalf("saveWindowStateAtomic failed: %v", err)
	}
	got, ok := loadWindowState(path)
	if !ok {
		t.Fatalf("expected loadWindowState to succeed")
	}
	if got != want {
		t.Fatalf("file round-trip = %+v, want %+v", got, want)
	}

	// Overwriting with an invalid rect must fail and leave the previous file intact.
	invalid := WindowState{NormalRect: WindowRect{Left: 200, Top: 200, Right: 200, Bottom: 500}}
	if err := saveWindowStateAtomic(path, invalid); err == nil {
		t.Fatalf("expected error saving invalid rect")
	}
	got, ok = loadWindowState(path)
	if !ok || got != want {
		t.Fatalf("invalid save altered existing state: got=%+v ok=%v want=%+v", got, ok, want)
	}

	// Corrupt JSON must be ignored gracefully.
	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("write corrupt file failed: %v", err)
	}
	if _, ok := loadWindowState(path); ok {
		t.Fatalf("expected corrupt file to return ok=false")
	}

	// Valid JSON with degenerate rect must be ignored gracefully.
	if err := os.WriteFile(path, []byte(`{"normal_rect":{"left":10,"top":10,"right":10,"bottom":100}}`), 0o600); err != nil {
		t.Fatalf("write degenerate file failed: %v", err)
	}
	if _, ok := loadWindowState(path); ok {
		t.Fatalf("expected degenerate rect file to return ok=false")
	}

	// Ensure no leftover temp files remain.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != windowStateFileName {
		t.Fatalf("unexpected files in state dir: %v", entries)
	}
}

func TestClampWindowRect(t *testing.T) {
	work := WindowRect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}

	cases := []struct {
		name string
		rect WindowRect
		work WindowRect
		minW int32
		minH int32
		want WindowRect
	}{
		{
			name: "inside unchanged",
			rect: WindowRect{Left: 100, Top: 100, Right: 1380, Bottom: 940},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 100, Top: 100, Right: 1380, Bottom: 940},
		},
		{
			name: "unplugged right monitor snaps inside right edge",
			rect: WindowRect{Left: 2100, Top: 120, Right: 3380, Bottom: 960},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 640, Top: 120, Right: 1920, Bottom: 960},
		},
		{
			name: "unplugged left monitor snaps inside left edge",
			rect: WindowRect{Left: -1600, Top: 100, Right: -320, Bottom: 940},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 0, Top: 100, Right: 1280, Bottom: 940},
		},
		{
			name: "above and below work area snapped inside",
			rect: WindowRect{Left: 200, Top: -500, Right: 1200, Bottom: 200},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 200, Top: 0, Right: 1200, Bottom: 700},
		},
		{
			name: "below bottom snapped inside",
			rect: WindowRect{Left: 200, Top: 900, Right: 1200, Bottom: 1600},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 200, Top: 340, Right: 1200, Bottom: 1040},
		},
		{
			name: "larger than work area shrinks to fit",
			rect: WindowRect{Left: -200, Top: -100, Right: 2600, Bottom: 1500},
			work: WindowRect{Left: 48, Top: 24, Right: 1280, Bottom: 720},
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 48, Top: 24, Right: 1280, Bottom: 720},
		},
		{
			name: "smaller than minimum expands and stays inside",
			rect: WindowRect{Left: 1800, Top: 900, Right: 2000, Bottom: 1050},
			work: work,
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 960, Top: 400, Right: 1920, Bottom: 1040},
		},
		{
			name: "minimum larger than small monitor caps to work area",
			rect: WindowRect{Left: 10, Top: 10, Right: 200, Bottom: 200},
			work: WindowRect{Left: 0, Top: 0, Right: 800, Bottom: 600},
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 0, Top: 0, Right: 800, Bottom: 600},
		},
		{
			name: "empty work area leaves rect unchanged",
			rect: WindowRect{Left: 10, Top: 20, Right: 510, Bottom: 420},
			work: WindowRect{Left: 0, Top: 0, Right: 0, Bottom: 0},
			minW: 960,
			minH: 640,
			want: WindowRect{Left: 10, Top: 20, Right: 510, Bottom: 420},
		},
		{
			name: "negative-origin secondary monitor with left taskbar clamps cleanly",
			rect: WindowRect{Left: -2200, Top: -40, Right: -920, Bottom: 800},
			work: WindowRect{Left: -1860, Top: 0, Right: 0, Bottom: 1080},
			minW: 960,
			minH: 640,
			want: WindowRect{Left: -1860, Top: 0, Right: -580, Bottom: 840},
		},
		{
			name: "scaled 150pct min size honored when fitting work area",
			rect: WindowRect{Left: 100, Top: 100, Right: 1060, Bottom: 740},
			work: WindowRect{Left: 0, Top: 0, Right: 2560, Bottom: 1400},
			minW: 1440,
			minH: 960,
			want: WindowRect{Left: 100, Top: 100, Right: 1540, Bottom: 1060},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := clampWindowRect(tc.rect, tc.work, tc.minW, tc.minH)
			if got != tc.want {
				t.Errorf("clampWindowRect(%+v, %+v, %d, %d) = %+v, want %+v",
					tc.rect, tc.work, tc.minW, tc.minH, got, tc.want)
			}
		})
	}
}
