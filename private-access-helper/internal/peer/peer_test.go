package peer

import (
	"net/netip"
	"testing"
)

func TestLeaseLimits(t *testing.T) {
	p := Profile{ServiceOrigin: "https://10.203.77.1", VIP: netip.MustParseAddr("10.203.77.1"), Endpoint: netip.MustParseAddrPort("192.0.2.17:443"), ClientPool: netip.MustParsePrefix("10.203.77.0/24")}
	for _, tc := range []struct {
		addr string
		ttl  int
		ok   bool
	}{{"10.203.77.8/32", 60, true}, {"10.203.77.1/32", 60, false}, {"0.0.0.0/0", 60, false}, {"10.204.77.8/32", 60, false}, {"10.203.77.8/32", 301, false},
		{"10.203.77.0/32", 60, false}, {"10.203.77.255/32", 60, false}, {"10.203.77.2/32", 300, true}} {
		if (p.Validate(Grant{netip.MustParsePrefix(tc.addr), tc.ttl}) == nil) != tc.ok {
			t.Errorf("%v", tc)
		}
	}
}

func TestProfileBoundaries(t *testing.T) {
	p := Profile{
		ServiceOrigin: "https://10.203.77.6",
		VIP:           netip.MustParseAddr("10.203.77.6"),
		Endpoint:      netip.MustParseAddrPort("192.0.2.17:443"),
		ClientPool:    netip.MustParsePrefix("10.203.77.4/30"),
	}
	grant := Grant{netip.MustParsePrefix("10.203.77.5/32"), 60}
	if err := p.Validate(grant); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"10.203.77.4/32", "10.203.77.7/32"} {
		if p.Validate(Grant{netip.MustParsePrefix(ip), 60}) == nil {
			t.Errorf("accepted reserved address %s", ip)
		}
	}
	for _, cidr := range []string{"10.203.77.0/30", "10.203.77.5/30", "10.203.76.0/23", "10.203.77.4/31"} {
		invalid := p
		invalid.ClientPool = netip.MustParsePrefix(cidr)
		if invalid.Validate(grant) == nil {
			t.Errorf("accepted pool %s", cidr)
		}
	}
	for _, endpoint := range []string{"0.0.0.0:443", "0.1.2.3:443", "10.203.77.5:443", "[::1]:443",
		"127.0.0.2:443", "169.254.0.1:443", "224.0.0.1:443", "240.1.2.3:443", "192.0.2.17:0"} {
		invalid := p
		invalid.Endpoint = netip.MustParseAddrPort(endpoint)
		if invalid.Validate(grant) == nil {
			t.Errorf("accepted endpoint %s", endpoint)
		}
	}
}
