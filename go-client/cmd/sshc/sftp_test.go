//go:build darwin || linux
// +build darwin linux

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

type pipeRWC struct {
	io.Reader
	io.WriteCloser
}

// newTestShell wires an sftp client to an in-process sftp server over pipes,
// so the shell commands can be exercised without an SSH server.
func newTestShell(t *testing.T, cwd string) (*sftpShell, *bytes.Buffer) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	server, err := sftp.NewServer(pipeRWC{c2sR, s2cW})
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	client, err := sftp.NewClientPipe(s2cR, c2sW)
	if err != nil {
		t.Fatal(err)
	}
	// Close the server->client pipe first so the client's read loop sees EOF;
	// otherwise client.Close() waits on that loop forever.
	t.Cleanup(func() { s2cW.Close(); client.Close(); server.Close() })
	out := &bytes.Buffer{}
	return &sftpShell{client: client, cwd: cwd, out: out}, out
}

func run(t *testing.T, s *sftpShell, line string) {
	t.Helper()
	if _, err := s.exec(line); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
}

func TestSftpShellRoundTrip(t *testing.T) {
	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	localRoot := t.TempDir()
	sh, out := newTestShell(t, remoteRoot)

	src := filepath.Join(localRoot, "hello world.txt")
	if err := os.WriteFile(src, []byte("hello sftp"), 0o644); err != nil {
		t.Fatal(err)
	}

	run(t, sh, "mkdir sub")
	run(t, sh, "cd sub")
	if sh.cwd != filepath.Join(remoteRoot, "sub") {
		t.Fatalf("cwd = %s", sh.cwd)
	}
	run(t, sh, `put "`+src+`"`)
	if b, err := os.ReadFile(filepath.Join(remoteRoot, "sub", "hello world.txt")); err != nil || string(b) != "hello sftp" {
		t.Fatalf("uploaded content = %q, err = %v", b, err)
	}

	out.Reset()
	run(t, sh, "ls -l")
	if !strings.Contains(out.String(), "hello world.txt") {
		t.Fatalf("ls output missing file: %q", out.String())
	}

	dst := filepath.Join(localRoot, "downloaded.txt")
	run(t, sh, `get "hello world.txt" `+dst)
	if b, err := os.ReadFile(dst); err != nil || string(b) != "hello sftp" {
		t.Fatalf("downloaded content = %q, err = %v", b, err)
	}

	run(t, sh, `rename "hello world.txt" renamed.txt`)
	if _, err := os.Stat(filepath.Join(remoteRoot, "sub", "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	run(t, sh, "rm renamed.txt")
	run(t, sh, "cd ..")
	run(t, sh, "rmdir sub")
	if _, err := os.Stat(filepath.Join(remoteRoot, "sub")); !os.IsNotExist(err) {
		t.Fatalf("sub should be removed, stat err = %v", err)
	}

	if quit, _ := sh.exec("bye"); !quit {
		t.Fatal("bye should quit")
	}
	if _, err := sh.exec("nosuchcmd"); err == nil {
		t.Fatal("unknown command should return an error")
	}
}
