//go:build !windows

package traffic

import "errors"

// WinDivertTransparent is unavailable outside Windows. The type is kept in
// the cross-platform package so callers can report a clear capability error
// instead of using build-tag-specific application code.
type WinDivertTransparent struct{}

func StartWinDivertTransparent(WinDivertTransparentOptions) (*WinDivertTransparent, error) {
	return nil, errors.New("traffic: WinDivert transparent capture is only available on Windows")
}

func (w *WinDivertTransparent) Stats() WinDivertStats { return WinDivertStats{} }
func (w *WinDivertTransparent) Close() error          { return nil }
func (w *WinDivertTransparent) ListenerAddresses() (string, string, string) {
	return "", "", ""
}

func winDivertTransparentAvailable() bool { return false }
