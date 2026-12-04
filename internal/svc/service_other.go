//go:build !windows

package svc

import (
	"context"
	"errors"
)

const Name = "Nova"

var errUnsupported = errors.New("Windows services are only available on Windows")

func IsService() bool                               { return false }
func Install() error                                { return errUnsupported }
func Uninstall() error                              { return errUnsupported }
func Start() error                                  { return errUnsupported }
func Stop() error                                   { return errUnsupported }
func StatusText() string                            { return "n/a" }
func Run(run func(ctx context.Context) error) error { return errUnsupported }
