//go:build !darwin

package procs

// InBundle always reports that no process is running.
func InBundle(string, int) int { return 0 }

// Executable always reports that no process is running.
func Executable(string) int { return 0 }
