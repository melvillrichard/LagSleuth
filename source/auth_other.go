//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"strings"
)

// readSecret prompts and reads one line (echo is not hidden on the non-Windows test builds).
func readSecret(prompt string, in *bufio.Reader) (string, error) {
	fmt.Print(prompt)
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}
