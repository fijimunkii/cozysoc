package resolverwire

import (
	"encoding/binary"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// PTROutcome classifies a matched reverse-lookup reply (ADR 0013 §3).
type PTROutcome int

const (
	// PTRNoAnswer is no usable reply: another RCODE, a truncated or ambiguous
	// reply, or an alias the lookup does not follow.
	PTRNoAnswer PTROutcome = iota
	// PTRNoName is NXDOMAIN, NOERROR without a PTR record, or a name that
	// only restates the address.
	PTRNoName
	// PTRName carries a host name label.
	PTRName
)

// MaxNameLabel is the longest host name label kept.
const MaxNameLabel = 63

// PTRQuery is one classic reverse-lookup question for an IPv4 address, pinned
// to a numeric endpoint. Like Query, it is not authorization, and it must
// never be logged: the address it asks about is household data.
type PTRQuery struct {
	endpoint netip.AddrPort
	address  netip.Addr
	name     string // lowercase presentation form, with the trailing dot
	id       uint16
	packet   []byte
}

// NewPTRQuery asks endpoint for the PTR record of address's in-addr.arpa
// name. Both must be unicast IPv4 addresses; endpoint uses port 53.
func NewPTRQuery(endpoint netip.AddrPort, address netip.Addr, id uint16) (PTRQuery, error) {
	server := endpoint.Addr()
	if !endpoint.IsValid() || endpoint.Port() != 53 || !server.Is4() || server.IsUnspecified() || server.IsMulticast() || server.IsLoopback() ||
		!address.Is4() || address.IsUnspecified() || address.IsMulticast() || address.IsLoopback() || address == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return PTRQuery{}, ErrQuestion
	}
	o := address.As4()
	text := strconv.Itoa(int(o[3])) + "." + strconv.Itoa(int(o[2])) + "." + strconv.Itoa(int(o[1])) + "." + strconv.Itoa(int(o[0])) + ".in-addr.arpa."
	n, err := dnsmessage.NewName(text)
	if err != nil {
		return PTRQuery{}, ErrQuestion
	}
	packet, err := (&dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}}}).Pack()
	if err != nil || len(packet) > MaxReplyBytes {
		return PTRQuery{}, ErrQuestion
	}
	return PTRQuery{endpoint: endpoint, address: address, name: text, id: id, packet: packet}, nil
}

// Bytes returns an owned copy of the question.
func (q PTRQuery) Bytes() []byte { return append([]byte(nil), q.packet...) }

// Endpoint is the numeric endpoint the question is pinned to.
func (q PTRQuery) Endpoint() netip.AddrPort { return q.endpoint }

