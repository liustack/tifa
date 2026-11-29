//go:build !linux

package config

// readMemory reads nothing outside Linux: servers run Linux, and on the machine of a developer the
// program sets no memory limit and sizes ssr.vms by its CPUs alone.
func readMemory() (int64, bool) { return 0, false }
