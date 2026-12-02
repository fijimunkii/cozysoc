package attachment

import (
	"bytes"
	"context"
	"errors"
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
		values, err := parseDictionary(out)
		if errors.Is(err, errNoKey) {
			continue // removed since the list; it no longer claims anything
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
	values, err := parseDictionary(out)
	if errors.Is(err, errNoKey) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return linkActiveFrom(values)
}

// runScutil runs the system scutil with one fixed, validated command on
// standard input: no shell, a fixed environment, and bounded time and output.
func runScutil(ctx context.Context, command string) (string, error) {
	if strings.ContainsAny(command, "\n\r\x00") {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, scutilTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, scutilPath)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(command + "\nquit\n")
	var out boundedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil || out.overflow {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrUnavailable
	}
	return out.String(), nil
}

type boundedBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxScutilBytes {
		b.overflow = true
		return 0, errors.New("scutil output exceeds its bound")
	}
	return b.Buffer.Write(p)
}
