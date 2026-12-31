package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

func unchanged(path string, info os.FileInfo) bool {
	current, err := os.Lstat(path)
	return err == nil && os.SameFile(info, current) && current.Mode() == info.Mode() &&
		current.Size() == info.Size() && current.ModTime().Equal(info.ModTime())
}

// No caller-supplied paths or usernames at the privilege boundary. Validate
// all managed entries before removing any. Leave the executable until last
// so an interrupted uninstall can be retried by the administrator.
func removeInstallation(policy, profile, helper string) error {
	var owned []string
	for _, file := range []string{policy, profile, helper} {
		for _, path := range []string{filepath.Dir(file), file} {
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				return err
			}
			if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&022 != 0 ||
				(path != file && !info.IsDir()) || (path == file && !info.Mode().IsRegular()) {
				return fmt.Errorf("unsafe private access entry: %s", path)
			}
			if path != file {
				continue
			}
			if file == policy {
				pattern := "^[A-Za-z0-9_.][A-Za-z0-9_.-]* ALL=\\(root\\) NOPASSWD:NOSETENV: " + regexp.QuoteMeta(helperPath) + " serve\n$"
				if info.Size() > 1024 {
					return errors.New("custom sudoers policy, please review manually")
				}
				body, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if !regexp.MustCompile(pattern).Match(body) {
					return errors.New("custom sudoers policy, please review manually")
				}
			}
			owned = append(owned, file)
		}
	}
	for _, path := range owned {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
