//go:build !windows

package desktop

import "errors"

func localSSHAccount() (sshHostAccount, error) {
	return sshHostAccount{}, errors.New("SSH 페어링은 Windows 데스크톱에서 사용할 수 있습니다")
}

func nativeSSHClient() (string, error) {
	return "", errors.New("SSH 페어링은 Windows 데스크톱에서 사용할 수 있습니다")
}

func matchAuthorizedSSHKey(sshHostAccount, sshPairRequest) (string, error) {
	return "", errors.New("SSH 페어링은 Windows 데스크톱에서 사용할 수 있습니다")
}
