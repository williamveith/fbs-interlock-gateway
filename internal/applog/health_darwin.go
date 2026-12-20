package applog

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func residentBytes(ctx context.Context) (uint64, bool) {
	// macOS getrusage exposes only peak RSS. The system ps reports current
	// RSS in KiB and works with the gateway's CGO-disabled release builds.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(os.Getpid()), "-o", "rss=")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	return parseRSS(strings.TrimSpace(string(out)), 1024)
}
