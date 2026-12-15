//go:build !android

package torrentstream

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func interfaceSocketControl(name string) (socketControl, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	if iface.Flags&net.FlagUp == 0 {
		return nil, errors.New("interface is down")
	}
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		err := conn.Control(func(fd uintptr) {
			bindErr = unix.BindToDevice(int(fd), name)
		})
		if err != nil {
			return err
		}
		if bindErr != nil {
			return fmt.Errorf("bind socket to %q: %w", name, bindErr)
		}
		return nil
	}, nil
}
