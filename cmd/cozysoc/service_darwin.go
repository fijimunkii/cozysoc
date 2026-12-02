package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	launchctlPath    = "/bin/launchctl"
	launchctlTimeout = 30 * time.Second
	lsregisterPath   = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
)

// launchctl's print output is documented as unstable, so a missing pid line is
// reported as "no pid", never guessed.
var launchctlPIDLine = regexp.MustCompile(`(?m)^\s*pid = ([0-9]{1,9})\s*$`)

func newServiceEnv() (serviceEnv, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceEnv{}, fmt.Errorf("resolve the user home directory: %w", err)
	}
	uid := os.Geteuid()
	account, err := user.Current()
	if err != nil {
		return serviceEnv{}, fmt.Errorf("resolve the current user: %w", err)
	}
	return serviceEnv{
		euid:       uid,
		home:       home,
		tempDir:    os.TempDir(),
		executable: os.Executable,
		ownedByUser: func(info os.FileInfo) bool {
			stat, ok := info.Sys().(*syscall.Stat_t)
			return ok && int(stat.Uid) == uid
		},
		ownedByRoot: func(info os.FileInfo) bool {
			stat, ok := info.Sys().(*syscall.Stat_t)
			return ok && stat.Uid == 0
		},
		othersMayWrite: func(path string) (bool, error) {
			return othersMayWriteACL(account.Username, path)
		},
		ignoresOwnership: volumeIgnoresOwnership,
		job:              launchctlJob{domain: "gui/" + strconv.Itoa(uid)},
		probe:            devControllerStatus,
		registerApp:      registerWithLaunchServices,
		readyTimeout:     serviceReadyTimeout,
		stopTimeout:      serviceStopTimeout,
		pollInterval:     servicePollInterval,
	}, nil
}

// launchctlJob runs the fixed system launchctl with fixed subcommands for the
// fixed Cozy SOC label. No shell, caller-supplied program or label is involved.
type launchctlJob struct{ domain string }

func (j launchctlJob) target() string { return j.domain + "/" + serviceLabel }

// run returns exited=false only when launchctl itself could not be run.
func (j launchctlJob) run(ctx context.Context, args ...string) (output []byte, code int, err error) {
	runCtx, cancel := context.WithTimeout(ctx, launchctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, launchctlPath, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err = cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return output, 0, nil
	case runCtx.Err() != nil:
		return nil, 0, fmt.Errorf("launchctl did not finish within %s", launchctlTimeout)
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return output, exit.ExitCode(), nil
	default:
		return nil, 0, fmt.Errorf("run %s: %w", launchctlPath, err)
	}
}

func (j launchctlJob) Query(ctx context.Context) (bool, int, error) {
	output, code, err := j.run(ctx, "print", j.target())
	if err != nil || code != 0 {
		return false, 0, err
	}
	pid := 0
	if match := launchctlPIDLine.FindSubmatch(output); match != nil {
		pid, _ = strconv.Atoi(string(match[1]))
	}
	return true, pid, nil
}

func (j launchctlJob) Bootstrap(ctx context.Context, plistPath string) error {
	output, code, err := j.run(ctx, "bootstrap", j.domain, plistPath)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("launchctl bootstrap exited %d (%s)", code, launchctlSummary(output))
	}
	return nil
}

func (j launchctlJob) Bootout(ctx context.Context) error {
	// A nonzero exit here includes "already unloading"; the caller confirms with Query.
	_, _, err := j.run(ctx, "bootout", j.target())
	return err
}

// launchctlSummary keeps one bounded printable line of operating-system output.
func launchctlSummary(output []byte) string {
	line, _, _ := bytes.Cut(bytes.TrimSpace(output), []byte("\n"))
	text := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, string(line))
	if len(text) > 160 {
		text = text[:160]
	}
	if text == "" {
		return "no message"
	}
	return text
}

// registerWithLaunchServices runs the system lsregister on the one bundle
// install checked. No shell or caller-supplied program is involved.
func registerWithLaunchServices(ctx context.Context, bundle string) error {
	runCtx, cancel := context.WithTimeout(ctx, launchctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, lsregisterPath, "-f", bundle)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := cmd.CombinedOutput()
	if runCtx.Err() != nil {
		return fmt.Errorf("lsregister did not finish within %s", launchctlTimeout)
	}
	if err != nil {
		return fmt.Errorf("lsregister: %v (%s)", err, launchctlSummary(output))
	}
	return nil
}

// othersMayWriteACL lists the path's access control entries with the system ls,
// the only ACL reader available without cgo, and checks them. -B escapes
// nonprinting characters in the pathname, so it stays on the header line.
func othersMayWriteACL(username, path string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), launchctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ls", "-ldeB", "--", path)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("/bin/ls: %w", err)
	}
	return aclGrantsOthersWrite(output, username), nil
}

// volumeIgnoresOwnership reports MNT_IGNORE_OWNERSHIP ("Ignore ownership on this
// volume").
func volumeIgnoresOwnership(path string) (bool, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return false, fmt.Errorf("statfs: %w", err)
	}
	return fs.Flags&unix.MNT_IGNORE_OWNERSHIP != 0, nil
}
