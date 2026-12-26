//go:build windows

package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func currentUserSIDString() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get token user: %w", err)
	}
	return tu.User.Sid.String(), nil
}

func applyProtectedSDDL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse SDDL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("SetNamedSecurityInfo: %w", err)
	}
	return nil
}

// restrictDirACL restricts a directory to SYSTEM and the current user SID.
func restrictDirACL(path string) error {
	sid, err := currentUserSIDString()
	if err != nil {
		return err
	}
	sddl := fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;%s)", sid)
	return applyProtectedSDDL(path, sddl)
}

// restrictFileACL restricts the token file to SYSTEM and the current user SID.
func restrictFileACL(path string) error {
	sid, err := currentUserSIDString()
	if err != nil {
		return err
	}
	sddl := fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;%s)", sid)
	return applyProtectedSDDL(path, sddl)
}

// createRestrictedTempFile creates a new temp file with an explicit SY + current-user
// protected DACL at creation time so no permissive parent ACL is ever inherited.
func createRestrictedTempFile(dir string) (*os.File, error) {
	sid, err := currentUserSIDString()
	if err != nil {
		return nil, err
	}
	sddl := fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;%s)", sid)
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("parse temp token SDDL: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	for attempt := 0; attempt < 16; attempt++ {
		var rnd [8]byte
		if _, rerr := rand.Read(rnd[:]); rerr != nil {
			return nil, fmt.Errorf("csprng temp token name: %w", rerr)
		}
		tmpPath := filepath.Join(dir, ".control.token."+hex.EncodeToString(rnd[:]))
		p, perr := windows.UTF16PtrFromString(tmpPath)
		if perr != nil {
			return nil, perr
		}
		h, cerr := windows.CreateFile(
			p,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			sa,
			windows.CREATE_NEW,
			windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
			0,
		)
		if cerr == nil {
			return os.NewFile(uintptr(h), tmpPath), nil
		}
		if cerr != windows.ERROR_FILE_EXISTS {
			return nil, fmt.Errorf("CreateFile temp token: %w", cerr)
		}
	}
	return nil, os.ErrExist
}
