//go:build !windows

package recycle

import "errors"

const Supported = false

var errUnsupported = errors.New("이 운영체제에서는 파일 관리자에서 휴지통으로 이동하세요")

func Identity(string) (string, error)       { return "", errUnsupported }
func TargetIdentity(string) (string, error) { return "", errUnsupported }
func Replaced(string, string) bool          { return false }
func recycleOne(string) error               { return errUnsupported }
func pathUsers(string) []string             { return nil }
func linkedDirectory(string) (bool, error)  { return false, nil }
func ProfileInUse(string) (bool, error)     { return false, nil }
