package macoslab

import (
	"strings"
	"testing"
)

func TestCheckEchoPacing(t *testing.T) {
	const s = 1000000
	echo := func(seq int, at int64) peerEvent { return peerEvent{Event: "echo", Seq: seq, Bytes: 40, AtUS: at} }
	arp := func(at int64) peerEvent { return peerEvent{Event: "arp", AtUS: at} }
	tests := map[string]struct {
		events []peerEvent
		burst  int // sequence number reported as a burst, 0 for none
	}{
		"paced, warm neighbor cache":          {events: []peerEvent{echo(1, 10*s), echo(2, 11*s), echo(3, 12*s)}},
		"capture jitter inside the allowance": {events: []peerEvent{echo(1, 10*s), echo(2, 10*s+960000)}},
		// The first request waited 120 ms for the ARP reply, so the wire gap is 880 ms
		// although the send calls were one second apart.
		"first request held for a slow ARP reply":       {events: []peerEvent{arp(10 * s), echo(1, 10*s+120000), echo(2, 11*s), echo(3, 12*s)}},
		"only the earliest ARP request bounds the send": {events: []peerEvent{arp(10 * s), arp(10*s + 100000), echo(1, 10*s+120000), echo(2, 11*s)}},
		"warm cache, requests 900 ms apart":             {events: []peerEvent{echo(1, 10*s), echo(2, 10*s+900000)}, burst: 2},
		"back-to-back requests":                         {events: []peerEvent{echo(1, 10*s), echo(2, 10*s+200), echo(3, 10*s+400)}, burst: 2},
		"back-to-back requests after ARP":               {events: []peerEvent{arp(10 * s), echo(1, 10*s+3000), echo(2, 10*s+3200)}, burst: 2},
		"burst late in the sample":                      {events: []peerEvent{echo(1, 10*s), echo(2, 11*s), echo(3, 11*s+500000)}, burst: 3},
		// An ARP request bounds only the next echo; it does not excuse later spacing.
		"ARP allowance does not carry forward":      {events: []peerEvent{arp(10 * s), echo(1, 10*s+120000), echo(2, 11*s), echo(3, 11*s+880000)}, burst: 3},
		"ARP after an echo does not move that echo": {events: []peerEvent{echo(1, 10*s), arp(10*s + 400000), echo(2, 10*s+900000)}, burst: 2},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := checkEchoPacing(tc.events)
			if tc.burst == 0 {
				if err != nil {
					t.Fatalf("paced requests reported as a burst: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "echo "+string(rune('0'+tc.burst))+" ") {
				t.Fatalf("error = %v; want a burst at echo %d", err, tc.burst)
			}
		})
	}
}
