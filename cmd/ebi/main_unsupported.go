//go:build !linux

// Command ebi requires Linux kernel namespaces and related APIs.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "ebi: container execution requires Linux; on Windows, run ebi under WSL2")
	os.Exit(1)
}
