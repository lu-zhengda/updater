//go:build !darwin

// Package procs finds processes that run from an app bundle.
package procs

// InBundle always reports that no process is running.
func InBundle(string, int) int { return 0 }
