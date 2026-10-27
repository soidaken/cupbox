//go:build !windows

package ui

import "errors"

// D3D11Device is Windows' only (see its Windows documentation).
func D3D11Device() (uintptr, error) {
	return 0, errors.New("Direct3D 11 is Windows'")
}
