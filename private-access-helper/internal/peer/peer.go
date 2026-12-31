package peer

import (
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"

	"golang.zx2c4.com/wireguard/device"
)

type Profile struct {
	DirectUDP     bool           `json:"direct_udp,omitempty"`
	AuthOrigin    string         `json:"auth_origin"`
	ServiceOrigin string         `json:"service_origin"`
	CAPEM         string         `json:"ca_pem"`
	VIP           netip.Addr     `json:"vip"`
	Endpoint      netip.AddrPort `json:"endpoint"`
	ClientPool    netip.Prefix   `json:"client_pool"`
	ServerKey     string         `json:"server_public_key"`
}

type Grant struct {
	Address netip.Prefix `json:"address"`
	TTL     int          `json:"ttl_seconds"`
}

func (p Profile) usable(ip netip.Addr) bool {
	n := p.ClientPool
	if !n.Addr().Is4() || !n.Addr().IsPrivate() || n.Bits() < 24 || n.Bits() > 30 || n != n.Masked() ||
		!n.Contains(ip) || ip == n.Addr() {
		return false
	}
	// A /24 or narrower pool's broadcast address differs only in the final octet.
	last := n.Addr().As4()
	last[3] |= byte((1 << (32 - n.Bits())) - 1)
	return ip != netip.AddrFrom4(last)
}

func (p Profile) Validate(g Grant) error {
	ep := p.Endpoint.Addr()
	if !p.usable(p.VIP) || !ep.Is4() || ep.As4()[0] == 0 || ep.As4()[0] >= 224 ||
		ep.IsLoopback() || ep.IsLinkLocalUnicast() || p.Endpoint.Port() == 0 || p.ClientPool.Contains(ep) ||
		p.ServiceOrigin != "https://"+p.VIP.String() {
		return errors.New("invalid local private-access profile")
	}
	if g.Address.Bits() != 32 || !p.usable(g.Address.Addr()) || g.Address.Addr() == p.VIP || g.TTL < 1 || g.TTL > 300 {
		return errors.New("lease address or lifetime outside local limits")
	}
	return nil
}

// Configure installs the single administrator-pinned remote peer and host route.
func (p Profile) Configure(d *device.Device, key *ecdh.PrivateKey) error {
	remote, err := base64.StdEncoding.Strict().DecodeString(p.ServerKey)
	if err != nil || len(remote) != 32 || base64.StdEncoding.EncodeToString(remote) != p.ServerKey {
		return errors.New("invalid server key")
	}
	pub, err := ecdh.X25519().NewPublicKey(remote)
	if err != nil {
		return errors.New("invalid server key")
	}
	if _, err := key.ECDH(pub); err != nil {
		return errors.New("invalid server key")
	}
	cfg := fmt.Sprintf("private_key=%x\npublic_key=%x\nendpoint=%s\nallowed_ip=%s/32\npersistent_keepalive_interval=25\n", key.Bytes(), remote, p.Endpoint, p.VIP)
	if err := d.IpcSet(cfg); err != nil {
		return errors.New("WireGuard configuration failed")
	}
	return nil
}
