// JumpServer's macOS helper configures one point-to-point WireGuard interface.
// Only the /32 chosen by the local administrator is ever routed.
package main

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jumpserver/client/private-access-helper/internal/peer"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

const profilePath = "/Library/Application Support/JumpServer/private-access.json"

func loadProfile() (p peer.Profile, err error) {
	for _, path := range []string{filepath.Dir(profilePath), profilePath} {
		i, err := os.Lstat(path)
		if err != nil {
			return p, err
		}
		if i.Sys().(*syscall.Stat_t).Uid != 0 || i.Mode().Perm()&022 != 0 || i.Mode()&os.ModeSymlink != 0 {
			return p, errors.New("profile must be administrator owned")
		}
	}
	b, err := os.ReadFile(profilePath)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p)
	return p, err
}

func openDevice(p peer.Profile, key *ecdh.PrivateKey, address netip.Addr) (d *device.Device, err error) {
	nic, err := tun.CreateTUN("utun", 1280)
	if err != nil {
		return nil, err
	}
	name, err := nic.Name()
	if err != nil {
		nic.Close()
		return nil, err
	}
	d = device.NewDevice(nic, p.Bind(), device.NewLogger(device.LogLevelSilent, ""))
	defer func() {
		if err != nil {
			d.Close()
		}
	}()
	if err = p.Configure(d, key); err != nil {
		return d, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	// Darwin installs the peer host route when assigning the remote end of a point-to-point address.
	if err = exec.CommandContext(ctx, "/sbin/ifconfig", name, "inet", address.String(), p.VIP.String(), "netmask", "255.255.255.255", "up").Run(); err != nil {
		return d, fmt.Errorf("assigning private interface: %w", err)
	}
	err = d.Up()
	return d, err
}

func run() error {
	if os.Geteuid() != 0 || len(os.Args) != 2 || os.Args[1] != "serve" {
		return errors.New("invoke the installed helper with serve")
	}
	os.Clearenv() // wireguard-go accepts process environment overrides, including TUN name output.
	syscall.Umask(0077)
	// Only one user's process may own the VIP's point-to-point route at a time.
	lock, err := os.OpenFile("/private/var/run/jumpserver-private-access.lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("a private access helper is already running")
	}
	p, err := loadProfile()
	if err != nil {
		return err
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	reply := json.NewEncoder(os.Stdout)
	if err = reply.Encode(map[string]string{"public_key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())}); err != nil {
		return err
	}
	updates := make(chan peer.Grant)
	go func() {
		defer close(updates)
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 1024), 1024)
		for scanner.Scan() {
			var g peer.Grant
			if json.Unmarshal(scanner.Bytes(), &g) != nil {
				return
			}
			updates <- g
		}
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	var d *device.Device
	var address netip.Prefix
	defer func() {
		if d != nil {
			d.Close()
		}
	}()
	for {
		select {
		case <-timer.C:
			return errors.New("private-access lease expired")
		case g, ok := <-updates:
			if !ok {
				return nil
			}
			if err := p.Validate(g); err != nil {
				return err
			}
			if d == nil {
				address = g.Address
				nic, openErr := openDevice(p, key, address.Addr())
				if openErr != nil {
					return openErr
				}
				d = nic
			} else if g.Address != address {
				return errors.New("lease address changed")
			}
			timer.Reset(time.Duration(g.TTL) * time.Second)
			if err = reply.Encode(map[string]bool{"ready": true}); err != nil {
				return err
			}
		}
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
