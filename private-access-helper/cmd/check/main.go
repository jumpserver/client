// Command check exercises the desktop lease API and two fixed JumpServer services without root.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jumpserver/client/private-access-helper/internal/peer"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

const leasePath = "/api/v1/authentication/private-access/lease/"

func api(c *http.Client, method, target, token string, data []byte) (*http.Response, error) {
	req, err := http.NewRequest(method, target, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		return nil, fmt.Errorf("%s %s returned %d", method, req.URL.EscapedPath(), res.StatusCode)
	}
	return res, nil
}

func run() (err error) {
	if len(os.Args) != 2 {
		return errors.New("usage: check PROFILE.json < token-file (private-access desktop OAuth token)")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		return err
	}
	var p peer.Profile
	if err = json.Unmarshal(raw, &p); err != nil {
		return err
	}
	raw, err = io.ReadAll(io.LimitReader(os.Stdin, 8193))
	if err != nil || len(raw) > 8192 {
		return errors.New("invalid token input")
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return errors.New("empty token")
	}
	return check(p, token, p.Bind())
}

// Subtract the entire round trip. Older Core versions return only expires_at.
func leaseTTL(ttl *int, expires, started time.Time, date string) int {
	if expires.IsZero() {
		return 0
	}
	if ttl != nil {
		if *ttl < 1 || *ttl > 300 {
			return 0
		}
		return int((time.Duration(*ttl)*time.Second - time.Since(started)).Seconds())
	}
	if server, err := http.ParseTime(date); err == nil {
		return int((expires.Sub(server) - time.Since(started)).Seconds())
	}
	return int(time.Until(expires).Seconds())
}

func check(p peer.Profile, token string, bind conn.Bind) (err error) {
	auth, err := url.Parse(p.AuthOrigin)
	if err != nil || auth.Scheme != "https" || auth.User != nil || auth.Host == "" || auth.Path != "" || auth.RawQuery != "" || auth.Fragment != "" || p.ServiceOrigin != "https://"+p.VIP.String() {
		return errors.New("expected a public HTTPS origin and a private HTTPS VIP")
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return err
	}
	if p.CAPEM != "" && !roots.AppendCertsFromPEM([]byte(p.CAPEM)) {
		return errors.New("invalid profile CA")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
	c := &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"public_key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())})
	if err != nil {
		return err
	}
	started := time.Now()
	res, err := api(c, "POST", p.AuthOrigin+leasePath, token, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	defer func() {
		r, releaseErr := api(c, "DELETE", p.AuthOrigin+leasePath, token, nil)
		if r != nil {
			r.Body.Close()
		}
		if err == nil {
			err = releaseErr
		}
	}()
	var lease struct {
		Address  netip.Prefix   `json:"address"`
		Endpoint netip.AddrPort `json:"endpoint"`
		Allowed  []string       `json:"allowed_ips"`
		Key      string         `json:"server_public_key"`
		Service  string         `json:"service_url"`
		Expires  time.Time      `json:"expires_at"`
		TTL      *int           `json:"ttl_seconds"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&lease); err != nil {
		return err
	}
	ttl := leaseTTL(lease.TTL, lease.Expires, started, res.Header.Get("Date"))
	if err = p.Validate(peer.Grant{Address: lease.Address, TTL: ttl}); err != nil {
		return err
	}
	if lease.Endpoint != p.Endpoint || lease.Key != p.ServerKey || lease.Service != p.ServiceOrigin || len(lease.Allowed) != 1 || lease.Allowed[0] != p.VIP.String()+"/32" {
		return errors.New("lease differs from installed profile")
	}
	fmt.Println("Desktop lease granted")
	nic, stack, err := netstack.CreateNetTUN([]netip.Addr{lease.Address.Addr()}, nil, 1280)
	if err != nil {
		return err
	}
	d := device.NewDevice(nic, bind, device.NewLogger(device.LogLevelSilent, ""))
	defer d.Close()
	if err = p.Configure(d, key); err != nil {
		return err
	}
	if err = d.Up(); err != nil {
		return err
	}
	privateTransport := tr.Clone()
	privateTransport.DialContext = stack.DialContext
	priv := *c
	priv.Transport = privateTransport
	// The authority and individual service checks each use the right transport.
	res, err = api(&priv, "GET", p.ServiceOrigin+"/api/v1/users/profile/", token, nil)
	if err != nil {
		return fmt.Errorf("private profile: %w", err)
	}
	res.Body.Close()
	fmt.Println("Private HTTPS profile reached")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ssh, err := stack.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(p.VIP, 2222))
	if err != nil {
		return err
	}
	defer ssh.Close()
	ssh.SetReadDeadline(time.Now().Add(4 * time.Second))
	banner, err := bufio.NewReaderSize(ssh, 256).ReadSlice('\n')
	if err != nil || !bytes.HasPrefix(banner, []byte("SSH-2.0-")) {
		return errors.New("KoKo SSH greeting missing")
	}
	fmt.Println("Private KoKo SSH service reached")
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
