// JumpServer's macOS helper configures one point-to-point WireGuard interface.
// Only the /32 chosen by the local administrator is ever routed.
package main

import (
	"bufio"
	"bytes"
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

const (
	profilePath = "/Library/Application Support/JumpServer/private-access.json"
	helperPath  = "/Library/PrivilegedHelperTools/org.jumpserver.private-access"
	policyPath  = "/private/etc/sudoers.d/jumpserver-private-access"
	lockPath    = "/private/var/run/jumpserver-private-access.lock"
)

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

func acquire(path string) (*os.File, error) {
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil || !unchanged(path, info) {
		lock.Close()
		return nil, errors.New("private access is busy or the lock is invalid")
	}
	return lock, nil
}

type command struct {
	peer.Grant
	Status bool  `json:"status,omitempty"`
	Direct *bool `json:"direct_udp,omitempty"`
}

func run() error {
	if os.Geteuid() != 0 || len(os.Args) != 2 || (os.Args[1] != "serve" && os.Args[1] != "uninstall") {
		return errors.New("invoke the installed helper with serve or uninstall as administrator")
	}
	os.Clearenv() // wireguard-go accepts process environment overrides, including TUN name output.
	syscall.Umask(0077)
	// Uninstall and tunnel startup must never run concurrently.
	lock, err := acquire(lockPath)
	if err != nil {
		return err
	}
	defer lock.Close()
	if os.Args[1] == "uninstall" {
		if err := removeInstallation(policyPath, profilePath, helperPath); err != nil {
			return err
		}
		return os.Remove(lockPath)
	}
	installed, err := os.Lstat(helperPath)
	if err != nil {
		return err
	}
	profile, err := os.Lstat(profilePath)
	if err != nil {
		return err
	}
	p, err := loadProfile()
	if err != nil {
		return err
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// A non-reading client must not stall lease expiry by filling stdout.
	messages := make(chan any, 4)
	defer close(messages)
	outputClosed := make(chan struct{})
	go func() {
		defer close(outputClosed)
		enc := json.NewEncoder(os.Stdout)
		for message := range messages {
			if enc.Encode(message) != nil {
				return
			}
		}
	}()
	reply := func(msg any) error {
		select {
		case messages <- msg:
			return nil
		default:
			return errors.New("private access client not reading replies")
		}
	}
	if err = reply(map[string]string{"control": "v1", "public_key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())}); err != nil {
		return err
	}
	updates := make(chan command)
	go func() {
		defer close(updates)
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 1024), 1024)
		for scanner.Scan() {
			var g command
			if json.Unmarshal(scanner.Bytes(), &g) != nil {
				return
			}
			updates <- g
		}
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	watch := time.NewTicker(3 * time.Second)
	defer watch.Stop()
	var d *device.Device
	var address netip.Prefix
	defer func() {
		if d != nil {
			d.Close()
		}
	}()
	for {
		select {
		case <-outputClosed:
			return errors.New("private access client stopped reading replies")
		case <-watch.C:
			if !unchanged(helperPath, installed) || !unchanged(profilePath, profile) {
				return errors.New("private access installation changed")
			}
		case <-timer.C:
			return errors.New("private-access lease expired")
		case g, ok := <-updates:
			if !ok {
				return nil
			}
			if g.Status {
				if d == nil || g.Direct != nil || g.Grant != (peer.Grant{}) {
					return errors.New("invalid status request")
				}
				var buf bytes.Buffer
				err := d.IpcGetOperation(&buf)
				stats, parseErr := readCounters(buf.Bytes())
				clear(buf.Bytes())
				if err != nil || parseErr != nil {
					if err := reply(map[string]bool{"unavailable": true}); err != nil {
						return err
					}
				} else if err := reply(stats); err != nil {
					return err
				}
				// Status is read-only. Do not reset the lease timer.
				continue
			}
			if err := p.Validate(g.Grant); err != nil {
				return err
			}
			if d == nil {
				// The local user's choice scopes only our outer UDP socket.
				// The administrator-pinned peer, port and /32 never change.
				if g.Direct != nil {
					p.DirectUDP = *g.Direct
				}
				address = g.Address
				nic, openErr := openDevice(p, key, address.Addr())
				if openErr != nil {
					return openErr
				}
				d = nic
			} else if g.Address != address || g.Direct != nil {
				return errors.New("lease address changed")
			}
			timer.Reset(time.Duration(g.TTL) * time.Second)
			if err = reply(map[string]bool{"ready": true}); err != nil {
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
