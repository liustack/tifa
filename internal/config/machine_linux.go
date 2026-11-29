package config

import "os"

// readMemory reads the memory of the process from the cgroup files and /proc/meminfo of Linux.
func readMemory() (int64, bool) {
	self, _ := os.ReadFile("/proc/self/cgroup")
	meminfo, _ := os.ReadFile("/proc/meminfo")
	return memoryOf(os.DirFS("/sys/fs/cgroup"), self, meminfo)
}
