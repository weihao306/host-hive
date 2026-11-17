package terminal

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// Local terminals inherit the server's privilege boundary. A non-root server
// can only open its own account; it never invokes sudo or an SSH daemon.
func localTerminalUsers() []terminalUser {
	users := make([]terminalUser, 0)
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return users
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) != 7 || !terminalUsernamePattern.MatchString(fields[0]) {
			continue
		}
		uid, err := strconv.Atoi(fields[2])
		if err != nil || (os.Geteuid() != 0 && uid != os.Geteuid()) || (os.Geteuid() == 0 && uid != 0 && uid < 1000) {
			continue
		}
		if fields[6] == "" || strings.HasSuffix(fields[6], "/nologin") || strings.HasSuffix(fields[6], "/false") {
			continue
		}
		users = append(users, terminalUser{ID: fields[0], Name: fields[0]})
	}
	return users
}

type localTerminal struct {
	file    *os.File
	command *exec.Cmd
}

func startLocalTerminal(username string, columns, rows uint16) (*localTerminal, error) {
	allowed := false
	for _, candidate := range localTerminalUsers() {
		if candidate.ID == username {
			allowed = true
		}
	}
	if !allowed {
		return nil, errors.New("local terminal user unavailable")
	}
	account, err := user.Lookup(username)
	if err != nil {
		return nil, err
	}
	command := exec.Command("/bin/sh", "-l")
	command.Dir = account.HomeDir
	command.Env = []string{"HOME=" + account.HomeDir, "USER=" + account.Username, "LOGNAME=" + account.Username, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color"}
	if os.Geteuid() == 0 {
		uid, err := strconv.ParseUint(account.Uid, 10, 32)
		if err != nil {
			return nil, err
		}
		gid, err := strconv.ParseUint(account.Gid, 10, 32)
		if err != nil {
			return nil, err
		}
		groups, err := account.GroupIds()
		if err != nil {
			return nil, err
		}
		extra := make([]uint32, 0, len(groups))
		for _, group := range groups {
			value, err := strconv.ParseUint(group, 10, 32)
			if err != nil {
				return nil, err
			}
			extra = append(extra, uint32(value))
		}
		command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: extra}}
	}
	file, err := pty.StartWithSize(command, &pty.Winsize{Cols: columns, Rows: rows})
	if err != nil {
		return nil, err
	}
	return &localTerminal{file: file, command: command}, nil
}

func (t *localTerminal) stop() {
	_ = syscall.Kill(-t.command.Process.Pid, syscall.SIGKILL)
	_ = t.file.Close()
}

func (t *localTerminal) send(m terminalMessage) error {
	if m.Type == "resize" {
		if m.Columns == 0 || m.Rows == 0 {
			return nil
		}
		return pty.Setsize(t.file, &pty.Winsize{Cols: m.Columns, Rows: m.Rows})
	}
	_, err := t.file.Write([]byte(m.Data))
	return err
}

func (s *Handler) readLocalTerminal(t *liveTerminal) {
	defer func() {
		s.endTerminal(t, "pty_exit")
		_ = t.local.command.Wait()
	}()
	buf := make([]byte, 8*1024)
	for {
		n, err := t.local.file.Read(buf)
		if n > 0 {
			s.terminal.Lock()
			if t.reason != "" {
				s.terminal.Unlock()
				return
			}
			now := time.Now()
			if now.Sub(t.window) >= time.Second {
				t.window, t.output = now, 0
			}
			t.output += n
			t.metadata.OutputBytes += uint64(n)
			exceeded := t.output > terminalOutputLimit
			s.terminal.Unlock()
			if exceeded {
				s.endTerminal(t, "output_limit")
				return
			}
			if writeTerminal(t.browser, terminalMessage{Type: "output", SessionID: t.metadata.ID, Data: base64.StdEncoding.EncodeToString(buf[:n])}) != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
