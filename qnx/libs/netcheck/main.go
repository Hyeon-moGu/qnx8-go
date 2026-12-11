//go:build qnx

// Command netcheck checks golang.org/x/net on QNX.
//
//   - ipv4: a UDP packet over loopback, sent with a TTL of 7, arrives with
//     the control messages TTL, destination address and interface index.
//   - ipv6: a UDP packet over loopback, sent with the control messages hop
//     limit 9 and traffic class 0x28, arrives with them and with the
//     destination address and interface index.
//   - multicast: on each interface that is up, can multicast and has an
//     address of the family, the program joins 239.255.0.114 and ff02::114
//     and sends to the group with multicast loopback. The packet must
//     arrive with the group as destination and the interface's index.
//   - icmp: an echo request to 127.0.0.1 and to ::1 on a raw socket, and
//     the matching reply.
//   - route: the interface list and the IPv4 routes read with sysctl and
//     parsed. Name, index and MTU of each interface must be those that
//     package net reports, and the route to 127.0.0.1 must use the
//     loopback interface.
//
// Each check prints one line. The last line is PASS or FAIL, and the exit
// status is 1 on failure.
package main

import (
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"golang.org/x/net/route"
)

var failed bool

func report(what string, ok bool, detail string) {
	res := "ok"
	if !ok {
		res = "FAIL"
		failed = true
	}
	fmt.Printf("%s: %s %s\n", what, detail, res)
}

func errf(what string, err error) {
	report(what, false, err.Error())
}

func loopback() *net.Interface {
	ifs, err := net.Interfaces()
	if err != nil {
		errf("net.Interfaces", err)
		return nil
	}
	for i := range ifs {
		if ifs[i].Flags&net.FlagLoopback != 0 && ifs[i].Flags&net.FlagUp != 0 {
			return &ifs[i]
		}
	}
	report("loopback interface", false, "none")
	return nil
}

func udp4(lo *net.Interface) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		errf("ipv4 listen", err)
		return
	}
	defer c.Close()
	p := ipv4.NewPacketConn(c)
	if err := p.SetControlMessage(ipv4.FlagTTL|ipv4.FlagDst|ipv4.FlagInterface, true); err != nil {
		errf("ipv4 SetControlMessage", err)
		return
	}
	s, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		errf("ipv4 listen", err)
		return
	}
	defer s.Close()
	ps := ipv4.NewPacketConn(s)
	if err := ps.SetTTL(7); err != nil {
		errf("ipv4 SetTTL", err)
		return
	}
	if _, err := ps.WriteTo([]byte("ipv4"), nil, c.LocalAddr()); err != nil {
		errf("ipv4 WriteTo", err)
		return
	}
	p.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 64)
	n, cm, src, err := p.ReadFrom(b)
	if err != nil {
		errf("ipv4 ReadFrom", err)
		return
	}
	ok := string(b[:n]) == "ipv4" && cm != nil && cm.TTL == 7 && cm.Dst.Equal(net.IPv4(127, 0, 0, 1)) && cm.IfIndex == lo.Index
	report("ipv4 udp over loopback, TTL 7", ok, fmt.Sprintf("%q from %v, cm %v (%s is index %d)", b[:n], src, cm, lo.Name, lo.Index))
}

func udp6(lo *net.Interface) {
	c, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		errf("ipv6 listen", err)
		return
	}
	defer c.Close()
	p := ipv6.NewPacketConn(c)
	if err := p.SetControlMessage(ipv6.FlagHopLimit|ipv6.FlagTrafficClass|ipv6.FlagDst|ipv6.FlagInterface, true); err != nil {
		errf("ipv6 SetControlMessage", err)
		return
	}
	s, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		errf("ipv6 listen", err)
		return
	}
	defer s.Close()
	ps := ipv6.NewPacketConn(s)
	if _, err := ps.WriteTo([]byte("ipv6"), &ipv6.ControlMessage{HopLimit: 9, TrafficClass: 0x28}, c.LocalAddr()); err != nil {
		errf("ipv6 WriteTo", err)
		return
	}
	p.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 64)
	n, cm, src, err := p.ReadFrom(b)
	if err != nil {
		errf("ipv6 ReadFrom", err)
		return
	}
	ok := string(b[:n]) == "ipv6" && cm != nil && cm.HopLimit == 9 && cm.TrafficClass == 0x28 && cm.Dst.Equal(net.IPv6loopback) && cm.IfIndex == lo.Index
	report("ipv6 udp over loopback, hop limit 9, traffic class 0x28", ok, fmt.Sprintf("%q from %v, cm %v", b[:n], src, cm))
}

