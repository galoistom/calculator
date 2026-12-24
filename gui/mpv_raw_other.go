//go:build !gui || !(linux || darwin || freebsd)

package gui

import "errors"

func loadLibmpv() error {
	return errors.New("libmpv is only supported on gui (linux/darwin/freebsd)")
}
