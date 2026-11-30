//go:build darwin || linux
// +build darwin linux

package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh/terminal"
)

const progressInterval = 100 * time.Millisecond

// progressMeter renders a single-line transfer progress on a terminal.
// When out is not a terminal it stays silent, so redirected output and tests
// never contain carriage returns or escape sequences.
type progressMeter struct {
	mu    sync.Mutex
	out   io.Writer
	name  string
	total int64
	done  int64
	start time.Time
	last  time.Time
	live  bool
	drawn bool
	width int
}

func newProgressMeter(out io.Writer, name string, total int64) *progressMeter {
	m := &progressMeter{out: out, name: name, total: total, start: time.Now()}
	if f, ok := out.(*os.File); ok && terminal.IsTerminal(int(f.Fd())) {
		m.live = true
		m.width = 80
		if w, _, err := terminal.GetSize(int(f.Fd())); err == nil && w > 0 {
			m.width = w
		}
	}
	return m
}

func (m *progressMeter) add(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.done += int64(n)
	if !m.live {
		return
	}
	if now := time.Now(); now.Sub(m.last) >= progressInterval {
		m.last = now
		m.render()
	}
}

// finish draws the final state and moves to a new line.
func (m *progressMeter) finish() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.live {
		return
	}
	m.render()
	fmt.Fprintln(m.out)
}

// summary returns e.g. "in 3s (12.3 MiB/s)".
func (m *progressMeter) summary() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	elapsed := time.Since(m.start)
	return fmt.Sprintf("in %s (%s/s)", formatDuration(elapsed), humanBytes(rate(m.done, elapsed)))
}

// render must be called with m.mu held.
func (m *progressMeter) render() {
	elapsed := time.Since(m.start)
	speed := rate(m.done, elapsed)

	pct := 100.0
	if m.total > 0 {
		pct = float64(m.done) * 100 / float64(m.total)
		if pct > 100 {
			pct = 100
		}
	}
	eta := "--:--"
	if m.total > 0 && speed > 0 && m.done < m.total {
		eta = formatDuration(time.Duration(float64(m.total-m.done) / float64(speed) * float64(time.Second)))
	} else if m.done >= m.total {
		eta = "00:00"
	}

	stats := fmt.Sprintf("%5.1f%% %s/%s %s/s ETA %s",
		pct, humanBytes(m.done), humanBytes(m.total), humanBytes(speed), eta)

	// Keep the line shorter than the terminal so it never wraps.
	nameWidth := m.width - len(stats) - 2
	name := m.name
	switch {
	case nameWidth < 8:
		name = ""
	case len([]rune(name)) > nameWidth:
		r := []rune(name)
		name = string(r[:nameWidth-3]) + "..."
	}
	line := strings.TrimSpace(name + " " + stats)
	fmt.Fprintf(m.out, "\r%s\033[K", line)
	m.drawn = true
}

func rate(n int64, elapsed time.Duration) int64 {
	if elapsed <= 0 {
		return 0
	}
	return int64(float64(n) / elapsed.Seconds())
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTP"[exp])
}

func formatDuration(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	if s < 0 {
		s = 0
	}
	if h := s / 3600; h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, s%3600/60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// progressWriter counts bytes written to w (used for downloads, so the
// sftp file's WriteTo fast path stays in effect).
type progressWriter struct {
	w io.Writer
	m *progressMeter
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.m.add(n)
	return n, err
}

// progressReader counts bytes read from r (used for uploads, so the sftp
// file's ReadFrom fast path stays in effect).
type progressReader struct {
	r io.Reader
	m *progressMeter
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.m.add(n)
	return n, err
}
