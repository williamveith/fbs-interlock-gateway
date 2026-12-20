package process

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const helperPort = "FBS_TEST_EXPECT_PORT"

// The helper copy checks argv as data. It never interprets the script,
// starts a shell, looks up a listener or signals a process.
func TestMain(m *testing.M) {
	port := os.Getenv(helperPort)
	if port == "" {
		os.Exit(m.Run())
	}
	args := strings.Join(os.Args[1:], "\x00")
	prefix, filter := "-c\x00", "tcp:"+port+" -sTCP:LISTEN "
	if runtime.GOOS == "windows" {
		prefix, filter = "-NoProfile\x00-NonInteractive\x00-Command\x00", "-LocalPort "+port+" -State Listen "
	}
	if !strings.HasPrefix(args, prefix) || !strings.Contains(args, filter) {
		fmt.Fprintf(os.Stderr, "unexpected command arguments %q", args)
		os.Exit(2)
	}
	if port == "65535" {
		fmt.Fprintln(os.Stderr, "simulated command failure")
		os.Exit(7)
	}
}

func TestKillPortCommand(t *testing.T) {
	name, filename := "bash", "bash"
	if runtime.GOOS == "windows" {
		name, filename = "powershell", "powershell.exe"
		t.Setenv("PATHEXT", ".EXE")
	}
	bin := t.TempDir()
	helper := filepath.Join(bin, filename)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(helper, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	if err := errors.Join(copyErr, dst.Close()); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("PATH", bin)
	if resolved, err := exec.LookPath(name); err != nil || !strings.EqualFold(resolved, helper) {
		t.Fatalf("refusing to run anything except the test helper: %q, %v", resolved, err)
	}
	t.Setenv(helperPort, "1")
	if err := KillPort(1); err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperPort, "65535")
	err = KillPort(65535)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || !strings.Contains(err.Error(), "65535") || !strings.Contains(err.Error(), "simulated command failure") {
		t.Fatalf("lost command failure or port: %v", err)
	}
}

func TestListenerCommandPlatforms(t *testing.T) {
	for _, tc := range []struct{ platform, name, options, filter string }{
		{"windows", "powershell", "-NoProfile -NonInteractive -Command", "-LocalPort 12345 -State Listen "},
		{"darwin", "bash", "-c", "tcp:12345 -sTCP:LISTEN "},
		{"linux", "bash", "-c", "tcp:12345 -sTCP:LISTEN "},
	} {
		args := listenerCommand(tc.platform, 12345).Args
		if strings.Join(args[:len(args)-1], " ") != tc.name+" "+tc.options || !strings.Contains(args[len(args)-1], tc.filter) {
			t.Errorf("%s: unexpected command %q", tc.platform, args)
		}
	}
}
