//go:build !headless

package desktop

import (
	"errors"
	"log"
	"os"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"golang.org/x/sys/windows/registry"
)

// Windows starts what the first key lists. A person can switch an entry off in
// Task Manager or in the settings of Windows, which only the second key tells.
const (
	loginStarts   = `Software\Microsoft\Windows\CurrentVersion\Run`
	loginSwitches = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
	loginName     = "Syncworking"
)

var errLoginStart = errors.New("Windows의 시작 앱 목록을 읽거나 바꿀 수 없습니다. 보안 프로그램이나 관리 정책을 확인하세요")

// LoginStart reports whether Windows starts the app when its user signs in.
func (d *WindowService) LoginStart() (bool, error) {
	listed, err := listedForLogin()
	if err != nil || !listed {
		return false, loginStartError(err)
	}
	// Microsoft does not describe this value. An odd first byte means off.
	state, err := loginValue(loginSwitches, registry.Key.GetBinaryValue)
	return err == nil && (len(state) == 0 || state[0]%2 == 0), loginStartError(err)
}

// SetLoginStart also turns the entry on again if somebody has switched it off
// in Windows.
func (d *WindowService) SetLoginStart(on bool) error {
	if !on {
		return loginStartError(RemoveLoginStart())
	}
	command, err := loginCommand()
	if err != nil {
		return loginStartError(err)
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, loginStarts, registry.SET_VALUE)
	if err != nil {
		return loginStartError(err)
	}
	defer key.Close()
	return loginStartError(errors.Join(key.SetStringValue(loginName, command), deleteLoginValue(loginSwitches)))
}

// RemoveLoginStart is also for the installer, which calls it before it removes
// the app. The entry can belong to another copy of the app, which keeps it.
func RemoveLoginStart() error {
	listed, err := listedForLogin()
	if err != nil || !listed {
		return err
	}
	return errors.Join(deleteLoginValue(loginStarts), deleteLoginValue(loginSwitches))
}

func loginStartError(err error) error {
	if err == nil {
		return nil
	}
	log.Printf("start with Windows: %v", err)
	return errLoginStart
}

func loginCommand() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	path, err = realpath.ResolveKeepingDrive(path)
	return `"` + path + `" ` + loginOption, err
}

func listedForLogin() (bool, error) {
	command, err := loginCommand()
	if err != nil {
		return false, err
	}
	listed, err := loginValue(loginStarts, registry.Key.GetStringValue)
	return strings.EqualFold(listed, command), err
}

// loginValue returns nothing for an app that the key does not list.
func loginValue[T any](path string, read func(registry.Key, string) (T, uint32, error)) (value T, err error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		value, _, err = read(key, loginName)
	}
	return value, ignoreMissing(err)
}

func deleteLoginValue(path string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err == nil {
		defer key.Close()
		err = key.DeleteValue(loginName)
	}
	return ignoreMissing(err)
}

func ignoreMissing(err error) error {
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}
