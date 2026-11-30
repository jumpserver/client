//go:build darwin || linux
// +build darwin linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/pkg/sftp"
	"github.com/spf13/cobra"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/terminal"
)

const sftpHelp = `Available commands:
  ls [-l] [path]       List remote directory
  cd path              Change remote directory
  pwd                  Print remote working directory
  get remote [local]   Download a file
  put local [remote]   Upload a file
  mkdir path           Create remote directory
  rmdir path           Remove remote empty directory
  rm path              Remove remote file
  rename old new       Rename remote file or directory
  lls [path]           List local directory
  lcd path             Change local directory
  lpwd                 Print local working directory
  help | ?             Show this help
  exit | quit | bye    Quit
`

// sftpCmd: client sftp user@host -p port -P password
var sftpCmd = &cobra.Command{
	Use:   "sftp user@host",
	Short: "JMS KoKo interactive sftp tool",
	Long: `JMS KoKo sftp tool
For example:
client sftp root@127.0.0.1 -p 2222 -P password
`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		username, host := "", ""
		for _, arg := range args {
			if i := strings.LastIndex(arg, "@"); i > 0 && i < len(arg)-1 {
				username, host = arg[:i], arg[i+1:]
				break
			}
		}
		if username == "" || host == "" {
			_ = cmd.Help()
			os.Exit(1)
		}
		port, _ := cmd.Flags().GetString("port")
		if port == "" {
			port = "22"
		}
		secret, _ := cmd.Flags().GetString("password")
		identity, _ := cmd.Flags().GetString("identity")

		auths := make([]gossh.AuthMethod, 0, 2)
		if secret != "" {
			auths = append(auths, gossh.Password(secret))
		}
		if secret == "" && identity == "" {
			fmt.Fprintf(os.Stdout, "%s@%s's password: ", username, host)
			input, err := terminal.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stdout)
			if err != nil {
				fmt.Fprintf(os.Stderr, "read password: %s\n", err)
				os.Exit(1)
			}
			auths = append(auths, gossh.Password(string(input)))
		}
		if identity != "" {
			raw, err := os.ReadFile(identity)
			if err != nil {
				fmt.Fprintf(os.Stderr, "read identity file: %s\n", err)
				os.Exit(1)
			}
			signer, err := gossh.ParsePrivateKey(raw)
			if err != nil {
				fmt.Fprintf(os.Stderr, "parse identity file: %s\n", err)
				os.Exit(1)
			}
			auths = append(auths, gossh.PublicKeys(signer))
		}

		sshClient, err := gossh.Dial("tcp", net.JoinHostPort(host, port), &gossh.ClientConfig{
			User:              username,
			Auth:              auths,
			HostKeyCallback:   gossh.InsecureIgnoreHostKey(),
			Config:            gossh.Config{Ciphers: supportedCiphers, KeyExchanges: supportedKexAlgos},
			Timeout:           30 * time.Second,
			HostKeyAlgorithms: supportedHostKeyAlgos,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "dial err: %s\n", err)
			os.Exit(1)
		}
		defer sshClient.Close()

		sftpClient, err := sftp.NewClient(sshClient)
		if err != nil {
			fmt.Fprintf(os.Stderr, "start sftp subsystem err: %s\n", err)
			sshClient.Close()
			os.Exit(1)
		}
		defer sftpClient.Close()

		cwd, err := sftpClient.Getwd()
		if err != nil {
			cwd = "/"
		}
		sh := &sftpShell{client: sftpClient, cwd: cwd, out: os.Stdout}
		fmt.Fprintf(os.Stdout, "Connected to %s. Type 'help' for commands.\n", host)
		sh.loop(os.Stdin)
	},
}

func init() {
	sshCmd.AddCommand(sftpCmd)
}

type sftpShell struct {
	client *sftp.Client
	cwd    string
	out    io.Writer
}

func (s *sftpShell) loop(in io.Reader) {
	reader := bufio.NewReader(in)
	for {
		fmt.Fprint(s.out, "sftp> ")
		line, err := reader.ReadString('\n')
		if strings.TrimSpace(line) != "" {
			quit, execErr := s.exec(line)
			if execErr != nil {
				fmt.Fprintf(s.out, "error: %s\n", execErr)
			}
			if quit {
				return
			}
		}
		if err != nil {
			fmt.Fprintln(s.out)
			return
		}
	}
}

