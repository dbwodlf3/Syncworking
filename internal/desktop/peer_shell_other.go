//go:build !windows && !headless

package desktop

import "errors"

func openSSHTerminal([]string, bool) error {
	return errors.New("원격 셸은 Windows 데스크톱에서 열 수 있습니다")
}
func ensureSSHClient() (bool, error) {
	return false, errors.New("원격 셸은 Windows 데스크톱에서 열 수 있습니다")
}
func configureOpenSSH(bool) (uint16, error) {
	return 0, errors.New("SSH 서버 설정은 Windows에서 사용할 수 있습니다")
}
