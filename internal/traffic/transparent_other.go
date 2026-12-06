//go:build !windows && !linux && !darwin

package traffic

import "errors"

func StartTransparent(WinDivertTransparentOptions) (TransparentAdapter, error) {
	return nil, errors.New("traffic: transparent packet adapter is not implemented on this operating system; use WireGuard/TUN or an external PF route")
}
