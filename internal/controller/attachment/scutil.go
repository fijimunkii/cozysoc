package attachment

import (
	"errors"
	"net/netip"
	"strings"
)

// errNoKey marks a dynamic-store key that does not exist.
var errNoKey = errors.New("no such dynamic-store key")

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

// parseDictionary reads `show KEY` output for a dictionary and returns its
// top-level scalar values. Nested arrays and dictionaries are skipped, a
// repeated key is rejected, and anything outside the expected layout fails.
func parseDictionary(out string) (map[string]string, error) {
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

// linkActiveFrom reads the Link dictionary's Active value.
func linkActiveFrom(values map[string]string) (bool, error) {
	switch values["Active"] {
	case "TRUE":
		return true, nil
	case "FALSE", "":
		return false, nil
	}
	return false, ErrUnavailable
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