// MatchPTR returns ErrResponse for a datagram that is not a well-formed reply
// to this question, which the caller ignores while it waits. For a matching
// reply it returns the outcome and, for PTRName, the host name label: the
// first label of the PTR target, in its original case.
func (q PTRQuery) MatchPTR(peer netip.AddrPort, packet []byte) (PTROutcome, string, error) {
	invalid := func() (PTROutcome, string, error) { return PTRNoAnswer, "", ErrResponse }
	if len(q.packet) == 0 || peer != q.endpoint || len(packet) < 12 || len(packet) > MaxReplyBytes {
		return invalid()
	}
	flags := binary.BigEndian.Uint16(packet[2:4])
	if binary.BigEndian.Uint16(packet[:2]) != q.id || flags&0x8000 == 0 || flags&0x7800 != 0 || flags&0x0040 != 0 || flags&0x0100 == 0 || binary.BigEndian.Uint16(packet[4:6]) != 1 {
		return invalid()
	}
	answers := int(binary.BigEndian.Uint16(packet[6:8]))
	total := answers + int(binary.BigEndian.Uint16(packet[8:10])) + int(binary.BigEndian.Uint16(packet[10:12]))
	if total > MaxRecords {
		return invalid()
	}
	labels := make(map[int]bool)
	questionEnd, err := nameEnd(packet, 12, len(packet), labels)
	if err != nil || questionEnd+4 > len(packet) {
		return invalid()
	}
	owner, ok := decodeName(packet, 12)
	if !ok || owner != q.name || dnsmessage.Type(binary.BigEndian.Uint16(packet[questionEnd:])) != dnsmessage.TypePTR ||
		dnsmessage.Class(binary.BigEndian.Uint16(packet[questionEnd+2:])) != dnsmessage.ClassINET {
		return invalid()
	}
	// A truncated reply's records may be cut short; only its matched header
	// and question are evidence, and they say nothing about a name.
	if flags&0x0200 != 0 {
		return PTRNoAnswer, "", nil
	}
	if _, err = framedLabels(packet, total, true); err != nil {
		return invalid()
	}
	// dnsmessage expands and bounds every name in every section, as the A/AAAA
	// check's parser does; a reply with any malformed record names nothing.
	var whole dnsmessage.Message
	if whole.Unpack(packet) != nil {
		return invalid()
	}
	offset := questionEnd + 4
	ptrs, aliased, target := 0, false, -1
	for i := 0; i < total; i++ {
		// Framing already validated every record; this pass only reads them.
		start := offset
		after, err := skipName(packet, offset)
		if err != nil || after+10 > len(packet) {
			return invalid()
		}
		kind := dnsmessage.Type(binary.BigEndian.Uint16(packet[after:]))
		class := dnsmessage.Class(binary.BigEndian.Uint16(packet[after+2:]))
		size := int(binary.BigEndian.Uint16(packet[after+8:]))
		data := after + 10
		end := data + size
		if end > len(packet) || class != dnsmessage.ClassINET || kind == dnsmessage.TypeOPT {
			return invalid()
		}
		if i < answers {
			name, ok := decodeName(packet, start)
			if !ok {
				return invalid()
			}
			if name == q.name {
				switch kind {
				case dnsmessage.TypePTR:
					ptrs++
					target = data
				case dnsmessage.TypeCNAME:
					aliased = true
				}
			}
		}
		offset = end
	}
	switch rcode := flags & 0x000f; {
	case rcode == 3:
		return PTRNoName, "", nil
	case rcode != 0, aliased, ptrs > 1:
		return PTRNoAnswer, "", nil
	case ptrs == 0:
		return PTRNoName, "", nil
	}
	// The whole target must expand within DNS bounds, not only its first
	// label.
	if !expands(packet, target) {
		return invalid()
	}
	label, ok := firstLabel(packet, target)
	if !ok {
		return PTRNoAnswer, "", nil
	}
	if !HostLabel(label) || restatesAddress(label, q.address) || restatesDotted(packet, target, q.address) {
		return PTRNoName, "", nil
	}
	return PTRName, label, nil
}

