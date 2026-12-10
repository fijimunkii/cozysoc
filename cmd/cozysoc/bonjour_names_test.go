package main

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/bonjournames"
	"golang.org/x/net/dns/dnsmessage"
)

func announcement(t *testing.T, host, ip string) []byte {
	t.Helper()
	b, err := (&dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}, Answers: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(host + ".local."), Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.AResource{A: netip.MustParseAddr(ip).As4()},
	}}}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type recorded struct {
	scope, device, name string
	address             netip.Addr
}

func bonjourFixture(t *testing.T) (*bonjourNames, *[]recorded, *int, *time.Time, bonjourListening) {
	t.Helper()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var got []recorded
	reads := 0
	at := bonjourListening{scopeID: "scope.home", iface: 11, ifaceName: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}}
	b := &bonjourNames{deps: bonjourNameDeps{
		Devices: func(context.Context) (string, []routerNameDevice, error) {
			reads++
			return "scope.home", []routerNameDevice{
				{ID: "device.plug", Addresses: []routerNameAddress{{"192.168.1.171", now.Add(-time.Minute)}}},
				{ID: "device.old", Addresses: []routerNameAddress{{"192.168.1.171", now.Add(-time.Hour)}}},
				{ID: "device.away", Addresses: []routerNameAddress{{"192.168.1.99", now.Add(-time.Hour)}}},
			}, nil
		},
		Record: func(_ context.Context, scope, device string, address netip.Addr, name string) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, recorded{scope, device, name, address})
			return true, nil
		},
		Now: func() time.Time { return now },
	}}
	b.deps.Where = func(context.Context) (bonjourListening, bool) { return at, true }
	return b, &got, &reads, &now, at
}

func TestBonjourNamesGoToTheDeviceHoldingTheAddressNow(t *testing.T) {
	b, got, reads, now, at := bonjourFixture(t)
	ctx := context.Background()
	b.heard(ctx, at, bonjournames.Datagram{Source: netip.MustParseAddr("192.168.1.171"), InterfaceIndex: 11, Data: announcement(t, "Meross Smart Plug-2", "192.168.1.171")})
	if len(*got) != 1 || (*got)[0] != (recorded{"scope.home", "device.plug", "Meross Smart Plug-2", netip.MustParseAddr("192.168.1.171")}) {
		t.Fatalf("recorded %+v", *got)
	}
	// The same name again soon is not written again, and the device list is reused.
	*now = now.Add(time.Minute / 2)
	b.heard(ctx, at, bonjournames.Datagram{Source: netip.MustParseAddr("192.168.1.171"), InterfaceIndex: 11, Data: announcement(t, "Meross Smart Plug-2", "192.168.1.171")})
	if len(*got) != 1 || *reads != 1 {
		t.Fatalf("recorded %d, device reads %d", len(*got), *reads)
	}
	for _, d := range []bonjournames.Datagram{
		{Source: netip.MustParseAddr("192.168.1.99"), InterfaceIndex: 11, Data: announcement(t, "Away", "192.168.1.99")},    // not seen recently there
		{Source: netip.MustParseAddr("192.168.2.5"), InterfaceIndex: 11, Data: announcement(t, "Elsewhere", "192.168.2.5")}, // outside the network
		{Source: netip.MustParseAddr("192.168.1.171"), InterfaceIndex: 12, Data: announcement(t, "Other", "192.168.1.171")}, // another interface
		{Source: netip.MustParseAddr("192.168.1.171"), InterfaceIndex: 11, Data: announcement(t, "Spoof", "192.168.1.172")}, // names another address
	} {
		b.heard(ctx, at, d)
	}
	if len(*got) != 1 {
		t.Fatalf("recorded %+v", *got)
	}
}

func TestBonjourListenerFollowsDeviceWatchAndTheSetting(t *testing.T) {
	b, _, _, _, at := bonjourFixture(t)
	var mu sync.Mutex
	on := true
	listening := 0
	started := make(chan struct{}, 4)
	stopped := make(chan struct{}, 4)
	b.deps.Where = func(context.Context) (bonjourListening, bool) { mu.Lock(); defer mu.Unlock(); return at, on }
	b.deps.Listen = func(ctx context.Context, index int, _ func(bonjournames.Datagram)) error {
		if index != 11 {
			t.Errorf("listened on %d", index)
		}
		mu.Lock()
		listening++
		mu.Unlock()
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); b.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the listener did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("the listener was not stopped")
	}
	mu.Lock()
	defer mu.Unlock()
	if listening != 1 {
		t.Fatalf("listened %d times", listening)
	}
}

func TestBonjourListenerDoesNotStartWhenOff(t *testing.T) {
	b, _, _, _, _ := bonjourFixture(t)
	b.deps.Where = func(context.Context) (bonjourListening, bool) { return bonjourListening{}, false }
	b.deps.Listen = func(context.Context, int, func(bonjournames.Datagram)) error {
		t.Error("listened while off")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	b.Run(ctx)
}

func TestBonjourNamesStopTheMomentNamesAreTurnedOff(t *testing.T) {
	b, got, _, _, at := bonjourFixture(t)
	b.deps.Where = func(context.Context) (bonjourListening, bool) { return bonjourListening{}, false }
	b.heard(context.Background(), at, bonjournames.Datagram{Source: netip.MustParseAddr("192.168.1.171"), InterfaceIndex: 11, Data: announcement(t, "Meross Smart Plug-2", "192.168.1.171")})
	if len(*got) != 0 {
		t.Fatalf("kept a name after names were turned off: %+v", *got)
	}
}

func TestBonjourNamesAreRateLimitedPerAddress(t *testing.T) {
	b, got, _, now, at := bonjourFixture(t)
	ctx := context.Background()
	src := netip.MustParseAddr("192.168.1.171")
	for i, name := range []string{"One", "Two", "Three"} {
		b.heard(ctx, at, bonjournames.Datagram{Source: src, InterfaceIndex: 11, Data: announcement(t, name, "192.168.1.171")})
		if i == 1 {
			*now = now.Add(bonjourRateLimit)
		}
	}
	if len(*got) != 2 || (*got)[0].name != "One" || (*got)[1].name != "Three" {
		t.Fatalf("recorded %+v", *got)
	}
}
