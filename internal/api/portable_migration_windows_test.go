package api

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPortableDatabaseShortPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Portable Starline Folder")
	if err := os.MkdirAll(filepath.Join(root, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data", "starline.db"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	long, err := windows.UTF16PtrFromString(root)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		t.Skip("8.3 path names unavailable")
	}
	short := windows.UTF16ToString(buf[:n])
	a, ok := portableDatabase(root)
	b, shortOK := portableDatabase(short)
	if !ok || !shortOK || a != b {
		t.Fatal("different database for short and long paths")
	}
}
