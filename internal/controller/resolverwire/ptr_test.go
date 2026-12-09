package resolverwire

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

var router = netip.MustParseAddrPort("192.168.1.1:53")

func ptrQuery(t testing.TB) PTRQuery {
	t.Helper()
	q, err := NewPTRQuery(router, netip.MustParseAddr("192.168.1.161"), 4321)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func ptrReply(q PTRQuery, answers ...dnsmessage.Resource) dnsmessage.Message {
	return dnsmessage.Message{Header: dnsmessage.Header{ID: q.id, Response: true, RecursionDesired: true, RecursionAvailable: true},
		Questions: []dnsmessage.Question{{Name: name(q.name), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}}, Answers: answers}
}

func ptrRR(owner, target string) dnsmessage.Resource {
	return rr(owner, &dnsmessage.PTRResource{PTR: name(target)})
}

func TestPTRQueryShape(t *testing.T) {
	q := ptrQuery(t)
	var m dnsmessage.Message
	if err := m.Unpack(q.Bytes()); err != nil {
		t.Fatal(err)
	}
	if len(m.Questions) != 1 || m.Questions[0].Name.String() != "161.1.168.192.in-addr.arpa." || m.Questions[0].Type != dnsmessage.TypePTR ||
		m.Questions[0].Class != dnsmessage.ClassINET || !m.RecursionDesired || m.Response || m.ID != 4321 || len(m.Additionals) != 0 {
		t.Fatalf("unexpected question: %+v", m)
	}
	for _, bad := range []struct {
		endpoint string
		address  string
	}{
		{"192.168.1.1:5353", "192.168.1.5"},
		{"[fe80::1]:53", "192.168.1.5"},
		{"224.0.0.251:53", "192.168.1.5"},
		{"0.0.0.0:53", "192.168.1.5"},
		{"127.0.0.1:53", "192.168.1.5"},
		{"192.168.1.1:53", "fd00::5"},
		{"192.168.1.1:53", "0.0.0.0"},
		{"192.168.1.1:53", "239.1.1.1"},
		{"192.168.1.1:53", "255.255.255.255"},
		{"192.168.1.1:53", "127.0.0.1"},
	} {
		if _, err := NewPTRQuery(netip.MustParseAddrPort(bad.endpoint), netip.MustParseAddr(bad.address), 1); err == nil {
			t.Errorf("accepted %s for %s", bad.address, bad.endpoint)
		}
	}
}

func TestMatchPTROutcomes(t *testing.T) {
	q := ptrQuery(t)
	owner := q.name
	cases := []struct {
		name    string
		message func() dnsmessage.Message
		outcome PTROutcome
		label   string
	}{
		{"name", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, "Living-Room.lan.")) }, PTRName, "Living-Room"},
		{"bare name", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, "invisible_display.")) }, PTRName, "invisible_display"},
		{"uppercase owner", func() dnsmessage.Message {
			return ptrReply(q, ptrRR("161.1.168.192.IN-ADDR.ARPA.", "printer.home."))
		}, PTRName, "printer"},
		{"nxdomain", func() dnsmessage.Message {
			m := ptrReply(q)
			m.RCode = dnsmessage.RCodeNameError
			return m
		}, PTRNoName, ""},
		{"nodata", func() dnsmessage.Message { return ptrReply(q) }, PTRNoName, ""},
		{"unrelated answer only", func() dnsmessage.Message {
			return ptrReply(q, ptrRR("5.1.168.192.in-addr.arpa.", "other."))
		}, PTRNoName, ""},
		{"servfail", func() dnsmessage.Message {
			m := ptrReply(q, ptrRR(owner, "x."))
			m.RCode = dnsmessage.RCodeServerFailure
			return m
		}, PTRNoAnswer, ""},
		{"refused", func() dnsmessage.Message {
			m := ptrReply(q)
			m.RCode = dnsmessage.RCodeRefused
			return m
		}, PTRNoAnswer, ""},
		{"two names", func() dnsmessage.Message {
			return ptrReply(q, ptrRR(owner, "a."), ptrRR(owner, "b."))
		}, PTRNoAnswer, ""},
		{"classless alias", func() dnsmessage.Message {
			return ptrReply(q, alias(owner, "161.128/25.1.168.192.in-addr.arpa."), ptrRR("161.128/25.1.168.192.in-addr.arpa.", "x."))
		}, PTRNoAnswer, ""},
		{"truncated", func() dnsmessage.Message {
			m := ptrReply(q, ptrRR(owner, "x."))
			m.Truncated = true
			return m
		}, PTRNoAnswer, ""},
		{"synthesized dashes", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, "ip-192-168-1-161.lan.")) }, PTRNoName, ""},
		{"synthesized reversed", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, "161_1_168_192.")) }, PTRNoName, ""},
		{"localhost", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, "LocalHost.")) }, PTRNoName, ""},
		{"root target", func() dnsmessage.Message { return ptrReply(q, ptrRR(owner, ".")) }, PTRNoAnswer, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outcome, label, err := q.MatchPTR(router, pack(t, c.message()))
			if err != nil || outcome != c.outcome || label != c.label {
				t.Fatalf("got %v %q %v, want %v %q", outcome, label, err, c.outcome, c.label)
			}
		})
	}
}

