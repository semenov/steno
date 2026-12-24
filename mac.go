package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Will steno do on this Mac, and what does it take? Asked before anything is downloaded.

// Measured (docs/install.md), for the person who decides.
const (
	memoryIdle    = 20 << 20
	memoryWorking = 2 << 30
	memoryPeak    = 3400 << 20 // for a second or two, while the model loads
	diskSpare     = 300 << 20  // left free, for macOS's own needs
	memoryLeast   = 8 << 30    // as every Mac with Apple's chip has
)

type problem struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

type macReport struct {
	OK       bool      `json:"ok"`
	Problems []problem `json:"problems"`
	Mac      struct {
		Chip     string `json:"chip"`
		MacOS    string `json:"macos"`
		Memory   int64  `json:"memory"`
		DiskFree int64  `json:"disk_free"`
	} `json:"mac"`
	Needs struct {
		MacOS         string `json:"macos"`
		Download      int64  `json:"download"`       // what's still to come
		DownloadAll   int64  `json:"download_all"`   // from nothing
		Disk          int64  `json:"disk"`           // once installed
		DiskMeanwhile int64  `json:"disk_meanwhile"` // free now, for installing
		MemoryIdle    int64  `json:"memory_idle"`
		MemoryWorking int64  `json:"memory_working"`
		MemoryPeak    int64  `json:"memory_peak"`
	} `json:"needs"`
}

func diskFree(dir string) int64 {
	for !exists(dir) && dir != "/" {
		dir = filepath.Dir(dir)
	}
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func checkMac(m manifest) (r macReport) {
	r.Mac.Chip, _ = unix.Sysctl("machdep.cpu.brand_string")
	r.Mac.MacOS, _ = unix.Sysctl("kern.osproductversion")
	mem, _ := unix.SysctlUint64("hw.memsize")
	r.Mac.Memory = int64(mem)
	r.Mac.DiskFree = diskFree(stateDir())

	total, model := m.unpacked()
	r.Needs.MacOS = strconv.Itoa(m.MacOS)
	r.Needs.DownloadAll = m.download()
	r.Needs.Disk = total
	if id := runtimeID(ownGiga()); id != m.ID && id != byHand {
		r.Needs.Download = m.download() - m.have()
		r.Needs.DiskMeanwhile = r.Needs.Download + total - model + diskSpare
	}
	r.Needs.MemoryIdle, r.Needs.MemoryWorking, r.Needs.MemoryPeak = memoryIdle, memoryWorking, memoryPeak
	r.judge(m, isAppleChip())
	return r
}

func isAppleChip() bool {
	n, err := unix.SysctlUint32("hw.optional.arm64")
	return err == nil && n == 1
}

func (r *macReport) judge(m manifest, apple bool) {
	r.Problems = []problem{}
	no := func(code, text string) { r.Problems = append(r.Problems, problem{code, text}) }
	if !apple {
		no("intel", "steno needs a Mac with Apple's chip (M1 or later); this one has Intel's")
	}
	major, _, _ := strings.Cut(r.Mac.MacOS, ".")
	if n, _ := strconv.Atoi(major); n < m.MacOS {
		no("macos", "steno needs macOS "+strconv.Itoa(m.MacOS)+" or later; this Mac has "+r.Mac.MacOS)
	}
	if r.Mac.Memory < memoryLeast {
		no("memory", "steno needs 8 GB of memory")
	}
	if r.Mac.DiskFree < r.Needs.DiskMeanwhile {
		no("disk", "Not enough room on the disk: "+megabytes(r.Needs.DiskMeanwhile)+" free are needed for installing, there are "+megabytes(r.Mac.DiskFree))
	}
	r.OK = len(r.Problems) == 0
}

func megabytes(n int64) string { return strconv.FormatInt(n/1e6, 10) + " MB" }

// diskUsed counts what steno has on the disk, a file with two names once.
func diskUsed() (n int64) {
	seen := map[uint64]bool{}
	for _, name := range stateNames {
		filepath.WalkDir(filepath.Join(stateDir(), name), func(_ string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				st := info.Sys().(*syscall.Stat_t)
				if !seen[st.Ino] {
					seen[st.Ino] = true
					n += st.Blocks * 512
				}
			}
			return nil
		})
	}
	return n
}
