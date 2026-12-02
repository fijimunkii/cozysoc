package attachment

import (
	"errors"
	"net/netip"
	"strings"
)

// errNoKey marks a dynamic-store key that does not exist.
var errNoKey = errors.New("no such dynamic-store key")

// errUntrusted marks a well-formed dictionary with a key outside the allowed
// list, whose values therefore cannot be trusted.
var errUntrusted = errors.New("dynamic-store dictionary has keys that may hold free text")

const (
	maxServices    = 32
	maxScutilBytes = 64 << 10
	maxDictLines   = 512
)

// validServiceID accepts the identifiers macOS uses for network services.
func validServiceID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

// validInterfaceName accepts BSD interface names such as en0 or bridge100.
func validInterfaceName(name string) bool {
	if name == "" || len(name) > 15 {
		return false
	}
	for i, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') || (i == 0 && !(c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// parseServiceList reads `list State:/Network/Service/[^/]+/IPv4` output and
// returns the service identifiers.
func parseServiceList(out string) ([]string, error) {
	out = strings.TrimSuffix(out, "\n")
	if strings.TrimSpace(out) == "no keys." {
		return nil, nil
	}
	var ids []string
	seen := map[string]bool{}
	for i, line := range strings.Split(out, "\n") {
		prefix := "  subKey [" + itoa(i) + "] = State:/Network/Service/"
		rest, ok := strings.CutPrefix(line, prefix)
		if !ok {
			return nil, ErrUnavailable
		}
		id, ok := strings.CutSuffix(rest, "/IPv4")
		if !ok || !validServiceID(id) || seen[id] {
			return nil, ErrUnavailable
		}
		seen[id] = true
		ids = append(ids, id)
		if len(ids) > maxServices {
			return nil, ErrUnavailable
		}
	}
	return ids, nil
}

// ipv4Keys are the top-level keys of a published IPv4 service whose values are
// formatted by the system from addresses, interface names or binary data,
// never free text. scutil prints strings unescaped, so a free-text value (such
// as a DHCP-supplied host name) could contain a line break that looks like
// another key. Any key outside this list therefore fails the read.
var ipv4Keys = map[string]bool{
	"Addresses": true, "SubnetMasks": true, "DestAddresses": true, "BroadcastAddresses": true,
	"Router": true, "InterfaceName": true, "ConfirmedInterfaceName": true,
	"NetworkSignature": true, "NetworkSignatureHash": true,
	"ARPResolvedIPAddress": true, "ARPResolvedHardwareAddress": true, "AdditionalRoutes": true,
}

// linkKeys are the keys of an interface's published link state; all are
// booleans (Apple's KernelEventMonitor publishes Active, Expensive for
// metered links and Detaching while an interface is being removed).
var linkKeys = map[string]bool{"Active": true, "Expensive": true, "Detaching": true}

// parseDictionary reads `show KEY` output for a dictionary and returns its
// top-level scalar values. Only keys in allowed are accepted; nested arrays
// and dictionaries are skipped, a repeated key is rejected, and anything
// outside the expected layout fails.
func parseDictionary(out string, allowed map[string]bool) (map[string]string, error) {
	out = strings.TrimSuffix(out, "\n")
	if strings.TrimSpace(out) == "No such key" {
		return nil, errNoKey
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 2 || len(lines) > maxDictLines || lines[0] != "<dictionary> {" || lines[len(lines)-1] != "}" {
		return nil, ErrUnavailable
	}
	values := map[string]string{}
	depth := 0
	for _, line := range lines[1 : len(lines)-1] {
		if depth > 0 {
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "}":
				depth--
			case strings.HasSuffix(trimmed, "<array> {") || strings.HasSuffix(trimmed, "<dictionary> {"):
				depth++
				if depth > 8 {
					return nil, ErrUnavailable
				}
			}
			continue
		}
		body, ok := strings.CutPrefix(line, "  ")
		if !ok || strings.HasPrefix(body, " ") {
			return nil, ErrUnavailable
		}
		key, value, ok := strings.Cut(body, " : ")
		if !ok || !validKey(key) {
			return nil, ErrUnavailable
		}
		if !allowed[key] {
			// From here on the layout itself may be forged by a free-text
			// value, so stop parsing and let the caller treat it as untrusted.
			return nil, errUntrusted
		}
		if _, dup := values[key]; dup {
			return nil, ErrUnavailable
		}
		if value == "<array> {" || value == "<dictionary> {" {
			depth = 1
			values[key] = ""
			continue
		}
		values[key] = value
	}
	if depth != 0 {
		return nil, ErrUnavailable
	}
	return values, nil
}

func validKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, c := range key {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// serviceFrom extracts the fields the match uses. A service without a router
// or signature is returned with them empty; Read decides what that means.
func serviceFrom(values map[string]string) (Service, error) {
	s := Service{
		InterfaceName:          values["InterfaceName"],
		ConfirmedInterfaceName: values["ConfirmedInterfaceName"],
		Signature:              values["NetworkSignature"],
	}
	for _, name := range []string{s.InterfaceName, s.ConfirmedInterfaceName} {
		if name != "" && !validInterfaceName(name) {
			return Service{}, ErrUnavailable
		}
	}
	if router, ok := values["Router"]; ok {
		a, err := netip.ParseAddr(router)
		if err != nil || !a.Is4() || a.String() != router {
			return Service{}, ErrUnavailable
		}
		s.Router = a
	}
	return s, nil
}

// linkActiveFrom reads the Link dictionary: the link is active only when
// Active is TRUE and the interface is not detaching. Every key that is
// present must hold a boolean scutil prints; an empty or nested value fails
// the read.
func linkActiveFrom(values map[string]string) (bool, error) {
	for key, value := range values {
		if !linkKeys[key] || value != "TRUE" && value != "FALSE" {
			return false, ErrUnavailable
		}
	}
	return values["Active"] == "TRUE" && values["Detaching"] != "TRUE", nil
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	n := len(b)
	for i > 0 {
		n--
		b[n] = byte('0' + i%10)
		i /= 10
	}
	return string(b[n:])
}
