//go:build darwin || linux
// +build darwin linux

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const sftpTransportEnv = "JMS_SFTP_TRANSPORT"

// OpenSSH provides the interactive client and runs this executable via -S
// for the SSH transport. Keep the password out of sftp's arguments and environment.
func runSFTP(c connection) error {
	port, err := strconv.ParseUint(c.Port, 10, 16)
	if err != nil || port == 0 {
		return fmt.Errorf("invalid SFTP port")
	}
	host := c.Host
	if strings.Contains(host, ":") {
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			c.Host = host[1 : len(host)-1]
		}
		if net.ParseIP(c.Host) == nil {
			return fmt.Errorf("invalid SFTP host")
		}
		host = "[" + c.Host + "]"
	}
	helper, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := exec.Command("sftp", "-S", helper, "-P", c.Port, "--", c.Username+"@"+host)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), sftpTransportEnv+"=1")
	cmd.ExtraFiles = []*os.File{r}
	err = cmd.Start()
	r.Close()
	if err != nil {
		w.Close()
		return err
	}
	err = json.NewEncoder(w).Encode(c)
	w.Close()
	if waitErr := cmd.Wait(); waitErr != nil {
		return waitErr
	}
	return err
}

func runSFTPTransport() error {
	// The first ExtraFiles entry is inherited as fd 3 by sftp and its -S child.
	r := os.NewFile(3, "sftp-connection")
	var c connection
	err := json.NewDecoder(r).Decode(&c)
	r.Close()
	if err != nil {
		return err
	}
	client, err := c.dial()
	if err != nil {
		return err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	in, err := session.StdinPipe()
	if err != nil {
		return err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return err
	}
	if err := session.RequestSubsystem("sftp"); err != nil {
		return err
	}
	go func() {
		io.Copy(in, os.Stdin)
		in.Close()
	}()
	// Drain the server's diagnostics before exiting, even if it closes immediately.
	stderrDone := make(chan struct{})
	go func() {
		io.Copy(os.Stderr, stderr)
		close(stderrDone)
	}()
	_, err = io.Copy(os.Stdout, out)
	if err == nil {
		<-stderrDone
	}
	return err
}
