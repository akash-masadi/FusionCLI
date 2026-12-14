// Package owner identifies a Fusion process robustly enough to survive PID
// reuse: pid + process start time + a random nonce.
package owner

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// Owner identifies the process that owns tasks and worker slots.
type Owner struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Nonce string `json:"nonce"`
}

var (
	selfOnce sync.Once
	self     Owner
)

// Self returns this process's identity (computed once).
func Self() Owner {
	selfOnce.Do(func() {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		self = Owner{PID: os.Getpid(), Start: StartTime(os.Getpid()), Nonce: hex.EncodeToString(b)}
	})
	return self
}

// StartTime returns the process start time as reported by ps, or "" if the
// process does not exist.
func StartTime(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

// Alive reports whether the owner process still exists and is the same
// process (start time matches). An unknown start time is treated as alive
// only if the PID exists and no start time was recorded.
func Alive(o Owner) bool {
	if o.PID <= 0 {
		return false
	}
	if o.PID == os.Getpid() {
		return o.Nonce == Self().Nonce
	}
	st := StartTime(o.PID)
	if st == "" {
		return false
	}
	if o.Start == "" {
		return true
	}
	return st == o.Start
}
