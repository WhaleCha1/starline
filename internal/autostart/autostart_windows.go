//go:build windows

package autostart

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

type windowsRegistryBackend struct{}

func defaultBackend() Backend {
	return windowsRegistryBackend{}
}

func (windowsRegistryBackend) Supported() bool {
	return true
}

func (windowsRegistryBackend) Read() (string, bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, RegistryKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	defer k.Close()

	val, _, err := k.GetStringValue(ValueName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return val, true, nil
}

func (windowsRegistryBackend) Write(command string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, RegistryKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(ValueName, command)
}

func (windowsRegistryBackend) Delete() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, RegistryKeyPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()

	if err := k.DeleteValue(ValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
