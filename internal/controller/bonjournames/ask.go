package bonjournames

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// ErrNotReply reports a datagram that is not the reply to a question.
var ErrNotReply = errors.New("not the reply to this question")

// Question asks one device for the name of its own address (ADR 0015): a
// multicast DNS reverse question, sent by unicast to the device's own address
// and port 5353 from an ephemeral port, so a device that answers replies by
// unicast as an ordinary DNS server would.
type Question struct {
	device netip.Addr
	owner  string // "<d>.<c>.<b>.<a>.in-addr.arpa."
	id     uint16
	packet []byte
}

// NewQuestion builds the question for device with the given message ID.
func NewQuestion(device netip.Addr, id uint16) (Question, error) {
	if !device.Is4() || device.IsUnspecified() || device.IsMulticast() || device.IsLoopback() || device == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return Question{}, ErrNotReply
	}
	o := device.As4()
	owner := strconv.Itoa(int(o[3])) + "." + strconv.Itoa(int(o[2])) + "." + strconv.Itoa(int(o[1])) + "." + strconv.Itoa(int(o[0])) + ".in-addr.arpa."
	name, err := dnsmessage.NewName(owner)
	if err != nil {
		return Question{}, err
	}
	packet, err := (&dnsmessage.Message{Header: dnsmessage.Header{ID: id},
		Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}}}).Pack()
	if err != nil {
		return Question{}, err
	}
	return Question{device: device, owner: owner, id: id, packet: packet}, nil
}

// Bytes returns the question's datagram.
func (q Question) Bytes() []byte { return append([]byte(nil), q.packet...) }

// Endpoint is the device's own address and port 5353.
func (q Question) Endpoint() netip.AddrPort { return netip.AddrPortFrom(q.device, 5353) }

// Match reads one datagram. It returns ErrNotReply unless the datagram came
// from the device's own address and port 5353 and is a well-formed reply to
// this question. A reply names the device only with exactly one PTR answer
// for its address whose target is "<name>.local.", where the name is one
// readable label as ValidName and OwnNames require; any other reply is
// answered without a name.
func (q Question) Match(peer netip.AddrPort, packet []byte) (string, bool, error) {
	if len(q.packet) == 0 || peer != q.Endpoint() || len(packet) < 12 || len(packet) > MaxDatagramBytes {
		return "", false, ErrNotReply
	}
	var p dnsmessage.Parser
	h, err := p.Start(packet)
	if err != nil || h.ID != q.id || !h.Response || h.OpCode != 0 || h.Truncated {
		return "", false, ErrNotReply
	}
	questions, err := p.AllQuestions()
	if err != nil || len(questions) != 1 || !strings.EqualFold(questions[0].Name.String(), q.owner) ||
		questions[0].Type != dnsmessage.TypePTR || questions[0].Class&0x7fff != dnsmessage.ClassINET {
		return "", false, ErrNotReply
	}
	if h.RCode != dnsmessage.RCodeSuccess {
		return "", false, nil
	}
	var targets []string
	for records := 0; ; records++ {
		hdr, err := p.AnswerHeader()
		if err == dnsmessage.ErrSectionDone {
			break
		}
		if err != nil || records >= maxRecords {
			return "", false, ErrNotReply
		}
		if hdr.Type != dnsmessage.TypePTR || hdr.Class&0x7fff != dnsmessage.ClassINET || !strings.EqualFold(hdr.Name.String(), q.owner) {
			if p.SkipAnswer() != nil {
				return "", false, ErrNotReply
			}
			continue
		}
		body, err := p.PTRResource()
		if err != nil {
			return "", false, ErrNotReply
		}
		targets = append(targets, body.PTR.String())
	}
	if len(targets) != 1 {
		return "", false, nil
	}
	name, ok := hostLabel(targets[0], q.device)
	if !ok {
		return "", false, nil
	}
	return name, true, nil
}
