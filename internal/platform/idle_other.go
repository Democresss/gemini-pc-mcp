//go:build !windows

package platform

import "context"

func GetUserIdleMs() uint64 {
	return 999999
}

func WaitForUserIdle(_ context.Context, _, _ uint64) (int64, bool) {
	return 0, false
}
