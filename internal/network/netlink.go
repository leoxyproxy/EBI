//go:build linux

// Package network implements container networking with a small hand-written
// rtnetlink client (no dependencies): network namespaces, veth pairs, a
// bridge, addresses and routes, plus userspace TCP port forwarding.
package network

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"syscall"
)

// rtnetlink constants missing from package syscall.
const (
	iflaInfoKind  = 1
	iflaInfoData  = 2
	vethInfoPeer  = 1
	nlmsgHdrLen   = 16
	ifinfomsgLen  = 16
	ifaddrmsgLen  = 8
	rtmsgLen      = 12
	reqFlags      = syscall.NLM_F_REQUEST | syscall.NLM_F_ACK
	createFlags   = reqFlags | syscall.NLM_F_CREATE | syscall.NLM_F_EXCL
	ifaceNameSize = 15
)

var nl = binary.NativeEndian

// msg builds a netlink message body.
type msg struct{ b []byte }

func (m *msg) raw(p []byte) { m.b = append(m.b, p...) }

func (m *msg) pad() {
	for len(m.b)%4 != 0 {
		m.b = append(m.b, 0)
	}
}

// attr appends a netlink attribute.
func (m *msg) attr(typ uint16, data []byte) {
	m.b = nl.AppendUint16(m.b, uint16(4+len(data)))
	m.b = nl.AppendUint16(m.b, typ)
	m.b = append(m.b, data...)
	m.pad()
}

func (m *msg) attrStr(typ uint16, s string) { m.attr(typ, append([]byte(s), 0)) }

func (m *msg) attrU32(typ uint16, v uint32) { m.attr(typ, nl.AppendUint32(nil, v)) }

// nest appends a nested attribute whose payload is written by f.
func (m *msg) nest(typ uint16, f func()) {
	start := len(m.b)
	m.b = nl.AppendUint16(m.b, 0)
	m.b = nl.AppendUint16(m.b, typ)
	f()
	nl.PutUint16(m.b[start:], uint16(len(m.b)-start))
}

func ifinfomsg(index int32, flags, change uint32) []byte {
	b := make([]byte, ifinfomsgLen)
	b[0] = syscall.AF_UNSPEC
	nl.PutUint32(b[4:], uint32(index))
	nl.PutUint32(b[8:], flags)
	nl.PutUint32(b[12:], change)
	return b
}

func ifaddrmsg(prefix uint8, index int) []byte {
	b := make([]byte, ifaddrmsgLen)
	b[0] = syscall.AF_INET
	b[1] = prefix
	nl.PutUint32(b[4:], uint32(index))
	return b
}

func rtmsg() []byte {
	b := make([]byte, rtmsgLen)
	b[0] = syscall.AF_INET
	b[4] = syscall.RT_TABLE_MAIN
	b[5] = syscall.RTPROT_BOOT
	b[6] = syscall.RT_SCOPE_UNIVERSE
	b[7] = syscall.RTN_UNICAST
	return b
}

type conn struct {
	fd  int
	seq uint32
}

func dial() (*conn, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return nil, fmt.Errorf("netlink socket: %w", err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("netlink bind: %w", err)
	}
	return &conn{fd: fd}, nil
}

func (c *conn) close() { syscall.Close(c.fd) }

// request sends one message and waits for the kernel's acknowledgement.
func (c *conn) request(typ uint16, flags uint16, body []byte) error {
	c.seq++
	b := make([]byte, 0, nlmsgHdrLen+len(body))
	b = nl.AppendUint32(b, uint32(nlmsgHdrLen+len(body)))
	b = nl.AppendUint16(b, typ)
	b = nl.AppendUint16(b, flags)
	b = nl.AppendUint32(b, c.seq)
	b = nl.AppendUint32(b, 0)
	b = append(b, body...)
	if err := syscall.Sendto(c.fd, b, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, os.Getpagesize()*2)
	for {
		n, _, err := syscall.Recvfrom(c.fd, buf, 0)
		if err != nil {
			return err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if m.Header.Seq != c.seq {
				continue
			}
			switch m.Header.Type {
			case syscall.NLMSG_ERROR:
				if len(m.Data) < 4 {
					return syscall.EINVAL
				}
				if code := int32(nl.Uint32(m.Data)); code != 0 {
					return syscall.Errno(-code)
				}
				return nil
			case syscall.NLMSG_DONE:
				return nil
			}
		}
	}
}

func do(typ, flags uint16, body []byte) error {
	c, err := dial()
	if err != nil {
		return err
	}
	defer c.close()
	return c.request(typ, flags, body)
}

func linkAddVeth(host, peer string, peerNetnsPID int) error {
	m := &msg{}
	m.raw(ifinfomsg(0, 0, 0))
	m.attrStr(syscall.IFLA_IFNAME, host)
	m.nest(syscall.IFLA_LINKINFO, func() {
		m.attrStr(iflaInfoKind, "veth")
		m.nest(iflaInfoData, func() {
			m.nest(vethInfoPeer, func() {
				m.raw(ifinfomsg(0, 0, 0))
				m.attrStr(syscall.IFLA_IFNAME, peer)
				m.attrU32(syscall.IFLA_NET_NS_PID, uint32(peerNetnsPID))
			})
		})
	})
	return do(syscall.RTM_NEWLINK, createFlags, m.b)
}

func linkAddBridge(name string) error {
	m := &msg{}
	m.raw(ifinfomsg(0, 0, 0))
	m.attrStr(syscall.IFLA_IFNAME, name)
	m.nest(syscall.IFLA_LINKINFO, func() { m.attrStr(iflaInfoKind, "bridge") })
	return do(syscall.RTM_NEWLINK, createFlags, m.b)
}

func linkSetMaster(index, master int) error {
	m := &msg{}
	m.raw(ifinfomsg(int32(index), 0, 0))
	m.attrU32(syscall.IFLA_MASTER, uint32(master))
	return do(syscall.RTM_NEWLINK, reqFlags, m.b)
}

func linkSetUp(index int) error {
	m := &msg{}
	m.raw(ifinfomsg(int32(index), syscall.IFF_UP, syscall.IFF_UP))
	return do(syscall.RTM_NEWLINK, reqFlags, m.b)
}

func linkDel(index int) error {
	m := &msg{}
	m.raw(ifinfomsg(int32(index), 0, 0))
	return do(syscall.RTM_DELLINK, reqFlags, m.b)
}

func addrAdd(index int, ip net.IP, prefix int) error {
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("%v is not an IPv4 address", ip)
	}
	m := &msg{}
	m.raw(ifaddrmsg(uint8(prefix), index))
	m.attr(syscall.IFA_LOCAL, ip4)
	m.attr(syscall.IFA_ADDRESS, ip4)
	return do(syscall.RTM_NEWADDR, createFlags, m.b)
}

func routeAddDefault(gw net.IP, index int) error {
	gw4 := gw.To4()
	if gw4 == nil {
		return fmt.Errorf("%v is not an IPv4 address", gw)
	}
	m := &msg{}
	m.raw(rtmsg())
	m.attr(syscall.RTA_GATEWAY, gw4)
	m.attrU32(syscall.RTA_OIF, uint32(index))
	return do(syscall.RTM_NEWROUTE, createFlags, m.b)
}

func ifindex(name string) (int, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return 0, err
	}
	return ifc.Index, nil
}
