package bonjournames

import (
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func reply(t *testing.T, q Question, mutate func(*dnsmessage.Message)) []byte {
	t.Helper()
	owner := dnsmessage.MustNewName(q.owner)
	m := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: q.id, Response: true, Authoritative: true},
		Questions: []dnsmessage.Question{{Name: owner, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}},
		Answers: []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: owner, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, TTL: 10},
			Body: &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("Harrison-Powerss-iPhone.local.")}}},
	}
	if mutate != nil {
		mutate(&m)
	}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestQuestionAsksTheDeviceAboutItsOwnAddress(t *testing.T) {
	device := netip.MustParseAddr("192.168.1.220")
	q, err := NewQuestion(device, 0x4242)
	if err != nil {
		t.Fatal(err)
	}
	if q.Endpoint() != netip.MustParseAddrPort("192.168.1.220:5353") {
		t.Fatalf("endpoint %v", q.Endpoint())
	}
	var m dnsmessage.Message
	if err := m.Unpack(q.Bytes()); err != nil || m.Header.RecursionDesired || m.Header.Response || len(m.Questions) != 1 ||
		m.Questions[0].Name.String() != "220.1.168.192.in-addr.arpa." || m.Questions[0].Type != dnsmessage.TypePTR {
		t.Fatalf("question %+v %v", m, err)
	}
	for _, bad := range []string{"0.0.0.0", "224.0.0.251", "127.0.0.1", "255.255.255.255", "fe80::1"} {
		if _, err := NewQuestion(netip.MustParseAddr(bad), 1); err == nil {
			t.Fatalf("asked %s", bad)
		}
	}
}

func TestMatchKeepsOnlyTheDevicesOwnReadableName(t *testing.T) {
	device := netip.MustParseAddr("192.168.1.220")
	q, _ := NewQuestion(device, 0x4242)
	from := q.Endpoint()
	name, answered, err := q.Match(from, reply(t, q, nil))
	if err != nil || !answered || name != "Harrison-Powerss-iPhone" {
		t.Fatalf("got %q %v %v", name, answered, err)
	}
	spaced := reply(t, q, func(m *dnsmessage.Message) {
		m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("Meross Smart Plug-2.local.")}
	})
	if name, answered, err := q.Match(from, spaced); err != nil || !answered || name != "Meross Smart Plug-2" {
		t.Fatalf("spaced %q %v %v", name, answered, err)
	}
	// Not this question's reply.
	for label, c := range map[string]struct {
		peer   netip.AddrPort
		packet []byte
	}{
		"other address": {netip.MustParseAddrPort("192.168.1.221:5353"), reply(t, q, nil)},
		"other port":    {netip.MustParseAddrPort("192.168.1.220:53"), reply(t, q, nil)},
		"other id":      {from, reply(t, q, func(m *dnsmessage.Message) { m.Header.ID++ })},
		"a question":    {from, reply(t, q, func(m *dnsmessage.Message) { m.Header.Response = false })},
		"truncated":     {from, reply(t, q, func(m *dnsmessage.Message) { m.Header.Truncated = true })},
		"other question": {from, reply(t, q, func(m *dnsmessage.Message) {
			m.Questions[0].Name = dnsmessage.MustNewName("221.1.168.192.in-addr.arpa.")
		})},
		"no question": {from, reply(t, q, func(m *dnsmessage.Message) { m.Questions = nil })},
		"short":       {from, []byte{1, 2, 3}},
	} {
		if _, _, err := q.Match(c.peer, c.packet); err == nil {
			t.Fatalf("%s matched", label)
		}
	}
	// This question's reply, without a name to keep.
	for label, mutate := range map[string]func(*dnsmessage.Message){
		"error":       func(m *dnsmessage.Message) { m.Header.RCode = dnsmessage.RCodeNameError },
		"no answer":   func(m *dnsmessage.Message) { m.Answers = nil },
		"two answers": func(m *dnsmessage.Message) { m.Answers = append(m.Answers, m.Answers[0]) },
		"not local": func(m *dnsmessage.Message) {
			m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("phone.example.")}
		},
		"two labels": func(m *dnsmessage.Message) {
			m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("a.b.local.")}
		},
		"the address": func(m *dnsmessage.Message) {
			m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("192-168-1-220.local.")}
		},
		"a uuid": func(m *dnsmessage.Message) {
			m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("4107e9b7-c3c7-4d3b-8707-f58a5ea39eef.local.")}
		},
		"control": func(m *dnsmessage.Message) {
			m.Answers[0].Body = &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("bad\x07name.local.")}
		},
		"other owner": func(m *dnsmessage.Message) {
			m.Answers[0].Header.Name = dnsmessage.MustNewName("221.1.168.192.in-addr.arpa.")
		},
	} {
		name, answered, err := q.Match(from, reply(t, q, mutate))
		if err != nil || answered || name != "" {
			t.Fatalf("%s: %q %v %v", label, name, answered, err)
		}
	}
}