// HostLabel reports whether s is a label the router-names layer keeps: 1 to
// 63 ASCII letters, digits, hyphens and underscores, and not "localhost".
func HostLabel(s string) bool {
	if len(s) < 1 || len(s) > MaxNameLabel || strings.EqualFold(s, "localhost") {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// restatesAddress reports whether label only spells out address, in either
// octet order, as routers that synthesize names do ("ip-192-168-1-5").
func restatesAddress(label string, address netip.Addr) bool {
	o := address.As4()
	parts := []string{strconv.Itoa(int(o[0])), strconv.Itoa(int(o[1])), strconv.Itoa(int(o[2])), strconv.Itoa(int(o[3]))}
	reversed := []string{parts[3], parts[2], parts[1], parts[0]}
	lower := strings.ToLower(label)
	digit := func(i int) bool { return i >= 0 && i < len(lower) && lower[i] >= '0' && lower[i] <= '9' }
	for _, sep := range []string{"-", "_"} {
		for _, form := range []string{strings.Join(parts, sep), strings.Join(reversed, sep)} {
			// The address must stand alone: "cam-192-168-1-50" does not
			// restate 192.168.1.5.
			for from := 0; ; {
				i := strings.Index(lower[from:], form)
				if i < 0 {
					break
				}
				i += from
				if !digit(i-1) && !digit(i+len(form)) {
					return true
				}
				from = i + 1
			}
		}
	}
	return false
}

// skipName returns the offset after the encoded name at offset: past its
// labels up to the root, or past the first pointer.
func skipName(packet []byte, offset int) (int, error) {
	for offset < len(packet) {
		size := int(packet[offset])
		switch size & 0xc0 {
		case 0:
			if size == 0 {
				return offset + 1, nil
			}
			offset += 1 + size
		case 0xc0:
			if offset+1 >= len(packet) {
				return 0, ErrResponse
			}
			return offset + 2, nil
		default:
			return 0, ErrResponse
		}
	}
	return 0, ErrResponse
}

// expands reports whether the name at offset expands to at most 255 bytes,
// following at most 64 backward pointers, whatever bytes its labels hold.
func expands(packet []byte, offset int) bool {
	length := 0
	for hops := 0; hops <= 64; {
		if offset < 0 || offset >= len(packet) {
			return false
		}
		size := int(packet[offset])
		switch size & 0xc0 {
		case 0:
			length += 1 + size
			if length > 255 || offset+1+size > len(packet) {
				return false
			}
			if size == 0 {
				return true
			}
			offset += 1 + size
		case 0xc0:
			if offset+1 >= len(packet) {
				return false
			}
			next := (size&0x3f)<<8 | int(packet[offset+1])
			if next >= offset {
				return false
			}
			offset = next
			hops++
		default:
			return false
		}
	}
	return false
}

// restatesDotted reports whether the target begins with the address in
// dotted form, in either octet order ("192.168.1.5.lan."), whose first label
// would otherwise look like a name.
func restatesDotted(packet []byte, offset int, address netip.Addr) bool {
	// Compare the first four labels as raw bytes, so a suffix in any
	// encoding cannot hide the restatement.
	var labels []string
	for hops := 0; len(labels) < 4 && hops < 64; {
		if offset < 0 || offset >= len(packet) {
			return false
		}
		size := int(packet[offset])
		switch size & 0xc0 {
		case 0:
			if size == 0 || offset+1+size > len(packet) {
				return false
			}
			labels = append(labels, string(packet[offset+1:offset+1+size]))
			offset += 1 + size
		case 0xc0:
			if offset+1 >= len(packet) {
				return false
			}
			offset = (size&0x3f)<<8 | int(packet[offset+1])
			hops++
		default:
			return false
		}
	}
	if len(labels) < 4 {
		return false
	}
	o := address.As4()
	parts := []string{strconv.Itoa(int(o[0])), strconv.Itoa(int(o[1])), strconv.Itoa(int(o[2])), strconv.Itoa(int(o[3]))}
	forward := labels[0] == parts[0] && labels[1] == parts[1] && labels[2] == parts[2] && labels[3] == parts[3]
	reverse := labels[0] == parts[3] && labels[1] == parts[2] && labels[2] == parts[1] && labels[3] == parts[0]
	return forward || reverse
}

// decodeName returns the lowercase presentation form of the name at offset,
// with a trailing dot. Framing has already checked that every pointer goes
// backwards to a label start; hops are still bounded. A label holding a dot
// or a byte outside printable ASCII makes the name undecodable here, so it
// can never equal a question name.
func decodeName(packet []byte, offset int) (string, bool) {
	var b strings.Builder
	for hops := 0; hops < 64; {
		if offset >= len(packet) {
			return "", false
		}
		size := int(packet[offset])
		switch size & 0xc0 {
		case 0:
			if size == 0 {
				if b.Len() == 0 {
					return ".", true
				}
				return b.String(), b.Len() <= 254
			}
			if offset+1+size > len(packet) {
				return "", false
			}
			for _, c := range packet[offset+1 : offset+1+size] {
				if c <= ' ' || c > '~' || c == '.' {
					return "", false
				}
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				b.WriteByte(c)
			}
			b.WriteByte('.')
			offset += 1 + size
		case 0xc0:
			if offset+1 >= len(packet) {
				return "", false
			}
			offset = (size&0x3f)<<8 | int(packet[offset+1])
			hops++
		default:
			return "", false
		}
	}
	return "", false
}

// firstLabel returns the first label of the name at offset, in its original
// case, following at most one chain of pointers.
func firstLabel(packet []byte, offset int) (string, bool) {
	for hops := 0; hops < 64; hops++ {
		if offset < 0 || offset >= len(packet) {
			return "", false
		}
		size := int(packet[offset])
		switch size & 0xc0 {
		case 0:
			if size == 0 || offset+1+size > len(packet) {
				return "", false // the root name has no host label
			}
			return string(packet[offset+1 : offset+1+size]), true
		case 0xc0:
			if offset+1 >= len(packet) {
				return "", false
			}
			offset = (size&0x3f)<<8 | int(packet[offset+1])
		default:
			return "", false
		}
	}
	return "", false
}
