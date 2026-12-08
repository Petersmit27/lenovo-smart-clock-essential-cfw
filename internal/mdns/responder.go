package mdns

import (
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	port     = 5353
	addrPoll = 5 * time.Second
)

var group = netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 251}), port)

// Responder answers on one interface. It has a socket only while the
// interface has an IPv4 address, and opens a new one when that changes.
type Responder struct {
	// Debugf, when set, gets a line per answered query.
	Debugf func(format string, args ...any)

	iface   string
	mu      sync.Mutex
	zone    zone
	conn    *net.UDPConn
	failing bool
	closed  bool
}

func New(iface, host string, services ...Service) *Responder {
	return &Responder{iface: iface, zone: zone{host: host, services: services}}
}

// Run watches the interface's address until Close.
func (r *Responder) Run() {
	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		if addr := interfaceAddr(r.iface); addr != r.zone.addr {
			r.reopen(addr)
		}
		r.mu.Unlock()
		time.Sleep(addrPoll)
	}
}

// Set changes the host name and the services. It says goodbye for the
// records that are gone and announces the rest.
func (r *Responder) Set(host string, services ...Service) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.zone
	r.zone.host, r.zone.services = host, services
	if r.conn == nil {
		return
	}
	if gone := withdrawn(old.records(), r.zone.records()); len(gone) > 0 {
		r.conn.WriteToUDPAddrPort(goodbye(gone), group)
		log.Printf("mdns: goodbye sent for %d records of %s.local", len(gone), old.host)
	}
	r.announce()
}

// Close says goodbye for every record and closes the socket.
func (r *Responder) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.conn != nil {
		r.conn.WriteToUDPAddrPort(goodbye(r.zone.records()), group)
		r.conn.Close()
		r.conn = nil
	}
}

func (r *Responder) reopen(addr netip.Addr) {
	if r.conn != nil {
		r.conn.Close()
		r.conn = nil
	}
	r.zone.addr = addr
	if !addr.IsValid() {
		log.Printf("mdns: %s has no address, not answering", r.iface)
		return
	}
	conn, err := listen(r.iface)
	if err != nil {
		if !r.failing {
			log.Printf("mdns: %v; trying again every %s", err, addrPoll)
		}
		r.failing, r.zone.addr = true, netip.Addr{}
		return
	}
	r.failing = false
	r.conn = conn
	go r.read(conn)
	r.announce()
}

// announce sends the records twice, a second apart. The second time it
// sends what is current by then, so that records withdrawn in between are
// not announced again after their goodbye.
func (r *Responder) announce() {
	conn := r.conn
	if _, err := conn.WriteToUDPAddrPort(announcement(r.zone.records()), group); err != nil {
		log.Printf("mdns: %v", err)
		return
	}
	var types []string
	for _, s := range r.zone.services {
		types = append(types, s.Type)
	}
	log.Printf("mdns: %s.local announced at %s on %s, services: %s", r.zone.host, r.zone.addr, r.iface, strings.Join(types, ", "))
	go func() {
		time.Sleep(time.Second)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.conn == conn {
			conn.WriteToUDPAddrPort(announcement(r.zone.records()), group)
		}
	}()
}

func (r *Responder) read(conn *net.UDPConn) {
	buf := make([]byte, 9000)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		r.mu.Lock()
		z := r.zone
		r.mu.Unlock()
		legacy := from.Port() != port
		reply := z.reply(buf[:n], legacy)
		if reply == nil {
			continue
		}
		to := group
		if legacy {
			to = from
		}
		if _, err := conn.WriteToUDPAddrPort(reply, to); err != nil {
			log.Printf("mdns: %v", err)
		} else if r.Debugf != nil {
			r.Debugf("mdns: query from %s answered with %d bytes to %s", from, len(reply), to)
		}
	}
}

// listen binds 0.0.0.0:5353, joins the group on the interface and sends
// multicast through it, with the IP TTL of 255 that RFC 6762 asks for.
func listen(iface string) (*net.UDPConn, error) {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenMulticastUDP("udp4", ifi, net.UDPAddrFromAddrPort(group))
	if err != nil {
		return nil, err
	}
	raw, err := conn.SyscallConn()
	if err == nil {
		raw.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, 255)
		})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// interfaceAddr gives the interface's first IPv4 address, or the zero Addr.
func interfaceAddr(iface string) netip.Addr {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return netip.Addr{}
	}
	addrs, _ := ifi.Addrs()
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(ipnet.IP.To4()); ok {
				return ip
			}
		}
	}
	return netip.Addr{}
}
