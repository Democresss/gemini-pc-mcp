//go:build windows

package platform

import (
	"context"
	"syscall"
	"time"
	"unsafe"
)

var (
	idleUser32             = syscall.NewLazyDLL("user32.dll")
	idleKernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetLastInputInfo   = idleUser32.NewProc("GetLastInputInfo")
	procGetTickCount       = idleKernel32.NewProc("GetTickCount")
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

// GetUserIdleMs returns milliseconds elapsed since the last physical mouse or keyboard input.
func GetUserIdleMs() uint64 {
	var lii lastInputInfo
	lii.cbSize = uint32(unsafe.Sizeof(lii))
	r, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&lii)))
	if r == 0 {
		return 999999
	}
	nowTick, _, _ := procGetTickCount.Call()
	now := uint32(nowTick)
	if now >= lii.dwTime {
		return uint64(now - lii.dwTime)
	}
	// Handle 49.7-day uint32 wrap-around.
	return uint64((^uint32(0) - lii.dwTime) + now)
}

// WaitForUserIdle pauses politely if the user moved the mouse or typed within minIdleMs,
// waiting up to maxWaitMs so automated input does not collide with active work or gaming.
func WaitForUserIdle(ctx context.Context, minIdleMs, maxWaitMs uint64) (waitedMs int64, stillActive bool) {
	if minIdleMs == 0 || maxWaitMs == 0 {
		return 0, false
	}
	if GetUserIdleMs() >= minIdleMs {
		return 0, false
	}
	start := time.Now()
	deadline := start.Add(time.Duration(maxWaitMs) * time.Millisecond)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return time.Since(start).Milliseconds(), true
		case <-ticker.C:
			if GetUserIdleMs() >= minIdleMs {
				return time.Since(start).Milliseconds(), false
			}
			if time.Now().After(deadline) {
				return time.Since(start).Milliseconds(), true
			}
		}
	}
}
