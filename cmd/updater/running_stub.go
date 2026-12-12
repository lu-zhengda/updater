//go:build !darwin

package main

func runningBundlePID(string, int) int { return 0 }
