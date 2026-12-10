package main

import (
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
)

// query is a query as the responder saw it. The C library's stub resolver
// (QNX's libsocket) sends no EDNS(0) record unless RES_USE_EDNS0 is set,
// which is not its default. Go's resolver always sends one. So edns tells
// which of the two sent a query.
type query struct {
	name string // lower case, with the final dot
	typ  uint16
	edns bool
}

const (
	typeA     = 1
	typeNS    = 2
	typeCNAME = 5
	typePTR   = 12
	typeMX    = 15
	typeTXT   = 16
	typeAAAA  = 28
	typeSRV   = 33
	typeOPT   = 41
)

var typeNames = map[uint16]string{typeA: "A", typeNS: "NS", typeCNAME: "CNAME", typePTR: "PTR", typeMX: "MX", typeTXT: "TXT", typeAAAA: "AAAA", typeSRV: "SRV"}

func typeName(t uint16) string {
	if s, ok := typeNames[t]; ok {
		return s
	}
	return "TYPE" + strconv.Itoa(int(t))
}

// The zone the responder serves.
const (
	zone      = "cgonet.test."
	hostName  = "host.cgonet.test."
	aliasName = "alias.cgonet.test."
	srvName   = "_x._tcp.cgonet.test."
	ptrName   = "10.2.0.192.in-addr.arpa."
	hostIPv4  = "192.0.2.10"
	hostIPv6  = "2001:db8::10"
	mxHost    = "mail.cgonet.test."
	nsHost    = "ns1.cgonet.test."
	txtText   = "cgonet text"
	srvPort   = 8080
)

// responder is a DNS server for the zone above on a UDP socket. It records
// every query it receives.
type responder struct {
	conn *net.UDPConn
	mu   sync.Mutex
	log  []query
}

func newResponder(addr string) (*responder, error) {
	a, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP("udp", a)
	if err != nil {
		return nil, err
	}
	r := &responder{conn: c}
	go r.serve()
	return r, nil
}

func (r *responder) close() { r.conn.Close() }

func (r *responder) queries() []query {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]query(nil), r.log...)
}

func (r *responder) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		q, resp, err := answer(buf[:n])
		if err != nil {
			continue
		}
		r.mu.Lock()
		r.log = append(r.log, q)
		r.mu.Unlock()
		r.conn.WriteToUDP(resp, from)
	}
}

// answer parses a query with one question and builds the response.
func answer(msg []byte) (query, []byte, error) {
	var q query
	if len(msg) < 12 {
		return q, nil, errors.New("short message")
	}
	if binary.BigEndian.Uint16(msg[4:]) != 1 {
		return q, nil, errors.New("not one question")
	}
	name, off, err := readName(msg, 12)
	if err != nil || off+4 > len(msg) {
		return q, nil, errors.New("bad question")
	}
	q.name = strings.ToLower(name)
	q.typ = binary.BigEndian.Uint16(msg[off:])
	qend := off + 4
	// An OPT record in the additional section.
	if ar := binary.BigEndian.Uint16(msg[10:]); ar > 0 && binary.BigEndian.Uint16(msg[6:]) == 0 && binary.BigEndian.Uint16(msg[8:]) == 0 {
		if _, o, err := readName(msg, qend); err == nil && o+2 <= len(msg) && binary.BigEndian.Uint16(msg[o:]) == typeOPT {
			q.edns = true
		}
	}

	var answers [][]byte
	rcode := 0
	owner := q.name
	if q.name == aliasName {
		// The alias, then the data of its target for other types.
		answers = append(answers, rr(owner, typeCNAME, encodeName(hostName)))
		owner = hostName
	}
	switch {
	case q.name == aliasName && q.typ == typeCNAME:
	case owner == hostName && q.typ == typeA:
		answers = append(answers, rr(owner, typeA, net.ParseIP(hostIPv4).To4()))
	case owner == hostName && q.typ == typeAAAA:
		answers = append(answers, rr(owner, typeAAAA, net.ParseIP(hostIPv6).To16()))
	case owner == zone && q.typ == typeMX:
		answers = append(answers, rr(owner, typeMX, append([]byte{0, 10}, encodeName(mxHost)...)))
	case owner == zone && q.typ == typeNS:
		answers = append(answers, rr(owner, typeNS, encodeName(nsHost)))
	case owner == zone && q.typ == typeTXT:
		answers = append(answers, rr(owner, typeTXT, append([]byte{byte(len(txtText))}, txtText...)))
	case owner == srvName && q.typ == typeSRV:
		answers = append(answers, rr(owner, typeSRV, append([]byte{0, 0, 0, 5, srvPort >> 8, srvPort & 0xff}, encodeName(hostName)...)))
	case owner == ptrName && q.typ == typePTR:
		answers = append(answers, rr(owner, typePTR, encodeName(hostName)))
	case owner == hostName || owner == zone || owner == srvName || owner == ptrName:
		// The name exists, without data of this type.
	default:
		rcode = 3 // NXDOMAIN
	}
	resp := make([]byte, 12, 512)
	copy(resp, msg[:2])
	flags := uint16(0x8000|0x0400|0x0080) | binary.BigEndian.Uint16(msg[2:])&0x0100 | uint16(rcode)
	binary.BigEndian.PutUint16(resp[2:], flags)
	binary.BigEndian.PutUint16(resp[4:], 1)
	binary.BigEndian.PutUint16(resp[6:], uint16(len(answers)))
	resp = append(resp, msg[12:qend]...)
	for _, a := range answers {
		resp = append(resp, a...)
	}
	return q, resp, nil
}

func rr(owner string, typ uint16, data []byte) []byte {
	b := encodeName(owner)
	b = binary.BigEndian.AppendUint16(b, typ)
	b = binary.BigEndian.AppendUint16(b, 1) // IN
	b = binary.BigEndian.AppendUint32(b, 60)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func encodeName(name string) []byte {
	var b []byte
	for _, l := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	return append(b, 0)
}

// readName reads an uncompressed name at off and returns it with a final
// dot, and the offset after it.
func readName(msg []byte, off int) (string, int, error) {
	var sb strings.Builder
	for {
		if off >= len(msg) {
			return "", 0, errors.New("name past the end")
		}
		l := int(msg[off])
		off++
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || off+l > len(msg) {
			return "", 0, errors.New("compressed or bad name")
		}
		sb.Write(msg[off : off+l])
		sb.WriteByte('.')
		off += l
	}
	if sb.Len() == 0 {
		return ".", off, nil
	}
	return sb.String(), off, nil
}
