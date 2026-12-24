//go:build windows

package config

import (
	"fmt"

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

// restrictDirACL restricts a newly created directory to SYSTEM and the current user SID.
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
