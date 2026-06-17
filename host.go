package main

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const dockerSocket = "/var/run/docker.sock"

// dockerAvailable reports whether a Docker daemon socket is present. Phase 3
// will use the Docker client for real container management.
func dockerAvailable() bool {
	info, err := os.Stat(dockerSocket)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// gatherResources collects host CPU/memory/disk for heartbeats. Best-effort:
// on any read error the corresponding field stays zero.
func gatherResources() hostResources {
	r := hostResources{CPUCores: runtime.NumCPU()}

	if total, available, ok := readMeminfo(); ok {
		r.MemoryTotalMiB = float64(total) / 1024 // /proc/meminfo is in KiB
		r.MemoryUsedMiB = float64(total-available) / 1024
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		bsize := uint64(st.Bsize)
		total := st.Blocks * bsize
		free := st.Bavail * bsize
		const mib = 1024 * 1024
		r.DiskTotalMiB = float64(total) / mib
		r.DiskUsedMiB = float64(total-free) / mib
	}

	return r
}

// readMeminfo returns MemTotal and MemAvailable in KiB.
func readMeminfo() (total, available uint64, ok bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()

	var gotTotal, gotAvail bool
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				total, gotTotal = v, true
			}
		case "MemAvailable:":
			if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				available, gotAvail = v, true
			}
		}
		if gotTotal && gotAvail {
			break
		}
	}
	return total, available, gotTotal && gotAvail
}
