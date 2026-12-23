//go:build darwin || linux
// +build darwin linux

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Exercise both the original command and the helper re-executed by sftp -S.
func TestMain(m *testing.M) {
	if os.Getenv("GO_TEST_SSHC") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestSFTPRequestsSubsystemWithoutShellFallback(t *testing.T) {
	if _, err := exec.LookPath("sftp"); err != nil {
		t.Skip("OpenSSH sftp is required")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if c.User() != "JMS-test" || string(password) != "test-token" {
			return nil, fmt.Errorf("unexpected credentials")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(10 * time.Second)
	listener.SetDeadline(deadline)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, os.Args[0], "sftp", "JMS-test@127.0.0.1", "-p", port, "-P", "test-token")
	cmd.Env = append(os.Environ(), "GO_TEST_SSHC=1")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	server, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go ssh.DiscardRequests(requests)
	channel := <-channels
	if channel == nil || channel.ChannelType() != "session" {
		t.Fatal("expected an SSH session")
	}
	stream, reqs, err := channel.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	req := <-reqs
	var payload struct{ Name string }
	if req == nil || req.Type != "subsystem" || ssh.Unmarshal(req.Payload, &payload) != nil || payload.Name != "sftp" {
		t.Fatalf("expected sftp subsystem as first request, got %v", req)
	}
	if err := req.Reply(false, nil); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || !strings.Contains(output.String(), "subsystem request failed") {
		t.Fatalf("rejected subsystem: %v, output %q", err, output.String())
	}
}