func hasAddr(ifi *net.Interface, v4 bool) bool {
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && (ipn.IP.To4() != nil) == v4 {
			return true
		}
	}
	return false
}

func mcast4(ifi *net.Interface) {
	what := "ipv4 multicast 239.255.0.114 on " + ifi.Name
	c, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		errf(what, err)
		return
	}
	defer c.Close()
	grp := &net.UDPAddr{IP: net.IPv4(239, 255, 0, 114), Port: c.LocalAddr().(*net.UDPAddr).Port}
	p := ipv4.NewPacketConn(c)
	if err := p.JoinGroup(ifi, grp); err != nil {
		errf(what+": JoinGroup", err)
		return
	}
	defer p.LeaveGroup(ifi, grp)
	if err := p.SetMulticastInterface(ifi); err != nil {
		errf(what+": SetMulticastInterface", err)
		return
	}
	if err := p.SetMulticastLoopback(true); err != nil {
		errf(what+": SetMulticastLoopback", err)
		return
	}
	if err := p.SetControlMessage(ipv4.FlagTTL|ipv4.FlagDst|ipv4.FlagInterface, true); err != nil {
		errf(what+": SetControlMessage", err)
		return
	}
	if _, err := p.WriteTo([]byte("group4"), nil, grp); err != nil {
		errf(what+": WriteTo", err)
		return
	}
	p.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 64)
	n, cm, src, err := p.ReadFrom(b)
	if err != nil {
		errf(what+": ReadFrom", err)
		return
	}
	ok := string(b[:n]) == "group4" && cm != nil && cm.Dst.Equal(grp.IP) && cm.IfIndex == ifi.Index
	report(what, ok, fmt.Sprintf("from %v, cm %v", src, cm))
}

func mcast6(ifi *net.Interface) {
	what := "ipv6 multicast ff02::114 on " + ifi.Name
	c, err := net.ListenPacket("udp6", "[::]:0")
	if err != nil {
		errf(what, err)
		return
	}
	defer c.Close()
	grp := &net.UDPAddr{IP: net.ParseIP("ff02::114"), Port: c.LocalAddr().(*net.UDPAddr).Port, Zone: ifi.Name}
	p := ipv6.NewPacketConn(c)
	if err := p.JoinGroup(ifi, grp); err != nil {
		errf(what+": JoinGroup", err)
		return
	}
	defer p.LeaveGroup(ifi, grp)
	if err := p.SetMulticastInterface(ifi); err != nil {
		errf(what+": SetMulticastInterface", err)
		return
	}
	if err := p.SetMulticastLoopback(true); err != nil {
		errf(what+": SetMulticastLoopback", err)
		return
	}
	if err := p.SetControlMessage(ipv6.FlagHopLimit|ipv6.FlagDst|ipv6.FlagInterface, true); err != nil {
		errf(what+": SetControlMessage", err)
		return
	}
	if _, err := p.WriteTo([]byte("group6"), &ipv6.ControlMessage{IfIndex: ifi.Index}, grp); err != nil {
		errf(what+": WriteTo", err)
		return
	}
	p.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 64)
	n, cm, src, err := p.ReadFrom(b)
	if err != nil {
		errf(what+": ReadFrom", err)
		return
	}
	ok := string(b[:n]) == "group6" && cm != nil && cm.Dst.Equal(grp.IP) && cm.IfIndex == ifi.Index
	report(what, ok, fmt.Sprintf("from %v, cm %v", src, cm))
}

func multicast() {
	ifs, err := net.Interfaces()
	if err != nil {
		errf("net.Interfaces", err)
		return
	}
	n := 0
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		if hasAddr(ifi, true) {
			mcast4(ifi)
			n++
		}
		if hasAddr(ifi, false) {
			mcast6(ifi)
			n++
		}
	}
	report("multicast", n > 0, fmt.Sprintf("%d interface and family pairs checked", n))
}