func TestMatchPTRRejectsLabelsOutsideTheCharset(t *testing.T) {
	q := ptrQuery(t)
	for _, label := range []string{"has space", "émoji", "semi;colon", "<script>", string(make([]byte, 64))} {
		m := ptrReply(q, ptrRR(q.name, "placeholder."))
		packet := pack(t, m)
		// Replace the target's single label with raw bytes the name
		// constructor would refuse.
		raw := []byte(label)
		target := []byte{byte(len(raw))}
		target = append(target, raw...)
		target = append(target, 0)
		at := len(packet) - len("placeholder") - 2
		rebuilt := append(append([]byte(nil), packet[:at]...), target...)
		binary.BigEndian.PutUint16(rebuilt[at-2:], uint16(len(target)))
		if len(raw) > 63 {
			// A 64-byte label is not a label at all; the reply is malformed.
			if _, _, err := q.MatchPTR(router, rebuilt); err == nil {
				t.Errorf("accepted a 64-byte label")
			}
			continue
		}
		outcome, got, err := q.MatchPTR(router, rebuilt)
		if err != nil || outcome != PTRNoName || got != "" {
			t.Errorf("label %q: got %v %q %v", label, outcome, got, err)
		}
	}
}

func TestMatchPTRIgnoresUnmatchedDatagrams(t *testing.T) {
	q := ptrQuery(t)
	good := pack(t, ptrReply(q, ptrRR(q.name, "tv.")))
	mutate := func(f func([]byte) []byte) []byte { return f(append([]byte(nil), good...)) }
	cases := map[string]struct {
		peer   netip.AddrPort
		packet []byte
	}{
		"other peer":  {netip.MustParseAddrPort("192.168.1.2:53"), good},
		"other port":  {netip.MustParseAddrPort("192.168.1.1:5353"), good},
		"other id":    {router, mutate(func(b []byte) []byte { b[1] ^= 1; return b })},
		"query bit":   {router, mutate(func(b []byte) []byte { b[2] &^= 0x80; return b })},
		"opcode":      {router, mutate(func(b []byte) []byte { b[2] |= 0x08; return b })},
		"no rd echo":  {router, mutate(func(b []byte) []byte { b[2] &^= 0x01; return b })},
		"z bit":       {router, mutate(func(b []byte) []byte { b[3] |= 0x40; return b })},
		"trailing":    {router, append(append([]byte(nil), good...), 0)},
		"short":       {router, good[:11]},
		"cut record":  {router, good[:len(good)-1]},
		"other type":  {router, mutate(func(b []byte) []byte { b[12+len(q.name)+1] = 0; b[12+len(q.name)+2] = 1; return b })},
		"other qname": {router, pack(t, ptrReply(PTRQuery{name: "5.1.168.192.in-addr.arpa.", id: q.id}, ptrRR("5.1.168.192.in-addr.arpa.", "tv.")))},
	}
	for label, c := range cases {
		if _, _, err := q.MatchPTR(c.peer, c.packet); err == nil {
			t.Errorf("%s: matched", label)
		}
	}
	oversized := make([]byte, MaxReplyBytes+1)
	copy(oversized, good)
	if _, _, err := q.MatchPTR(router, oversized); err == nil {
		t.Error("matched an oversized datagram")
	}
}

func TestMatchPTRRejectsMalformedPTRData(t *testing.T) {
	q := ptrQuery(t)
	packet := pack(t, ptrReply(q, ptrRR(q.name, "tv.")))
	// Claim one more byte of RDATA than the name occupies.
	bad := append(append([]byte(nil), packet...), 0)
	at := len(packet) - len("tv") - 4
	binary.BigEndian.PutUint16(bad[at:], binary.BigEndian.Uint16(bad[at:])+1)
	if _, _, err := q.MatchPTR(router, bad); err == nil {
		t.Fatal("accepted PTR data longer than its name")
	}
}

