package attachment

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
)

const testSignature = "IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3"

var testMAC = net.HardwareAddr{0xa4, 0x2b, 0xb0, 0x01, 0x02, 0x03}

type fakeStore struct {
	services []Service
	active   bool
	err      error
	linkErr  error
}

func (f fakeStore) IPv4Services(context.Context) ([]Service, error) { return f.services, f.err }
func (f fakeStore) LinkActive(context.Context, string) (bool, error) {
	return f.active, f.linkErr
}

type fakeNeighbors struct {
	mac  net.HardwareAddr
	err  error
	seen *netip.Addr
}

func (f fakeNeighbors) Neighbor(_ context.Context, name string, index int, target netip.Addr) (net.HardwareAddr, error) {
	if f.seen != nil {
		*f.seen = target
	}
	if name != "en0" || index != 11 {
		return nil, errors.New("wrong interface")
	}
	return f.mac, f.err
}

func enrolled() Interface {
	return Interface{Name: "en0", Index: 11, Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}}
}

func service() Service {
	return Service{InterfaceName: "en0", ConfirmedInterfaceName: "en0", Router: netip.MustParseAddr("192.168.1.1"), Signature: testSignature}
}

func TestParseSignatureAcceptsOnlyTheExactShape(t *testing.T) {
	router, mac, err := ParseSignature(testSignature)
	if err != nil || router != netip.MustParseAddr("192.168.1.1") || mac.String() != testMAC.String() {
		t.Fatalf("ParseSignature = %v, %v, %v", router, mac, err)
	}
	if r, m, err := ParseSignature("IPv4.RouterHardwareAddress=A4:2B:B0:01:02:03;IPv4.Router=192.168.1.1"); err != nil || r != router || m.String() != testMAC.String() {
		t.Fatalf("reordered, uppercase signature = %v, %v, %v", r, m, err)
	}
	for _, bad := range []string{
		"",
		"IPv4.Router=192.168.1.1",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3;IPv6.Router=fe80::1",
		"IPv4.Router=192.168.1.1;IPv4.Router=192.168.1.2",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3:4",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:xyz",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=0:0:0:0:0:0",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=ff:ff:ff:ff:ff:ff",
		"IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=1:0:5e:0:0:1",
		"IPv4.Router=192.168.001.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3",
		"IPv4.Router=fe80::1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3",
		"IPv4.Router=;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3",
		" IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3",
	} {
		if _, _, err := ParseSignature(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestReadMatchesOnlyOneCurrentRouter(t *testing.T) {
	var seen netip.Addr
	r := Reader{Store: fakeStore{services: []Service{service(), {InterfaceName: "utun9", ConfirmedInterfaceName: "utun9"}, {Untrusted: true, Raw: "  InterfaceName : utun9\n  ServerAddress : vpn.example"}}, active: true}, Neighbors: fakeNeighbors{mac: testMAC, seen: &seen}}
	e, err := r.Read(context.Background(), enrolled())
	if err != nil || e.Router != netip.MustParseAddr("192.168.1.1") || e.MAC.String() != testMAC.String() || seen != e.Router {
		t.Fatalf("Read = %+v, %v (neighbor read for %v)", e, err, seen)
	}

	other := service()
	other.Signature = "IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:4"
	for name, tc := range map[string]struct {
		reader Reader
		iface  Interface
		want   error
	}{
		"no service":                               {Reader{Store: fakeStore{active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrNotAttached},
		"two services on the interface":            {Reader{Store: fakeStore{services: []Service{service(), service()}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrAmbiguous},
		"confirmed name differs":                   {Reader{Store: fakeStore{services: []Service{{InterfaceName: "en0", ConfirmedInterfaceName: "en1", Router: netip.MustParseAddr("192.168.1.1"), Signature: testSignature}}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrAmbiguous},
		"link down":                                {Reader{Store: fakeStore{services: []Service{service()}, active: false}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrNotAttached},
		"no signature":                             {Reader{Store: fakeStore{services: []Service{{InterfaceName: "en0", ConfirmedInterfaceName: "en0", Router: netip.MustParseAddr("192.168.1.1")}}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrUnavailable},
		"router field disagrees":                   {Reader{Store: fakeStore{services: []Service{{InterfaceName: "en0", ConfirmedInterfaceName: "en0", Router: netip.MustParseAddr("192.168.1.2"), Signature: testSignature}}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrAmbiguous},
		"router outside prefixes":                  {Reader{Store: fakeStore{services: []Service{service()}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, Interface{Name: "en0", Index: 11, Prefixes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}}, ErrMismatch},
		"neighbor MAC differs":                     {Reader{Store: fakeStore{services: []Service{other}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrMismatch},
		"no neighbor entry":                        {Reader{Store: fakeStore{services: []Service{service()}, active: true}, Neighbors: fakeNeighbors{err: checkroute.ErrMismatch}}, enrolled(), ErrMismatch},
		"neighbor unreadable":                      {Reader{Store: fakeStore{services: []Service{service()}, active: true}, Neighbors: fakeNeighbors{err: checkroute.ErrPermission}}, enrolled(), ErrUnavailable},
		"untrusted service mentions the interface": {Reader{Store: fakeStore{services: []Service{service(), {Untrusted: true, Raw: "  ServerAddress : x\n  InterfaceName : en0"}}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrAmbiguous},
		"store unavailable":                        {Reader{Store: fakeStore{err: ErrUnavailable}, Neighbors: fakeNeighbors{mac: testMAC}}, enrolled(), ErrUnavailable},
		"unsupported":                              {Reader{}, enrolled(), ErrUnsupported},
	} {
		if _, err := tc.reader.Read(context.Background(), tc.iface); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v; want %v", name, err, tc.want)
		}
	}
}

func TestReadRejectsAPublicRouter(t *testing.T) {
	s := service()
	s.Router = netip.MustParseAddr("100.64.0.1")
	s.Signature = "IPv4.Router=100.64.0.1;IPv4.RouterHardwareAddress=a4:2b:b0:1:2:3"
	r := Reader{Store: fakeStore{services: []Service{s}, active: true}, Neighbors: fakeNeighbors{mac: testMAC}}
	iface := Interface{Name: "en0", Index: 11, Prefixes: []netip.Prefix{netip.MustParsePrefix("100.64.0.0/24")}}
	if _, err := r.Read(context.Background(), iface); !errors.Is(err, ErrMismatch) {
		t.Fatalf("err = %v; want ErrMismatch", err)
	}
}

func TestDigestIsKeyed(t *testing.T) {
	e := Evidence{Router: netip.MustParseAddr("192.168.1.1"), MAC: testMAC}
	a, b := e.Digest([]byte("key-one")), e.Digest([]byte("key-two"))
	if a == b || a != e.Digest([]byte("key-one")) {
		t.Fatal("digest is not a stable keyed function")
	}
	other := Evidence{Router: e.Router, MAC: net.HardwareAddr{0xa4, 0x2b, 0xb0, 0x01, 0x02, 0x04}}
	if other.Digest([]byte("key-one")) == a {
		t.Fatal("digest ignores the MAC address")
	}
}

func TestParseServiceListAndDictionary(t *testing.T) {
	ids, err := parseServiceList("  subKey [0] = State:/Network/Service/2C9CF749-30C4-47A6-9799-C7E235D60580/IPv4\n  subKey [1] = State:/Network/Service/EE84CA11/IPv4\n")
	if err != nil || len(ids) != 2 || ids[1] != "EE84CA11" {
		t.Fatalf("parseServiceList = %q, %v", ids, err)
	}
	if ids, err := parseServiceList("  no keys.\n"); err != nil || ids != nil {
		t.Fatalf("empty list = %q, %v", ids, err)
	}
	for _, bad := range []string{
		"",
		"  subKey [1] = State:/Network/Service/A/IPv4\n",
		"  subKey [0] = State:/Network/Service/A/IPv6\n",
		"  subKey [0] = State:/Network/Service/A;show/IPv4\n",
		"  subKey [0] = State:/Network/Service/A/IPv4\n  subKey [1] = State:/Network/Service/A/IPv4\n",
	} {
		if _, err := parseServiceList(bad); err == nil {
			t.Errorf("accepted list %q", bad)
		}
	}

	show := "<dictionary> {\n  ARPResolvedHardwareAddress : a4:2b:b0:1:2:3\n  AdditionalRoutes : <array> {\n    0 : <dictionary> {\n      DestinationAddress : 192.168.1.218\n    }\n  }\n  ConfirmedInterfaceName : en0\n  InterfaceName : en0\n  NetworkSignature : " + testSignature + "\n  NetworkSignatureHash : <data> 0x3754\n  Router : 192.168.1.1\n}\n"
	values, err := parseDictionary(show, ipv4Keys)
	if err != nil {
		t.Fatal(err)
	}
	s, err := serviceFrom(values)
	if err != nil || s != service() {
		t.Fatalf("serviceFrom = %+v, %v", s, err)
	}
	if _, err := parseDictionary("  No such key\n", ipv4Keys); !errors.Is(err, errNoKey) {
		t.Fatalf("missing key err = %v", err)
	}
	for name, bad := range map[string]string{
		"duplicate key":    "<dictionary> {\n  Router : 192.168.1.1\n  Router : 192.168.1.2\n}\n",
		"unclosed nesting": "<dictionary> {\n  A : <array> {\n    0 : x\n}\n",
		"no header":        "  Router : 192.168.1.1\n",
		"odd indentation":  "<dictionary> {\n   Router : 192.168.1.1\n}\n",
		"bad key":          "<dictionary> {\n  Rou ter : 192.168.1.1\n}\n",

		"not an IPv4 router": "<dictionary> {\n  Router : fe80::1\n}\n",
	} {
		values, err := parseDictionary(bad, ipv4Keys)
		if err == nil {
			_, err = serviceFrom(values)
		}
		if err == nil {
			t.Errorf("%s: accepted %q", name, bad)
		}
	}
	if _, err := parseDictionary("<dictionary> {\n  Hostname : evil\n  NetworkSignature : "+testSignature+"\n}\n", ipv4Keys); !errors.Is(err, errUntrusted) {
		t.Fatalf("free-text key: err = %v; want errUntrusted", err)
	}
	link, _ := parseDictionary("<dictionary> {\n  Active : TRUE\n}\n", linkKeys)
	if active, err := linkActiveFrom(link); err != nil || !active {
		t.Fatalf("link = %v, %v", active, err)
	}
	link, err = parseDictionary("<dictionary> {\n  Active : TRUE\n  Expensive : TRUE\n}\n", linkKeys)
	if active, aerr := linkActiveFrom(link); err != nil || aerr != nil || !active {
		t.Fatalf("metered link = %v, %v, %v", active, err, aerr)
	}
	for _, bad := range []string{
		"  Active : maybe\n", "  Active : \n", "  Active : TRUE\n  Expensive : maybe\n", "  Active : TRUE\n  Detaching : 1\n",
		"  Active : TRUE\n  Detaching : <array> {\n    0 : TRUE\n  }\n", "  Active : TRUE\n  Expensive : <dictionary> {\n  }\n",
	} {
		link, _ = parseDictionary("<dictionary> {\n"+bad+"}\n", linkKeys)
		if _, err := linkActiveFrom(link); err == nil {
			t.Fatalf("accepted a malformed link state %q", bad)
		}
	}
	link, err = parseDictionary("<dictionary> {\n  Active : TRUE\n  Detaching : TRUE\n}\n", linkKeys)
	if active, aerr := linkActiveFrom(link); err != nil || aerr != nil || active {
		t.Fatalf("detaching link = %v, %v, %v; want inactive", active, err, aerr)
	}
}

type changingStore struct {
	reads int
	first []Service
	later []Service
}

func (c *changingStore) IPv4Services(context.Context) ([]Service, error) {
	c.reads++
	if c.reads == 1 {
		return c.first, nil
	}
	return c.later, nil
}
func (c *changingStore) LinkActive(context.Context, string) (bool, error) { return true, nil }

func TestReadRejectsServicesThatChangeDuringTheRead(t *testing.T) {
	second := Service{InterfaceName: "en0", ConfirmedInterfaceName: "en0", Router: netip.MustParseAddr("192.168.1.1"), Signature: testSignature}
	store := &changingStore{first: []Service{service()}, later: []Service{service(), second}}
	r := Reader{Store: store, Neighbors: fakeNeighbors{mac: testMAC}}
	if _, err := r.Read(context.Background(), enrolled()); !errors.Is(err, ErrAmbiguous) || store.reads != 2 {
		t.Fatalf("err = %v after %d reads; want ErrAmbiguous after 2", err, store.reads)
	}
}

func TestReadRejectsNetworkAndBroadcastAddresses(t *testing.T) {
	for _, tc := range []struct {
		prefix, router string
		ok             bool
	}{
		{"192.168.1.0/24", "192.168.1.1", true},
		{"192.168.1.0/24", "192.168.1.254", true},
		{"192.168.1.0/24", "192.168.1.255", false},
		{"192.168.1.0/25", "192.168.1.127", false},
		{"192.168.1.0/25", "192.168.1.126", true},
		{"10.0.0.0/8", "10.255.255.255", false},
		{"10.0.0.0/8", "10.0.0.0", false},
		{"172.16.4.0/22", "172.16.7.255", false},
		{"172.16.4.0/22", "172.16.7.254", true},
	} {
		got := inPrefixes(netip.MustParseAddr(tc.router), []netip.Prefix{netip.MustParsePrefix(tc.prefix)})
		if got != tc.ok {
			t.Errorf("%s in %s = %v; want %v", tc.router, tc.prefix, got, tc.ok)
		}
	}
}

func TestAnyContainingPrefixVetoesItsEndpoints(t *testing.T) {
	both := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("192.168.1.0/25")}
	for router, ok := range map[string]bool{"192.168.1.127": false, "192.168.1.128": true, "192.168.1.1": true, "192.168.1.0": false} {
		if got := inPrefixes(netip.MustParseAddr(router), both); got != ok {
			t.Errorf("%s with overlapping prefixes = %v; want %v", router, got, ok)
		}
	}
}