func ping(network, address string, typ, reply icmp.Type, proto int) {
	what := "icmp echo to " + address
	c, err := icmp.ListenPacket(network, address)
	if err != nil {
		errf(what, err)
		return
	}
	defer c.Close()
	id, seq := os.Getpid()&0xffff, 7
	wm := icmp.Message{Type: typ, Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("netcheck")}}
	wb, err := wm.Marshal(nil)
	if err != nil {
		errf(what, err)
		return
	}
	if _, err := c.WriteTo(wb, &net.IPAddr{IP: net.ParseIP(address)}); err != nil {
		errf(what+": WriteTo", err)
		return
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	rb := make([]byte, 1500)
	for {
		n, peer, err := c.ReadFrom(rb)
		if err != nil {
			errf(what+": ReadFrom", err)
			return
		}
		rm, err := icmp.ParseMessage(proto, rb[:n])
		if err != nil {
			errf(what+": ParseMessage", err)
			return
		}
		// A raw socket also sees the request, on loopback.
		if rm.Type != reply {
			continue
		}
		e, ok := rm.Body.(*icmp.Echo)
		if !ok || e.ID != id {
			continue
		}
		report(what, e.Seq == seq && string(e.Data) == "netcheck", fmt.Sprintf("%v from %v, id %d seq %d %q", rm.Type, peer, e.ID, e.Seq, e.Data))
		return
	}
}

func routes(lo *net.Interface) {
	b, err := route.FetchRIB(syscall.AF_UNSPEC, route.RIBTypeInterface, 0)
	if err != nil {
		errf("route.FetchRIB interfaces", err)
		return
	}
	msgs, err := route.ParseRIB(route.RIBTypeInterface, b)
	if err != nil {
		errf("route.ParseRIB interfaces", err)
		return
	}
	ifs, err := net.Interfaces()
	if err != nil {
		errf("net.Interfaces", err)
		return
	}
	n := 0
	for _, m := range msgs {
		im, ok := m.(*route.InterfaceMessage)
		if !ok {
			continue
		}
		n++
		mtu := -1
		if sys := im.Sys(); len(sys) > 0 {
			if imx, ok := sys[0].(*route.InterfaceMetrics); ok {
				mtu = imx.MTU
			}
		}
		match := false
		for _, ifi := range ifs {
			if ifi.Index == im.Index {
				match = ifi.Name == im.Name && ifi.MTU == mtu
			}
		}
		report("route interface "+im.Name, match, fmt.Sprintf("index %d mtu %d, as package net reports", im.Index, mtu))
	}
	report("route interfaces", n == len(ifs), fmt.Sprintf("%d interface messages, package net has %d interfaces", n, len(ifs)))

	b, err = route.FetchRIB(syscall.AF_INET, route.RIBTypeRoute, 0)
	if err != nil {
		errf("route.FetchRIB routes", err)
		return
	}
	msgs, err = route.ParseRIB(route.RIBTypeRoute, b)
	if err != nil {
		errf("route.ParseRIB routes", err)
		return
	}
	found := false
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || len(rm.Addrs) <= syscall.RTAX_DST {
			continue
		}
		if dst, ok := rm.Addrs[syscall.RTAX_DST].(*route.Inet4Addr); ok && dst.IP == [4]byte{127, 0, 0, 1} {
			found = true
			mtu := -1
			if sys := rm.Sys(); len(sys) > 0 {
				if rmx, ok := sys[0].(*route.RouteMetrics); ok {
					mtu = rmx.PathMTU
				}
			}
			report("route to 127.0.0.1", rm.Index == lo.Index && mtu == lo.MTU, fmt.Sprintf("interface index %d, path MTU %d (%s: index %d, MTU %d)", rm.Index, mtu, lo.Name, lo.Index, lo.MTU))
		}
	}
	if !found {
		report("route to 127.0.0.1", false, fmt.Sprintf("not among %d messages", len(msgs)))
	}
	fmt.Printf("route: %d IPv4 route messages\n", len(msgs))
}

func main() {
	lo := loopback()
	if lo == nil {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	udp4(lo)
	udp6(lo)
	multicast()
	ping("ip4:icmp", "127.0.0.1", ipv4.ICMPTypeEcho, ipv4.ICMPTypeEchoReply, 1)
	ping("ip6:ipv6-icmp", "::1", ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply, 58)
	routes(lo)
	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}
