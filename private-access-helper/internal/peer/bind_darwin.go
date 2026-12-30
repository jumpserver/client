package peer

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/conn"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Direct mode is a local opt-in. Never apply server-supplied system routes.
// Only the outer UDP socket for the administrator-pinned endpoint is scoped.
type scopedUDP struct {
	conn.Bind
	mu     sync.Mutex
	socket *net.UDPConn
	remote netip.AddrPort
}

func (p Profile) Bind() conn.Bind {
	b := conn.NewDefaultBind()
	if !p.DirectUDP {
		return b
	}
	return &scopedUDP{Bind: b, remote: p.Endpoint}
}

func uplink(routes []byte) (string, error) {
	for _, line := range bytes.Split(routes, []byte{10}) {
		fields := strings.Fields(string(line))
		if len(fields) < 4 || fields[0] != "default" || !strings.Contains(fields[2], "G") || !strings.HasPrefix(fields[3], "en") {
			continue
		}
		if ip, err := netip.ParseAddr(fields[1]); err == nil && ip.Is4() {
			return fields[3], nil
		}
	}
	return "", errors.New("no IPv4 physical default route")
}
func (b *scopedUDP) BatchSize() int { return 1 }
func (b *scopedUDP) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.socket != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	routes, err := exec.CommandContext(ctx, "/usr/sbin/netstat", "-rn", "-f", "inet").Output()
	if err != nil {
		return nil, 0, err
	}
	name, err := uplink(routes)
	if err != nil {
		return nil, 0, err
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, 0, err
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: int(port)})
	if err != nil {
		return nil, 0, err
	}
	raw, err := c.SyscallConn()
	if err == nil {
		var sockErr error
		err = raw.Control(func(fd uintptr) {
			sockErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
		})
		if err == nil {
			err = sockErr
		}
	}
	if err != nil {
		c.Close()
		return nil, 0, err
	}
	b.socket = c
	recv := func(bufs [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		for {
			n, src, err := c.ReadFromUDPAddrPort(bufs[0])
			if err != nil {
				return 0, err
			}
			if src != b.remote {
				continue
			}
			ep, err := b.ParseEndpoint(src.String())
			if err != nil {
				return 0, err
			}
			eps[0] = ep
			sizes[0] = n
			return 1, nil
		}
	}
	return []conn.ReceiveFunc{recv}, uint16(c.LocalAddr().(*net.UDPAddr).Port), nil
}
func (b *scopedUDP) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.socket == nil {
		return nil
	}
	c := b.socket
	b.socket = nil
	return c.Close()
}
func (b *scopedUDP) Send(bufs [][]byte, ep conn.Endpoint) error {
	b.mu.Lock()
	c := b.socket
	b.mu.Unlock()
	if c == nil {
		return net.ErrClosed
	}
	if ep.DstToString() != b.remote.String() {
		return errors.New("unexpected WireGuard destination")
	}
	for _, buf := range bufs {
		if _, err := c.WriteToUDPAddrPort(buf, b.remote); err != nil {
			return err
		}
	}
	return nil
}
