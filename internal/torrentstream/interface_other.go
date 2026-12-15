//go:build !linux || android

package torrentstream

import "errors"

func interfaceSocketControl(string) (socketControl, error) {
	return nil, errors.New("requires desktop Linux")
}
