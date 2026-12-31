package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jumpserver/client/private-access-helper/internal/peer"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

func TestLeaseTTL(t *testing.T) {
	started := time.Now().Add(-2 * time.Second)
	server := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	expires := server.Add(300 * time.Second)
	ttl := 300
	for _, value := range []int{leaseTTL(&ttl, expires, started, ""), leaseTTL(nil, expires, started, server.Format(http.TimeFormat))} {
		if value < 296 || value > 298 {
			t.Fatalf("unexpected remaining lease %d", value)
		}
	}
	ttl = 301
	if leaseTTL(&ttl, expires, started, "") != 0 || leaseTTL(nil, time.Now().Add(-time.Minute), started, "") >= 1 {
		t.Fatal("accepted invalid duration or expired legacy lease")
	}
}

// Keep the actual UDP traffic on loopback without exempting test profiles
// from production endpoint validation.
type testBind struct{ conn.Bind }

func (b testBind) ParseEndpoint(value string) (conn.Endpoint, error) {
	return b.Bind.ParseEndpoint(strings.Replace(value, "192.0.2.17:", "127.0.0.1:", 1))
}

// Exercise a real encrypted UDP handshake and both pinned TCP destinations without a system route.
func TestEncryptedPrivateAccess(t *testing.T) {
	vip := netip.MustParseAddr("10.203.77.1")
	local := netip.MustParseAddr("10.203.77.2")
	serverKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nic, stack, err := netstack.CreateNetTUN([]netip.Addr{vip}, nil, 1280)
	if err != nil {
		t.Fatal(err)
	}
	d := device.NewDevice(nic, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer d.Close()
	if err = d.IpcSet(fmt.Sprintf("private_key=%x\nlisten_port=0\n", serverKey.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err = d.Up(); err != nil {
		t.Fatal(err)
	}
	settings, err := d.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(settings, "listen_port=")
	if !ok {
		t.Fatal("missing UDP listen port")
	}
	port, err := strconv.ParseUint(strings.SplitN(rest, "\n", 2)[0], 10, 16)
	if err != nil {
		t.Fatal(err)
	}

	certKey, certPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "private-access-test"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{vip.AsSlice()}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, certKey, certPriv)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := stack.ListenTCPAddrPort(netip.AddrPortFrom(vip, 443))
	if err != nil {
		t.Fatal(err)
	}
	inner := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/users/profile/" || r.Header.Get("Authorization") != "Bearer test-only" {
			w.WriteHeader(403)
		}
	})}
	go inner.Serve(tls.NewListener(svc, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: certPriv}}}))
	defer inner.Close()
	ssh, err := stack.ListenTCPAddrPort(netip.AddrPortFrom(vip, 2222))
	if err != nil {
		t.Fatal(err)
	}
	defer ssh.Close()
	go func() {
		c, err := ssh.Accept()
		if err == nil {
			defer c.Close()
			fmt.Fprint(c, "SSH-2.0-test-koko\r\n")
		}
	}()
	var released atomic.Bool
	p := peer.Profile{VIP: vip, ServiceOrigin: "https://" + vip.String(), Endpoint: netip.AddrPortFrom(netip.MustParseAddr("192.0.2.17"), uint16(port)), ClientPool: netip.MustParsePrefix("10.203.77.0/24"), ServerKey: base64.StdEncoding.EncodeToString(serverKey.PublicKey().Bytes())}
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != leasePath || r.Header.Get("Authorization") != "Bearer test-only" {
			w.WriteHeader(403)
			return
		}
		if r.Method == "DELETE" {
			released.Store(true)
			w.WriteHeader(204)
			return
		}
		var v map[string]string
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&v) != nil {
			w.WriteHeader(400)
			return
		}
		key, err := base64.StdEncoding.DecodeString(v["public_key"])
		if err != nil || len(key) != 32 {
			w.WriteHeader(400)
			return
		}
		if err = d.IpcSet(fmt.Sprintf("public_key=%x\nallowed_ip=%s/32\n", key, local)); err != nil {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"address": local.String() + "/32", "endpoint": p.Endpoint, "allowed_ips": []string{vip.String() + "/32"}, "server_public_key": p.ServerKey, "service_url": p.ServiceOrigin, "expires_at": time.Now().Add(time.Minute)})
	}))
	defer issuer.Close()
	p.AuthOrigin = issuer.URL
	p.CAPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) + string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuer.Certificate().Raw}))
	if err := check(p, "test-only", testBind{p.Bind()}); err != nil {
		t.Fatal(err)
	}
	if !released.Load() {
		t.Fatal("test lease not released")
	}
}