func (s *sftpShell) exec(line string) (bool, error) {
	fields, err := splitArgs(line)
	if err != nil {
		return false, err
	}
	if len(fields) == 0 {
		return false, nil
	}
	name, args := fields[0], fields[1:]
	switch name {
	case "exit", "quit", "bye":
		return true, nil
	case "help", "?":
		fmt.Fprint(s.out, sftpHelp)
	case "pwd":
		fmt.Fprintf(s.out, "Remote working directory: %s\n", s.cwd)
	case "lpwd":
		wd, err := os.Getwd()
		if err != nil {
			return false, err
		}
		fmt.Fprintf(s.out, "Local working directory: %s\n", wd)
	case "cd":
		if len(args) != 1 {
			return false, errors.New("usage: cd path")
		}
		target := s.remotePath(args[0])
		info, err := s.client.Stat(target)
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("%s: not a directory", target)
		}
		s.cwd = target
	case "lcd":
		if len(args) != 1 {
			return false, errors.New("usage: lcd path")
		}
		return false, os.Chdir(expandHome(args[0]))
	case "ls":
		return false, s.ls(args)
	case "lls":
		return false, s.lls(args)
	case "get":
		if len(args) < 1 || len(args) > 2 {
			return false, errors.New("usage: get remote [local]")
		}
		return false, s.get(args)
	case "put":
		if len(args) < 1 || len(args) > 2 {
			return false, errors.New("usage: put local [remote]")
		}
		return false, s.put(args)
	case "mkdir":
		if len(args) != 1 {
			return false, errors.New("usage: mkdir path")
		}
		return false, s.client.Mkdir(s.remotePath(args[0]))
	case "rmdir":
		if len(args) != 1 {
			return false, errors.New("usage: rmdir path")
		}
		return false, s.client.RemoveDirectory(s.remotePath(args[0]))
	case "rm":
		if len(args) != 1 {
			return false, errors.New("usage: rm path")
		}
		return false, s.client.Remove(s.remotePath(args[0]))
	case "rename", "mv":
		if len(args) != 2 {
			return false, errors.New("usage: rename old new")
		}
		return false, s.client.Rename(s.remotePath(args[0]), s.remotePath(args[1]))
	default:
		return false, fmt.Errorf("unknown command %q, type 'help' for commands", name)
	}
	return false, nil
}

func (s *sftpShell) remotePath(p string) string {
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	return path.Join(s.cwd, p)
}

func (s *sftpShell) ls(args []string) error {
	long := false
	target := s.cwd
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			long = long || strings.Contains(arg, "l")
			continue
		}
		target = s.remotePath(arg)
	}
	info, err := s.client.Stat(target)
	if err != nil {
		return err
	}
	entries := []os.FileInfo{info}
	if info.IsDir() {
		if entries, err = s.client.ReadDir(target); err != nil {
			return err
		}
	}
	printEntries(s.out, entries, long)
	return nil
}

func (s *sftpShell) lls(args []string) error {
	target := "."
	if len(args) > 0 {
		target = expandHome(args[len(args)-1])
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	infos := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			infos = append(infos, info)
		}
	}
	printEntries(s.out, infos, false)
	return nil
}

func printEntries(out io.Writer, entries []os.FileInfo, long bool) {
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		if long {
			fmt.Fprintf(out, "%s %10d %s %s\n", entry.Mode(), entry.Size(),
				entry.ModTime().Format("Jan _2 15:04"), name)
		} else {
			fmt.Fprintln(out, name)
		}
	}
}

func (s *sftpShell) get(args []string) error {
	remote := s.remotePath(args[0])
	info, err := s.client.Stat(remote)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s: is a directory (recursive transfer is not supported)", remote)
	}
	local := path.Base(remote)
	if len(args) == 2 {
		local = expandHome(args[1])
		if st, err := os.Stat(local); err == nil && st.IsDir() {
			local = filepath.Join(local, path.Base(remote))
		}
	}
	if abs, absErr := filepath.Abs(local); absErr == nil {
		local = abs
	}
	src, err := s.client.Open(remote)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.Create(local)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "Fetching %s to %s\n", remote, local)
	meter := newProgressMeter(s.out, path.Base(remote), info.Size())
	n, err := io.Copy(&progressWriter{w: dst, m: meter}, src)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	meter.finish()
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "Downloaded %s %s\n", humanBytes(n), meter.summary())
	return nil
}

func (s *sftpShell) put(args []string) error {
	local := expandHome(args[0])
	info, err := os.Stat(local)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s: is a directory (recursive transfer is not supported)", local)
	}
	remote := s.remotePath(filepath.Base(local))
	if len(args) == 2 {
		remote = s.remotePath(args[1])
		if st, err := s.client.Stat(remote); err == nil && st.IsDir() {
			remote = path.Join(remote, filepath.Base(local))
		}
	}
	src, err := os.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := s.client.Create(remote)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "Uploading %s to %s\n", local, remote)
	meter := newProgressMeter(s.out, filepath.Base(local), info.Size())
	n, err := io.Copy(dst, &progressReader{r: src, m: meter})
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	meter.finish()
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "Uploaded %s %s\n", humanBytes(n), meter.summary())
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// splitArgs splits a command line on whitespace and honours single/double quotes.
func splitArgs(line string) ([]string, error) {
	var (
		args    []string
		cur     strings.Builder
		inToken bool
		quote   rune
	)
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inToken = r, true
		case unicode.IsSpace(r):
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}
