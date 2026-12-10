// Package bonjournames reads the names devices give for themselves over
// multicast DNS: names they announce, heard passively (ADR 0014), and the
// answer to one question about their own address (ADR 0015). The package
// never sends: its listener only receives, and a Question is sent by the
// caller's bound socket.
package bonjournames

import (
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// MaxDatagramBytes bounds a datagram this package parses.
	MaxDatagramBytes = 9000
	// MaxNameBytes bounds a kept name, as one DNS label.
	MaxNameBytes = 63
	maxRecords   = 64
)

// OwnNames returns the host names a multicast DNS response from source
// announces for source itself: the first label of each ".local." A record
// whose address is source. A device can name only the address it sends from;
// any other record is ignored. The result holds each name once, in packet
// order, and is empty for anything that is not a well-formed response.
func OwnNames(packet []byte, source netip.Addr) []string {
	if len(packet) < 12 || len(packet) > MaxDatagramBytes || !source.Is4() {
		return nil
	}
	var p dnsmessage.Parser
	h, err := p.Start(packet)
	if err != nil || !h.Response || h.OpCode != 0 || h.RCode != dnsmessage.RCodeSuccess {
		return nil
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	records := 0
	read := func(header func() (dnsmessage.ResourceHeader, error), skip func() error, a func() (dnsmessage.AResource, error)) bool {
		for {
			hdr, err := header()
			if err == dnsmessage.ErrSectionDone {
				return true
			}
			if err != nil {
				return false
			}
			records++
			if records > maxRecords {
				return false
			}
			if hdr.Type != dnsmessage.TypeA {
				if skip() != nil {
					return false
				}
				continue
			}
			body, err := a()
			if err != nil {
				return false
			}
			if netip.AddrFrom4(body.A) != source {
				continue
			}
			if name, ok := hostLabel(hdr.Name.String(), source); ok && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	if !read(p.AnswerHeader, p.SkipAnswer, p.AResource) {
		return nil
	}
	if err := p.SkipAllAuthorities(); err != nil {
		return nil
	}
	if !read(p.AdditionalHeader, p.SkipAdditional, p.AResource) {
		return nil
	}
	return names
}

// hostLabel returns the host part of "<host>.local." when it is one label a
// person can read: valid UTF-8, 1 to 63 bytes, no control or format
// characters, no backslash, not only white space, and not a spelling of the
// address itself.
func hostLabel(owner string, address netip.Addr) (string, bool) {
	lower := strings.ToLower(owner)
	if !strings.HasSuffix(lower, ".local.") {
		return "", false
	}
	host := owner[:len(owner)-len(".local.")]
	if strings.Contains(host, ".") || !ValidName(host) {
		return "", false
	}
	o := address.As4()
	parts := []string{strconv.Itoa(int(o[0])), strconv.Itoa(int(o[1])), strconv.Itoa(int(o[2])), strconv.Itoa(int(o[3]))}
	for _, sep := range []string{"-", "_", " "} {
		if strings.Contains(host, strings.Join(parts, sep)) {
			return "", false
		}
	}
	// Some devices announce a random identifier instead of a name.
	if uuidLike(host) {
		return "", false
	}
	return host, true
}

// uuidLike reports whether s is a UUID in its 8-4-4-4-12 hexadecimal form.
func uuidLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// ValidName reports whether s is a name this package keeps.
func ValidName(s string) bool {
	if len(s) < 1 || len(s) > MaxNameBytes || !utf8.ValidString(s) || strings.TrimSpace(s) == "" || strings.EqualFold(s, "localhost") {
		return false
	}
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}
