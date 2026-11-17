//go:build linux

package acme

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func binaryPath(home string) string { return filepath.Join(home, "acme.sh") }

// acmeBinary 返回安装目录与 acme.sh 可执行文件路径；未安装时报错。
func (m AcmeManager) acmeBinary() (home string, binary string, err error) {
	home = m.Home
	if home == "" {
		home = DetectAcmeHome()
	}
	if home == "" {
		return "", "", errors.New("未安装 acme.sh")
	}
	binary = binaryPath(home)
	if _, statErr := os.Stat(binary); statErr != nil {
		return "", "", errors.New("未安装 acme.sh")
	}
	return home, binary, nil
}

func acmeEnvList(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(env))
	for _, key := range keys {
		result = append(result, key+"="+env[key])
	}
	return result
}

func tailOutput(output string, limit int) string {
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	result := strings.Join(lines, "\n")
	if len(result) > limit {
		result = "…" + result[len(result)-limit:]
	}
	return result
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	if !strings.ContainsAny(value, `"'$\\`+"`") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (m AcmeManager) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if m.Runner != nil {
		return m.Runner(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

func (m AcmeManager) runEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if len(env) == 0 {
		return m.run(ctx, name, args...)
	}
	script := "env " + strings.Join(envQuote(env), " ") + " " + shellQuote(name) + " " + commandArgsQuote(args)
	return m.runSh(ctx, nil, script)
}

func (m AcmeManager) runSh(ctx context.Context, env []string, script string) ([]byte, error) {
	if m.ShRunner != nil {
		return m.ShRunner(ctx, env, script)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

// runStdin 通过 stdin 传递内容执行命令（写入 crontab 使用）。
func (m AcmeManager) runStdin(ctx context.Context, stdin string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = os.Environ()
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	err := cmd.Run()
	return output.Bytes(), err
}

func envQuote(env []string) []string {
	result := make([]string, 0, len(env))
	for _, entry := range env {
		result = append(result, shellQuote(entry))
	}
	return result
}

func commandArgsQuote(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}
