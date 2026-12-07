package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// logHook runs as an OCI hook: it appends its name and the state's status to
// hooks.log in the bundle's hostdir, which the container sees as /b.
func logHook(name string) error {
	var st specs.State
	if err := json.NewDecoder(os.Stdin).Decode(&st); err != nil {
		return fmt.Errorf("reading state: %w", err)
	}
	line := fmt.Sprintf("%s status=%s pid-set=%t\n", name, st.Status, st.Pid > 0)
	for _, p := range []string{filepath.Join(st.Bundle, "hostdir", "hooks.log"), "/b/hooks.log"} {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			continue
		}
		defer f.Close()
		_, err = f.WriteString(line)
		return err
	}
	return fmt.Errorf("no hooks.log to write")
}

// rpFilterHook runs as a createRuntime hook and writes 0 to
// net.ipv4.conf.lo.rp_filter in the container's network namespace.
func rpFilterHook() error {
	var st specs.State
	if err := json.NewDecoder(os.Stdin).Decode(&st); err != nil {
		return fmt.Errorf("reading state: %w", err)
	}
	out, err := exec.Command("nsenter", "-t", fmt.Sprint(st.Pid), "-U", "-n", "--preserve-credentials", "sh", "-c", "echo 0 > /proc/sys/net/ipv4/conf/lo/rp_filter").CombinedOutput()
	if err != nil {
		err = fmt.Errorf("nsenter -t %d: %v: %s", st.Pid, err, out)
		// Some runtimes drop a hook's stderr; leave the reason in the bundle.
		_ = os.WriteFile(filepath.Join(st.Bundle, "hook-error"), []byte(err.Error()), 0o644)
		return err
	}
	return nil
}

const addVLAN = "ip link add dummy0 type dummy && ip link add link dummy0 name dummy0.100 type vlan id 100"

// holder keeps a user and network namespace alive whose network namespace has
// the VLAN interface dummy0.100, a name with a dot, for a container to join.
type holder struct{ cmd *exec.Cmd }

func startHolder() (*holder, error) {
	cmd := exec.Command("unshare", "-Urn", "sh", "-c",
		addVLAN+" && echo ready && exec sleep 600")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	l, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(l) != "ready" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("could not create the namespace with dummy0.100 (needs unshare, ip and the dummy and 8021q modules)")
	}
	return &holder{cmd}, nil
}

func (h *holder) stop() {
	_ = h.cmd.Process.Signal(syscall.SIGKILL)
	_ = h.cmd.Wait()
}

// joinHolder makes the container join the holder's user and network
// namespaces instead of creating its own.
func joinHolder(s *specs.Spec, pid int) {
	for i, n := range s.Linux.Namespaces {
		switch n.Type {
		case specs.UserNamespace:
			s.Linux.Namespaces[i].Path = fmt.Sprintf("/proc/%d/ns/user", pid)
		case specs.NetworkNamespace:
			s.Linux.Namespaces[i].Path = fmt.Sprintf("/proc/%d/ns/net", pid)
		}
	}
	s.Linux.UIDMappings, s.Linux.GIDMappings = nil, nil
}
