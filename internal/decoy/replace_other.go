//go:build !linux

package decoy

import "errors"

func exchange(a, b string) error { return errors.New("not supported") }
