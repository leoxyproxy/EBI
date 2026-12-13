//go:build !linux

package main

import (
	"strings"
	"testing"
)

func TestUnsupportedPlatformMessage(t *testing.T) {
	tests := []struct {
		goos string
		want string
	}{
		{goos: "windows", want: "inside WSL2"},
		{goos: "darwin", want: "darwin is not supported"},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			if got := unsupportedPlatformMessage(tt.goos); !strings.Contains(got, tt.want) {
				t.Fatalf("message %q does not contain %q", got, tt.want)
			}
		})
	}
}
