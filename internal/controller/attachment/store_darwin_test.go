package attachment

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
)

// TestSystemReaderReadsThisMac exercises the real dynamic store and routing
// socket. Hosted runners may have no IPv4 router; then it only checks that the
// reader fails with one of its documented errors.
func TestSystemReaderReadsThisMac(t *testing.T) {
	services, err := (scutilStore{run: runScutil}).IPv4Services(context.Background())
	if err != nil {
		t.Fatalf("IPv4Services: %v", err)
	}
	for _, s := range services {
		if s.Signature == "" || s.InterfaceName == "" {
			continue
		}
		iface, err := net.InterfaceByName(s.InterfaceName)
		if err != nil {
			continue
		}
		var prefixes []netip.Prefix
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if p, ok := netip.AddrFromSlice(n.IP); ok && p.Unmap().Is4() {
					ones, _ := n.Mask.Size()
					prefixes = append(prefixes, netip.PrefixFrom(p.Unmap(), ones).Masked())
				}
			}
		}
		e, err := NewSystemReader().Read(context.Background(), Interface{Name: s.InterfaceName, Index: iface.Index, Prefixes: prefixes})
		switch {
		case err == nil:
			if !e.Router.IsPrivate() || len(e.MAC) != 6 {
				t.Fatalf("matched evidence is malformed: %v", e.Router)
			}
			t.Logf("matched a router on %s", s.InterfaceName)
		case errors.Is(err, ErrMismatch), errors.Is(err, ErrAmbiguous), errors.Is(err, ErrNotAttached), errors.Is(err, ErrUnavailable):
			t.Logf("%s: %v", s.InterfaceName, err)
		default:
			t.Fatalf("%s: undocumented error %v", s.InterfaceName, err)
		}
	}
}

func TestScutilOutputIsCappedEvenThroughCopy(t *testing.T) {
	var b boundedBuffer
	if _, ok := any(&b).(io.ReaderFrom); ok {
		t.Fatal("boundedBuffer must not offer a ReadFrom fast path")
	}
	if _, err := b.Write(make([]byte, maxScutilBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte{1}); err == nil || !b.overflow {
		t.Fatal("write past the cap was accepted")
	}
}
