//go:build !linux

// Command ebi requires Linux kernel namespaces and related APIs.
package main

import (
	"fmt"
	"os"
	"runtime"
)

func unsupportedPlatformMessage(goos string) string {
	if goos == "windows" {
		return "EBI container execution requires Linux; on Windows, run EBI inside WSL2.\n"
	}
	return fmt.Sprintf("EBI container execution requires Linux; %s is not supported.\n", goos)
}

func main() {
	fmt.Fprint(os.Stderr, unsupportedPlatformMessage(runtime.GOOS))
	os.Exit(1)
}