func TestHostLabel(t *testing.T) {
	for _, ok := range []string{"a", "Living-Room", "US001779", "x_y", "abcdefghijabcdefghijabcdefghijabcdefghijabcdefghijabcdefghij123"} {
		if !HostLabel(ok) {
			t.Errorf("rejected %q", ok)
		}
	}
	for _, bad := range []string{"", "localhost", "a.b", "a b", "ü", "abcdefghijabcdefghijabcdefghijabcdefghijabcdefghijabcdefghij1234"} {
		if HostLabel(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMatchPTRCompressionAroundTheTarget(t *testing.T) {
	q := ptrQuery(t)
	// An additional A record whose owner is the PTR target, compressed to
	// point at the target's labels, is a valid reply.
	m := ptrReply(q, ptrRR(q.name, "tv.lan."))
	m.Additionals = []dnsmessage.Resource{rr("tv.lan.", &dnsmessage.AResource{A: [4]byte{192, 168, 1, 161}})}
	outcome, label, err := q.MatchPTR(router, pack(t, m))
	if err != nil || outcome != PTRName || label != "tv" {
		t.Fatalf("compressed additional: %v %q %v", outcome, label, err)
	}
	// A target whose suffix expands past 255 bytes is malformed even though
	// its first label is fine.
	long := "tv."
	for i := 0; i < 5; i++ {
		long += strings.Repeat("x", 60) + "."
	}
	if _, err := dnsmessage.NewName(long); err == nil {
		t.Fatal("test name should be too long for the encoder")
	}
	good := pack(t, ptrReply(q, ptrRR(q.name, "tv.lan.")))
	// Rewrite the target's suffix ("lan") into one long label chain by hand.
	at := len(good) - len("tv.lan.") - 1
	target := []byte{2, 't', 'v'}
	for i := 0; i < 5; i++ {
		target = append(target, 60)
		target = append(target, []byte(strings.Repeat("x", 60))...)
	}
	target = append(target, 0)
	bad := append(append([]byte(nil), good[:at]...), target...)
	binary.BigEndian.PutUint16(bad[at-2:], uint16(len(target)))
	if len(bad) <= MaxReplyBytes {
		if _, _, err := q.MatchPTR(router, bad); err == nil {
			t.Fatal("accepted a target longer than 255 bytes")
		}
	}
}

func TestMatchPTRRejectsAMalformedRecordElsewhere(t *testing.T) {
	q := ptrQuery(t)
	m := ptrReply(q, ptrRR(q.name, "tv."))
	m.Authorities = []dnsmessage.Resource{rr("in-addr.arpa.", &dnsmessage.NSResource{NS: name("ns.example.")})}
	good := pack(t, m)
	if outcome, _, err := q.MatchPTR(router, good); err != nil || outcome != PTRName {
		t.Fatalf("valid reply with an authority record: %v %v", outcome, err)
	}
	// Replace the NS target with a chain of labels that expands past 255
	// bytes, framed exactly.
	target := []byte{}
	for i := 0; i < 5; i++ {
		target = append(target, 60)
		target = append(target, []byte(strings.Repeat("y", 60))...)
	}
	target = append(target, 0)
	at := len(good) - len("ns.example.") - 1
	bad := append(append([]byte(nil), good[:at]...), target...)
	binary.BigEndian.PutUint16(bad[at-2:], uint16(len(target)))
	if _, _, err := q.MatchPTR(router, bad); err == nil {
		t.Fatal("a reply with an over-long authority name supplied a name")
	}
}

func TestMatchPTRDottedRestatementAndUnexpectedTypes(t *testing.T) {
	q := ptrQuery(t)
	for _, target := range []string{"192.168.1.161.lan.", "161.1.168.192.in-addr.arpa."} {
		if outcome, label, err := q.MatchPTR(router, pack(t, ptrReply(q, ptrRR(q.name, target)))); err != nil || outcome != PTRNoName || label != "" {
			t.Errorf("%s: %v %q %v", target, outcome, label, err)
		}
	}
	m := ptrReply(q, ptrRR(q.name, "tv."))
	m.Additionals = []dnsmessage.Resource{rr("tv.", &dnsmessage.MXResource{Pref: 1, MX: name("mail.")})}
	if _, _, err := q.MatchPTR(router, pack(t, m)); err == nil {
		t.Fatal("accepted a reverse-lookup reply carrying an MX record")
	}
}

func TestRestatementsStandAlone(t *testing.T) {
	five := netip.MustParseAddr("192.168.1.5")
	if restatesAddress("cam-192-168-1-50", five) {
		t.Fatal("a longer address restated a shorter one")
	}
	for _, label := range []string{"ip-192-168-1-5", "192-168-1-5", "host_5_1_168_192_lan"} {
		if !restatesAddress(label, five) {
			t.Errorf("%s does not restate", label)
		}
	}
	q := ptrQuery(t)
	packet := pack(t, ptrReply(q, ptrRR(q.name, "192.168.1.161.lan.")))
	// Give the suffix a byte outside printable ASCII.
	at := len(packet) - len("lan.") - 1 + 1
	packet[at] = 0xc3
	if outcome, label, err := q.MatchPTR(router, packet); err != nil || outcome != PTRNoName || label != "" {
		t.Fatalf("dotted restatement with a non-ASCII suffix: %v %q %v", outcome, label, err)
	}
}
