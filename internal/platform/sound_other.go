//go:build !windows

package platform

// PlaySoundEffect is a no-op on non-Windows platforms.
func PlaySoundEffect(_ string) error {
	return nil
}
