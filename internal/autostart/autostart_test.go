package autostart

import (
	"errors"
	"testing"
)

type memoryBackend struct {
	supported bool
	exists    bool
	value     string
	readErr   error
	writeErr  error
	deleteErr error
}

func (b *memoryBackend) Supported() bool {
	return b.supported
}

func (b *memoryBackend) Read() (string, bool, error) {
	if b.readErr != nil {
		return "", false, b.readErr
	}
	return b.value, b.exists, nil
}

func (b *memoryBackend) Write(command string) error {
	if b.writeErr != nil {
		return b.writeErr
	}
	b.value = command
	b.exists = true
	return nil
}

func (b *memoryBackend) Delete() error {
	if b.deleteErr != nil {
		return b.deleteErr
	}
	b.value = ""
	b.exists = false
	return nil
}

func TestManagerEnableDisableAndStatus(t *testing.T) {
	mock := &memoryBackend{supported: true}
	mgr := New(mock)

	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status() initial: %v", err)
	}
	if !st.Supported || st.Enabled || st.Command != "" {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	const exe = `C:\Program Files\Starline\starline.exe`
	if err := mgr.SetEnabled(true, exe); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	wantCmd := `"C:\Program Files\Starline\starline.exe" --silent`
	if mock.value != wantCmd {
		t.Fatalf("stored command = %q, want %q", mock.value, wantCmd)
	}

	st, err = mgr.Status()
	if err != nil {
		t.Fatalf("Status() enabled: %v", err)
	}
	if !st.Supported || !st.Enabled || st.Command != wantCmd {
		t.Fatalf("unexpected enabled status: %+v", st)
	}

	if err := mgr.SetEnabled(false, ""); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	st, err = mgr.Status()
	if err != nil {
		t.Fatalf("Status() disabled: %v", err)
	}
	if !st.Supported || st.Enabled || st.Command != "" {
		t.Fatalf("unexpected disabled status: %+v", st)
	}
}

func TestFormatCommandRejectsInvalidPaths(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		`C:\bad"path\starline.exe`,
		"C:\\bad\npath\\starline.exe",
		"C:\\bad\rpath\\starline.exe",
		"C:\\bad\x00path\\starline.exe",
	}
	for _, path := range invalid {
		if _, err := FormatCommand(path); err == nil {
			t.Errorf("FormatCommand(%q) expected error, got nil", path)
		}
	}
}

func TestManagerUnsupportedPlatformAndErrors(t *testing.T) {
	unsupported := New(&memoryBackend{supported: false})
	st, err := unsupported.Status()
	if err != nil {
		t.Fatalf("Status() unsupported: %v", err)
	}
	if st.Supported || st.Enabled {
		t.Fatalf("unexpected unsupported status: %+v", st)
	}
	if err := unsupported.SetEnabled(true, `C:\starline.exe`); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetEnabled(true) got %v, want ErrUnsupported", err)
	}
	if err := unsupported.SetEnabled(false, ""); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetEnabled(false) got %v, want ErrUnsupported", err)
	}

	boom := errors.New("registry denied")
	failing := New(&memoryBackend{supported: true, readErr: boom, writeErr: boom, deleteErr: boom})
	if _, err := failing.Status(); !errors.Is(err, boom) {
		t.Fatalf("expected read error propagation, got %v", err)
	}
	if err := failing.SetEnabled(true, `C:\starline.exe`); !errors.Is(err, boom) {
		t.Fatalf("expected write error propagation, got %v", err)
	}
	if err := failing.SetEnabled(false, ""); !errors.Is(err, boom) {
		t.Fatalf("expected delete error propagation, got %v", err)
	}
}
