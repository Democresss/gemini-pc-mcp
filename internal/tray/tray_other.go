//go:build !windows

package tray

// New returns a no-op tray on non-Windows platforms.
func New(_ Callbacks) Tray {
	return noopTray{}
}
