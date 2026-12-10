package main

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

type recordedName struct {
	scope, device string
	address       netip.Addr
	name          string
}

type askedCall struct {
	device netip.Addr
	source netip.Addr
}

func askFixture(t *testing.T) (*deviceNameQuestions, *[]askedCall, *[]recordedName, *time.Time, *bool) {
	t.Helper()
	now := time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)
	on := true
	at := bonjourListening{scopeID: "scope.home", iface: 11, ifaceName: "en0", prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}}
	var calls []askedCall
	var got []recordedName
	devices := []routerNameDevice{
		{ID: "device.phone", Addresses: []routerNameAddress{{Address: "192.168.1.220", SeenAt: now.Add(-time.Minute)}}},
		{ID: "device.mac", Addresses: []routerNameAddress{{Address: "192.168.1.218", SeenAt: now}}},
		{ID: "device.gone", Addresses: []routerNameAddress{{Address: "192.168.1.226", SeenAt: now.Add(-time.Hour)}}},
		{ID: "device.away", Addresses: []routerNameAddress{{Address: "10.0.0.5", SeenAt: now}}},
		{ID: "device.quiet", Addresses: []routerNameAddress{{Address: "192.168.1.207", SeenAt: now.Add(-2 * time.Minute)}}},
	}
	q := &deviceNameQuestions{deps: deviceAskDeps{
		Where: func(context.Context) (bonjourListening, bool) { return at, on },
		Devices: func(context.Context) (string, []routerNameDevice, error) {
			return "scope.home", devices, nil
		},
		Source: func(int, []netip.Prefix) (netip.Addr, bool) { return netip.MustParseAddr("192.168.1.218"), true },
		Ask: func(ctx context.Context, source netip.Addr, index int, device netip.Addr, guard func(context.Context) error) (bool, string, error) {
			if err := guard(ctx); err != nil {
				return false, "", err
			}
			calls = append(calls, askedCall{device: device, source: source})
			if device == netip.MustParseAddr("192.168.1.220") {
				return true, "Harrison-Powerss-iPhone", nil
			}
			return true, "", nil
		},
		Record: func(_ context.Context, scope, device string, address netip.Addr, name string) (bool, error) {
			got = append(got, recordedName{scope: scope, device: device, address: address, name: name})
			return true, nil
		},
		Now: func() time.Time { return now },
	}}
	return q, &calls, &got, &now, &on
}

func TestDeviceQuestionsAskEachVisibleDeviceOnceADay(t *testing.T) {
	q, calls, got, now, _ := askFixture(t)
	ctx := context.Background()
	q.round(ctx)
	// This Mac, a device not seen for an hour, and an address outside the
	// enrolled network are never asked.
	if len(*calls) != 2 || (*calls)[0].device != netip.MustParseAddr("192.168.1.220") || (*calls)[1].device != netip.MustParseAddr("192.168.1.207") {
		t.Fatalf("asked %+v", *calls)
	}
	if (*calls)[0].source != netip.MustParseAddr("192.168.1.218") {
		t.Fatalf("source %v", (*calls)[0].source)
	}
	if len(*got) != 1 || (*got)[0].device != "device.phone" || (*got)[0].name != "Harrison-Powerss-iPhone" {
		t.Fatalf("recorded %+v", *got)
	}
	*now = now.Add(23 * time.Hour)
	q.round(ctx)
	if len(*calls) != 2 {
		t.Fatalf("asked again within a day: %+v", *calls)
	}
}

func TestDeviceQuestionsStopWhenNamesAreOff(t *testing.T) {
	q, calls, got, _, on := askFixture(t)
	*on = false
	q.round(context.Background())
	if len(*calls) != 0 || len(*got) != 0 {
		t.Fatalf("asked %+v recorded %+v", *calls, *got)
	}
	// Turned off between the round's start and a question: the guard stops it.
	*on = true
	inner := q.deps.Where
	n := 0
	q.deps.Where = func(ctx context.Context) (bonjourListening, bool) {
		n++
		at, ok := inner(ctx)
		return at, ok && n == 1
	}
	q.round(context.Background())
	if len(*calls) != 0 || len(*got) != 0 {
		t.Fatalf("asked %+v recorded %+v after names turned off", *calls, *got)
	}
}

func TestDeviceQuestionsAreBoundedPerRound(t *testing.T) {
	q, calls, _, now, _ := askFixture(t)
	var many []routerNameDevice
	for i := 0; i < 20; i++ {
		many = append(many, routerNameDevice{ID: "device." + string(rune('a'+i)),
			Addresses: []routerNameAddress{{Address: netip.AddrFrom4([4]byte{192, 168, 1, byte(100 + i)}).String(), SeenAt: *now}}})
	}
	q.deps.Devices = func(context.Context) (string, []routerNameDevice, error) { return "scope.home", many, nil }
	q.round(context.Background())
	if len(*calls) != deviceAskPerRound {
		t.Fatalf("asked %d in one round", len(*calls))
	}
}

func TestDeviceQuestionsEndTheRoundWhenNamesTurnOff(t *testing.T) {
	q, calls, _, _, on := askFixture(t)
	inner := q.deps.Ask
	q.deps.Ask = func(ctx context.Context, source netip.Addr, index int, device netip.Addr, guard func(context.Context) error) (bool, string, error) {
		sent, name, err := inner(ctx, source, index, device, guard)
		*on = false // turned off after the first question
		return sent, name, err
	}
	where := 0
	inner2 := q.deps.Where
	q.deps.Where = func(ctx context.Context) (bonjourListening, bool) { where++; return inner2(ctx) }
	q.round(context.Background())
	if len(*calls) != 1 {
		t.Fatalf("asked %d after names turned off", len(*calls))
	}
	if where > 4 {
		t.Fatalf("kept checking after the round should have ended: %d", where)
	}
}
