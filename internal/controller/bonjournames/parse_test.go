package bonjournames

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

var plug = netip.MustParseAddr("192.168.1.171")

func announce(t *testing.T, h dnsmessage.Header, answers, additionals []dnsmessage.Resource) []byte {
	t.Helper()
	b, err := (&dnsmessage.Message{Header: h, Answers: answers, Additionals: additionals}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func a(name string, ip string) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: netip.MustParseAddr(ip).As4()}}
}

func ptr(name, target string) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Class: dnsmessage.ClassINET}, Body: &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName(target)}}
}

func TestOwnNamesKeepsOnlyWhatADeviceSaysAboutItself(t *testing.T) {
	response := dnsmessage.Header{Response: true, Authoritative: true}
	packet := announce(t, response,
		[]dnsmessage.Resource{ptr("_hap._tcp.local.", "MSS110-6703._hap._tcp.local."), a("Meross Smart Plug-2.local.", "192.168.1.171")},
		[]dnsmessage.Resource{a("Meross Smart Plug-2.local.", "192.168.1.171"), a("Kitchen Router.local.", "192.168.1.1"), a("other.example.", "192.168.1.171")})
	if got := OwnNames(packet, plug); !reflect.DeepEqual(got, []string{"Meross Smart Plug-2"}) {
		t.Fatalf("got %q", got)
	}
	// The same packet from another address names nothing it may claim.
	if got := OwnNames(packet, netip.MustParseAddr("192.168.1.50")); len(got) != 0 {
		t.Fatalf("another sender named %q", got)
	}
}

func TestOwnNamesRefusesQueriesMalformedAndUnreadableNames(t *testing.T) {
	query := announce(t, dnsmessage.Header{}, []dnsmessage.Resource{a("Plug.local.", "192.168.1.171")}, nil)
	if got := OwnNames(query, plug); len(got) != 0 {
		t.Fatalf("a query named %q", got)
	}
	response := dnsmessage.Header{Response: true}
	for _, owner := range []string{"a.b.local.", "192-168-1-171.local.", "localhost.local.", "   .local.", "4107e9b7-c3c7-4d3b-8707-f58a5ea39eef.local."} {
		if got := OwnNames(announce(t, response, []dnsmessage.Resource{a(owner, "192.168.1.171")}, nil), plug); len(got) != 0 {
			t.Errorf("%s named %q", owner, got)
		}
	}
	good := announce(t, response, []dnsmessage.Resource{a("Plug.local.", "192.168.1.171")}, nil)
	if got := OwnNames(good[:len(good)-1], plug); len(got) != 0 {
		t.Fatalf("a cut datagram named %q", got)
	}
	if got := OwnNames(append(good, make([]byte, MaxDatagramBytes)...), plug); len(got) != 0 {
		t.Fatal("an oversized datagram was read")
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"Meross Smart Plug", "Harrison’s iPhone", "Ünïcode-Name", strings.Repeat("x", 63)} {
		if !ValidName(ok) {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", " ", "tab\there", "nul\x00", "rtl‮override", "back\\slash", strings.Repeat("x", 64), "\xff"} {
		if ValidName(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
