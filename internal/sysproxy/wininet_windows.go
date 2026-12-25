//go:build windows

package sysproxy

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	internetSettingsKeyPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

	valProxyEnable   = "ProxyEnable"
	valProxyServer   = "ProxyServer"
	valProxyOverride = "ProxyOverride"
	valAutoConfigURL = "AutoConfigURL"

	internetOptionRefresh         = 37
	internetOptionSettingsChanged = 39
)

var (
	modWininet             = windows.NewLazySystemDLL("wininet.dll")
	procInternetSetOptionW = modWininet.NewProc("InternetSetOptionW")
)

type windowsBackend struct{}

// DefaultBackend returns the native Windows registry + WinINet backend.
func DefaultBackend() RegistryBackend {
	return windowsBackend{}
}

func (windowsBackend) Supported() bool { return true }

func (windowsBackend) Read() (ProxySettings, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return ProxySettings{}, nil
		}
		return ProxySettings{}, fmt.Errorf("open Internet Settings registry key: %w", err)
	}
	defer k.Close()

	var out ProxySettings
	if v, _, err := k.GetIntegerValue(valProxyEnable); err == nil {
		out.Enabled = v != 0
	} else if !errors.Is(err, registry.ErrNotExist) {
		return ProxySettings{}, fmt.Errorf("read %s: %w", valProxyEnable, err)
	}

	if v, _, err := k.GetStringValue(valProxyServer); err == nil {
		out.Server = v
	} else if !errors.Is(err, registry.ErrNotExist) {
		return ProxySettings{}, fmt.Errorf("read %s: %w", valProxyServer, err)
	}

	if v, _, err := k.GetStringValue(valProxyOverride); err == nil {
		out.Bypass = v
	} else if !errors.Is(err, registry.ErrNotExist) {
		return ProxySettings{}, fmt.Errorf("read %s: %w", valProxyOverride, err)
	}

	if v, _, err := k.GetStringValue(valAutoConfigURL); err == nil {
		out.AutoConfigURL = v
	} else if !errors.Is(err, registry.ErrNotExist) {
		return ProxySettings{}, fmt.Errorf("read %s: %w", valAutoConfigURL, err)
	}

	return out, nil
}

func (windowsBackend) Write(settings ProxySettings) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, internetSettingsKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open/create Internet Settings registry key: %w", err)
	}
	defer k.Close()

	var enableVal uint32
	if settings.Enabled {
		enableVal = 1
	}
	if !settings.Enabled {
		if err := k.SetDWordValue(valProxyEnable, enableVal); err != nil {
			return fmt.Errorf("write %s: %w", valProxyEnable, err)
		}
	}

	if settings.Server == "" && !settings.Enabled {
		if err := k.DeleteValue(valProxyServer); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", valProxyServer, err)
		}
	} else {
		if err := k.SetStringValue(valProxyServer, settings.Server); err != nil {
			return fmt.Errorf("write %s: %w", valProxyServer, err)
		}
	}

	if settings.Bypass == "" && !settings.Enabled {
		if err := k.DeleteValue(valProxyOverride); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", valProxyOverride, err)
		}
	} else {
		if err := k.SetStringValue(valProxyOverride, settings.Bypass); err != nil {
			return fmt.Errorf("write %s: %w", valProxyOverride, err)
		}
	}

	if settings.AutoConfigURL == "" {
		if err := k.DeleteValue(valAutoConfigURL); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", valAutoConfigURL, err)
		}
	} else {
		if err := k.SetStringValue(valAutoConfigURL, settings.AutoConfigURL); err != nil {
			return fmt.Errorf("write %s: %w", valAutoConfigURL, err)
		}
	}

	if settings.Enabled {
		if err := k.SetDWordValue(valProxyEnable, enableVal); err != nil {
			return fmt.Errorf("write %s: %w", valProxyEnable, err)
		}
	}

	return nil
}

func (windowsBackend) Notify() error {
	if r1, _, err := procInternetSetOptionW.Call(0, internetOptionSettingsChanged, 0, 0); r1 == 0 {
		return fmt.Errorf("InternetSetOptionW(SETTINGS_CHANGED) failed: %w", err)
	}
	if r1, _, err := procInternetSetOptionW.Call(0, internetOptionRefresh, 0, 0); r1 == 0 {
		return fmt.Errorf("InternetSetOptionW(REFRESH) failed: %w", err)
	}
	return nil
}

// isTransientRenameErr reports Windows sharing/access lock errors commonly
// raised briefly by antivirus or indexer scans during atomic state replacement.
func isTransientRenameErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, os.ErrPermission)
}
