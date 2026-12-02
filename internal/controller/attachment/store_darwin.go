package attachment

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
)

const (
	scutilPath    = "/usr/sbin/scutil"
	scutilTimeout = 2 * time.Second
)

// NewSystemReader reads the macOS dynamic store and the kernel's neighbor
// entries.
func NewSystemReader() Reader {
	return Reader{Store: scutilStore{run: runScutil}, Neighbors: checkroute.NewNeighborReader()}
}

type scutilStore struct {
	run func(ctx context.Context, command string) (string, error)
}

func (s scutilStore) IPv4Services(ctx context.Context) ([]Service, error) {
	out, err := s.run(ctx, "list State:/Network/Service/[^/]+/IPv4")
	if err != nil {
		return nil, err
	}
	ids, err := parseServiceList(out)
	if err != nil {
		return nil, err
	}
	services := make([]Service, 0, len(ids))
	for _, id := range ids {
		out, err := s.run(ctx, "show State:/Network/Service/"+id+"/IPv4")
		if err != nil {
			return nil, err
		}
		values, err := parseDictionary(out, ipv4Keys)
		if errors.Is(err, errNoKey) {
			// The services changed between the list and this read.
			return nil, ErrAmbiguous
		}
		if errors.Is(err, errUntrusted) {
			services = append(services, Service{Untrusted: true, Raw: out})
			continue
		}
		if err != nil {
			return nil, err
		}
		service, err := serviceFrom(values)
		if err != nil {
			return nil, err
		}
		services = append(services, service)
	}
	return services, nil
}

func (s scutilStore) LinkActive(ctx context.Context, interfaceName string) (bool, error) {
	if !validInterfaceName(interfaceName) {
		return false, ErrUnavailable
	}
	out, err := s.run(ctx, "show State:/Network/Interface/"+interfaceName+"/Link")
	if err != nil {
		return false, err
	}
	values, err := parseDictionary(out, linkKeys)
	if errors.Is(err, errNoKey) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	active, err := linkActiveFrom(values)
	if err != nil || !active {
		return false, err
	}
	// scutil prints a boolean and the string "TRUE" alike, so also require the
	// kernel's own view that the interface is up and its link is running.
	iface, err := net.InterfaceByName(interfaceName)
	if err != nil {
		return false, ErrUnavailable
	}
	return iface.Flags&(net.FlagUp|net.FlagRunning) == net.FlagUp|net.FlagRunning, nil
}

// runScutil runs the system scutil with one fixed, validated command on
// standard input: no shell, a fixed environment, and bounded time and output.
func runScutil(ctx context.Context, command string) (string, error) {
	if strings.ContainsAny(command, "\n\r\x00") {
		return "", ErrUnavailable
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, scutilTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, scutilPath)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(command + "\nquit\n")
	var out boundedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil || out.overflow {
		// The caller's cancellation propagates; scutil's own time limit is
		// an unavailable reading, like any other failed run.
		if parent.Err() != nil {
			return "", parent.Err()
		}
		return "", ErrUnavailable
	}
	return out.String(), nil
}

// boundedBuffer has only a capped Write, so os/exec cannot bypass the cap
// through an io.ReaderFrom fast path.
type boundedBuffer struct {
	data     []byte
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > maxScutilBytes {
		b.overflow = true
		return 0, errors.New("scutil output exceeds its bound")
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *boundedBuffer) String() string { return string(b.data) }
