//go:build !windows

package main

import (
	"errors"
	"fmt"
)

func runAsService(start func(), prepare func()) error {
	return errors.New("-service is only supported on Windows")
}

func installService(port int) int {
	fmt.Println("-install is only supported on Windows")
	return 1
}

func uninstallService() int {
	fmt.Println("-uninstall is only supported on Windows")
	return 1
}
