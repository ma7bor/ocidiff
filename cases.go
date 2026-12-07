package main

import (
	"fmt"
	"os"
	"strings"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

// A Case is one change to the base spec and the probe ops that observe its effect.
type Case struct {
	Name  string
	Doc   string
	Probe []string
	Edit  func(s *specs.Spec, env Env)
	// Holder: the container joins a user and network namespace that has the
	// interface dummy0.100.
	Holder bool
}

// Env is what a case's Edit may need from the runner.
type Env struct {
	Self   string // the ocidiff binary, for hooks
	Holder int    // pid of the namespace holder, if Case.Holder
}

func cases() []Case {
	var cs []Case
	cs = append(cs, sysctlCases()...)
	cs = append(cs, mountCases()...)
	cs = append(cs, deviceCases()...)
	cs = append(cs, seccompCases()...)
	cs = append(cs, cgroupCases()...)
	cs = append(cs, processCases()...)
	cs = append(cs, hookCases()...)
	return cs
}

func sysctl(name, value string) func(*specs.Spec, Env) {
	return func(s *specs.Spec, _ Env) { s.Linux.Sysctl = map[string]string{name: value} }
}

func sysctlCases() []Case {
	cs := []Case{{
		Name:  "sysctl/baseline",
		Doc:   "no sysctl: the values the namespaces start with",
		Probe: []string{"read:/proc/sys/net/ipv4/ip_forward", "read:/proc/sys/net/ipv4/conf/lo/rp_filter", "read:/proc/sys/kernel/shmmni"},
		Edit:  func(*specs.Spec, Env) {},
	}}
	// sysctl.d(5): the first separator decides; with a leading dot, '.' and '/' swap.
	for _, t := range []struct{ name, path, value string }{
		{"net.ipv4.ip_forward", "net/ipv4/ip_forward", "1"},
		{"net/ipv4/ip_forward", "net/ipv4/ip_forward", "1"},
		{"net.ipv4.conf.lo.rp_filter", "net/ipv4/conf/lo/rp_filter", "2"},
		{"net/ipv4/conf/lo/rp_filter", "net/ipv4/conf/lo/rp_filter", "2"},
		{"kernel.shmmni", "kernel/shmmni", "1000"},
		{"kernel/shmmni", "kernel/shmmni", "1000"},
		{"fs.mqueue.msg_max", "fs/mqueue/msg_max", "20"},
	} {
		cs = append(cs, Case{
			Name:  "sysctl/" + t.name,
			Doc:   fmt.Sprintf("%s=%s should write /proc/sys/%s", t.name, t.value, t.path),
			Probe: []string{"read:/proc/sys/" + t.path},
			Edit:  sysctl(t.name, t.value),
		})
	}
	// An interface name with a dot: only the swapped form reaches the right file.
	for _, name := range []string{"net.ipv4.conf.dummy0/100.rp_filter", "net/ipv4/conf/dummy0.100/rp_filter"} {
		cs = append(cs, Case{
			Name:   "sysctl/" + name,
			Doc:    name + "=2, in a network namespace that has the VLAN interface dummy0.100",
			Probe:  []string{"read:/proc/sys/net/ipv4/conf/dummy0.100/rp_filter"},
			Holder: true,
			Edit: func(s *specs.Spec, env Env) {
				s.Linux.Sysctl = map[string]string{name: "2"}
				joinHolder(s, env.Holder)
			},
		})
	}
	// Names a runtime should refuse: not namespaced, or not a clean path.
	for _, name := range []string{
		"vm.swappiness", "kernel.sysrq", "net/../kernel/sysrq", "net.ipv4..ip_forward",
		"/net/ipv4/ip_forward", "net.ipv4.ip_forward.", "net.no_such_sysctl", "kernel.hostname",
	} {
		cs = append(cs, Case{
			Name:  "sysctl/reject " + name,
			Doc:   name + "=1 should be refused",
			Probe: []string{"read:/proc/sys/kernel/sysrq", "read:/proc/sys/vm/swappiness"},
			Edit:  sysctl(name, "1"),
		})
	}
	return cs
}

func withMount(m specs.Mount) func(*specs.Spec, Env) {
	return func(s *specs.Spec, _ Env) { s.Mounts = append(s.Mounts, m) }
}

func mountCases() []Case {
	var cs []Case
	for _, opts := range [][]string{
		nil, {"size=1m"}, {"size=1m", "mode=700"}, {"ro"}, {"nosuid", "nodev", "noexec"},
		{"noatime"}, {"strictatime"}, {"nodiratime"}, {"relatime"}, {"lazytime"}, {"nosymfollow"},
		{"rro"}, {"rnoexec"}, {"tmpcopyup"}, {"bogus_option"}, {"ro", "rw"}, {"rw", "ro"},
		{"noexec", "exec"}, {"suid"}, {"mode=1777"}, {"nr_inodes=100"},
	} {
		cs = append(cs, Case{
			Name:  "mount/tmpfs " + strings.Join(opts, ","),
			Doc:   fmt.Sprintf("tmpfs on /t with options %q", opts),
			Probe: []string{"mount:/t"},
			Edit:  withMount(specs.Mount{Destination: "/t", Type: "tmpfs", Source: "tmpfs", Options: opts}),
		})
	}
	for _, opts := range [][]string{
		{"bind"}, {"rbind"}, {"bind", "ro"}, {"rbind", "ro"}, {"rbind", "rro"},
		{"bind", "nosuid", "nodev"}, {"rbind", "noexec"}, {"bind", "rprivate"}, {"bind", "rshared"}, {"bind", "slave"},
	} {
		cs = append(cs, Case{
			Name:  "mount/bind " + strings.Join(opts, ","),
			Doc:   fmt.Sprintf("bind mount of a host directory on /b with options %q", opts),
			Probe: []string{"mount:/b", "read:/b/hello"},
			Edit:  withMount(specs.Mount{Destination: "/b", Type: "none", Source: "hostdir", Options: opts}),
		})
	}
	for _, dst := range []string{"t", "/t/../u", "/t/", "//t", "/proc/x", "/dev/t"} {
		cs = append(cs, Case{
			Name:  "mount/destination " + dst,
			Doc:   fmt.Sprintf("tmpfs with destination %q", dst),
			Probe: []string{"mount:/t", "mount:/u", "mount:/proc/x", "mount:/dev/t"},
			Edit:  withMount(specs.Mount{Destination: dst, Type: "tmpfs", Source: "tmpfs"}),
		})
	}
	cs = append(cs, Case{
		Name:  "mount/bind without type",
		Doc:   "bind mount with no type field",
		Probe: []string{"mount:/b"},
		Edit:  withMount(specs.Mount{Destination: "/b", Source: "hostdir", Options: []string{"bind"}}),
	}, Case{
		Name:  "mount/masked and readonly paths",
		Doc:   "maskedPaths on a directory and a file, readonlyPaths on a missing path",
		Probe: []string{"ls:/proc/acpi", "read:/proc/kcore", "mount:/proc/acpi", "mount:/proc/sys"},
		Edit: func(s *specs.Spec, _ Env) {
			s.Linux.MaskedPaths = append(s.Linux.MaskedPaths, "/proc/acpi")
			s.Linux.ReadonlyPaths = append(s.Linux.ReadonlyPaths, "/proc/no-such-path")
		},
	})
	return cs
}

func deviceCases() []Case {
	mode := func(v os.FileMode) *os.FileMode { return &v }
	var cs []Case
	cs = append(cs, Case{
		Name:  "devices/default",
		Doc:   "the /dev every runtime creates without linux.devices",
		Probe: []string{"ls:/dev"},
		Edit:  func(*specs.Spec, Env) {},
	})
	for _, d := range []specs.LinuxDevice{
		{Path: "/dev/fuse", Type: "c", Major: 10, Minor: 229},
		{Path: "/dev/fuse", Type: "c", Major: 10, Minor: 229, FileMode: mode(0o600)},
		{Path: "/dev/net/tun", Type: "c", Major: 10, Minor: 200},
		{Path: "/dev/null", Type: "c", Major: 1, Minor: 3},
		{Path: "/dev/mynull", Type: "c", Major: 1, Minor: 3},
		{Path: "/dev/zero", Type: "u", Major: 1, Minor: 5},
		{Path: "/dev/nosuchdev", Type: "c", Major: 250, Minor: 250},
	} {
		dev := d
		name := fmt.Sprintf("devices/%s %s %d:%d", d.Path, d.Type, d.Major, d.Minor)
		if d.FileMode != nil {
			name += fmt.Sprintf(" mode %o", *d.FileMode)
		}
		cs = append(cs, Case{
			Name:  name,
			Doc:   "linux.devices entry (rootless runtimes bind-mount the host node)",
			Probe: []string{"stat:" + d.Path},
			Edit:  func(s *specs.Spec, _ Env) { s.Linux.Devices = append(s.Linux.Devices, dev) },
		})
	}
	return cs
}

func seccompProfile(def specs.LinuxSeccompAction, rules ...specs.LinuxSyscall) *specs.LinuxSeccomp {
	return &specs.LinuxSeccomp{DefaultAction: def, Architectures: []specs.Arch{specs.ArchX86_64}, Syscalls: rules}
}

func seccompCases() []Case {
	errno := func(n uint) *uint { return &n }
	probe := []string{"status", "syscall:personality:0xffffffff", "syscall:personality:0x0", "syscall:getpgrp", "syscall:umask:0o22"}
	type sc = specs.LinuxSyscall
	var cs []Case
	add := func(name, doc string, sec *specs.LinuxSeccomp) {
		cs = append(cs, Case{Name: "seccomp/" + name, Doc: doc, Probe: probe,
			Edit: func(s *specs.Spec, _ Env) { s.Linux.Seccomp = sec }})
	}
	add("none", "no seccomp profile", nil)
	add("errno default", "personality gets SCMP_ACT_ERRNO with no errnoRet",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno}))
	add("errnoRet 38", "personality gets SCMP_ACT_ERRNO with errnoRet 38 (ENOSYS)",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno, ErrnoRet: errno(38)}))
	add("errnoRet 0", "personality gets SCMP_ACT_ERRNO with errnoRet 0",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno, ErrnoRet: errno(0)}))
	add("arg equal", "personality(0xffffffff) only is denied",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno,
			Args: []specs.LinuxSeccompArg{{Index: 0, Value: 0xffffffff, Op: specs.OpEqualTo}}}))
	add("arg masked", "personality(arg & 0xff == 0xff) is denied",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno,
			Args: []specs.LinuxSeccompArg{{Index: 0, Value: 0xff, ValueTwo: 0xff, Op: specs.OpMaskedEqual}}}))
	add("two args same index", "two conditions on arg 0 in one rule (libseccomp ANDs them)",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActErrno,
			Args: []specs.LinuxSeccompArg{{Index: 0, Value: 0x0, Op: specs.OpEqualTo}, {Index: 0, Value: 0xffffffff, Op: specs.OpEqualTo}}}))
	add("unknown syscall name", "a rule naming a syscall that does not exist, plus personality",
		seccompProfile(specs.ActAllow, sc{Names: []string{"no_such_syscall", "personality"}, Action: specs.ActErrno}))
	add("kill process", "getpgrp gets SCMP_ACT_KILL_PROCESS",
		seccompProfile(specs.ActAllow, sc{Names: []string{"getpgrp"}, Action: specs.ActKillProcess}))
	add("kill thread", "getpgrp gets SCMP_ACT_KILL_THREAD",
		seccompProfile(specs.ActAllow, sc{Names: []string{"getpgrp"}, Action: specs.ActKillThread}))
	add("trace without tracer", "personality gets SCMP_ACT_TRACE with no tracer attached",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActTrace}))
	add("log", "personality gets SCMP_ACT_LOG",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActLog}))
	add("other arch only", "the profile lists only SCMP_ARCH_X86, so x86_64 calls should not match",
		&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Architectures: []specs.Arch{specs.ArchX86},
			Syscalls: []sc{{Names: []string{"personality"}, Action: specs.ActErrno}}})
	add("no architectures", "no architectures field: the native arch only",
		&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Syscalls: []sc{{Names: []string{"personality"}, Action: specs.ActErrno}}})
	add("defaultErrnoRet with allow", "defaultErrnoRet 1 next to defaultAction SCMP_ACT_ALLOW (the spec ties it to an errno default)",
		&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, DefaultErrnoRet: errno(1), Architectures: []specs.Arch{specs.ArchX86_64},
			Syscalls: []sc{{Names: []string{"personality"}, Action: specs.ActErrno}}})
	add("flag log", "flags SECCOMP_FILTER_FLAG_LOG",
		&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Flags: []specs.LinuxSeccompFlag{specs.LinuxSeccompFlagLog},
			Syscalls: []sc{{Names: []string{"personality"}, Action: specs.ActErrno}}})
	add("flag unknown", "an unknown flag",
		&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Flags: []specs.LinuxSeccompFlag{"SECCOMP_FILTER_FLAG_NO_SUCH"},
			Syscalls: []sc{{Names: []string{"personality"}, Action: specs.ActErrno}}})
	add("same action as default", "a rule whose action equals defaultAction",
		seccompProfile(specs.ActAllow, sc{Names: []string{"personality"}, Action: specs.ActAllow}))
	return cs
}

func cgroupCases() []Case {
	i64 := func(v int64) *int64 { return &v }
	u64 := func(v uint64) *uint64 { return &v }
	// Read only the controllers a case sets: pids.max without a limit is the
	// host's systemd TasksMax for some runtimes and "max" for others.
	files := func(r *specs.LinuxResources) []string {
		var f []string
		if r == nil || r.Memory != nil || r.Unified != nil {
			f = append(f, "memory.max", "memory.swap.max", "memory.low", "memory.high")
		}
		if r != nil && (r.Pids != nil || r.Unified["pids.max"] != "") {
			f = append(f, "pids.max")
		}
		if r == nil || r.CPU != nil {
			f = append(f, "cpu.weight", "cpu.max")
		}
		for i := range f {
			f[i] = "read:/sys/fs/cgroup/" + f[i]
		}
		return f
	}
	var cs []Case
	add := func(name, doc string, r *specs.LinuxResources) {
		cs = append(cs, Case{Name: "cgroup/" + name, Doc: doc, Probe: files(r),
			Edit: func(s *specs.Spec, _ Env) { s.Linux.Resources = r }})
	}
	add("none", "no resources", nil)
	add("memory limit", "memory.limit 64 MiB", &specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(64 << 20)}})
	add("memory limit -1", "memory.limit -1 (unlimited)", &specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(-1)}})
	add("memory swap = limit", "memory.limit = memory.swap = 64 MiB: no swap",
		&specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(64 << 20), Swap: i64(64 << 20)}})
	add("memory swap -1", "memory.limit 64 MiB, swap -1", &specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(64 << 20), Swap: i64(-1)}})
	add("memory swap < limit", "memory.swap below memory.limit (invalid)",
		&specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(64 << 20), Swap: i64(32 << 20)}})
	add("memory reservation", "memory.reservation 32 MiB", &specs.LinuxResources{Memory: &specs.LinuxMemory{Reservation: i64(32 << 20)}})
	add("pids limit", "pids.limit 100", &specs.LinuxResources{Pids: &specs.LinuxPids{Limit: i64(100)}})
	add("pids limit 0", "pids.limit 0", &specs.LinuxResources{Pids: &specs.LinuxPids{Limit: i64(0)}})
	add("pids limit -1", "pids.limit -1", &specs.LinuxResources{Pids: &specs.LinuxPids{Limit: i64(-1)}})
	for _, shares := range []uint64{2, 512, 1024, 4096, 262144} {
		add(fmt.Sprintf("cpu shares %d", shares), fmt.Sprintf("cpu.shares %d, converted to cpu.weight", shares),
			&specs.LinuxResources{CPU: &specs.LinuxCPU{Shares: u64(shares)}})
	}
	add("cpu quota", "cpu.quota 50000, period 100000", &specs.LinuxResources{CPU: &specs.LinuxCPU{Quota: i64(50000), Period: u64(100000)}})
	add("cpu quota only", "cpu.quota 50000 without period", &specs.LinuxResources{CPU: &specs.LinuxCPU{Quota: i64(50000)}})
	add("cpu quota -1", "cpu.quota -1 with period 50000", &specs.LinuxResources{CPU: &specs.LinuxCPU{Quota: i64(-1), Period: u64(50000)}})
	add("unified", "unified memory.high and pids.max", &specs.LinuxResources{Unified: map[string]string{"memory.high": "33554432", "pids.max": "50"}})
	add("unified and memory", "unified memory.max conflicting with memory.limit",
		&specs.LinuxResources{Memory: &specs.LinuxMemory{Limit: i64(64 << 20)}, Unified: map[string]string{"memory.max": "33554432"}})
	return cs
}

func processCases() []Case {
	return []Case{{
		Name:  "process/capabilities",
		Doc:   "the default capability sets",
		Probe: []string{"status"},
		Edit:  func(*specs.Spec, Env) {},
	}, {
		Name:  "process/ambient without inheritable",
		Doc:   "CAP_NET_BIND_SERVICE in ambient but not inheritable",
		Probe: []string{"status"},
		Edit: func(s *specs.Spec, _ Env) {
			s.Process.Capabilities.Ambient = []string{"CAP_NET_BIND_SERVICE"}
		},
	}, {
		Name:  "process/unknown capability",
		Doc:   "a capability name the kernel does not know",
		Probe: []string{"status"},
		Edit: func(s *specs.Spec, _ Env) {
			s.Process.Capabilities.Bounding = append(s.Process.Capabilities.Bounding, "CAP_NO_SUCH")
		},
	}, {
		Name:  "process/hostname without uts",
		Doc:   "hostname set with no UTS namespace",
		Probe: []string{"hostname"},
		Edit: func(s *specs.Spec, _ Env) {
			var ns []specs.LinuxNamespace
			for _, n := range s.Linux.Namespaces {
				if n.Type != specs.UTSNamespace {
					ns = append(ns, n)
				}
			}
			s.Linux.Namespaces = ns
		},
	}}
}

func hookCases() []Case {
	hook := func(path, name string) specs.Hook {
		return specs.Hook{Path: path, Args: []string{"ocidiff", "hook-log", name}}
	}
	bind := specs.Mount{Destination: "/b", Type: "none", Source: "hostdir", Options: []string{"rbind"}}
	return []Case{{
		Name:  "hooks/order",
		Doc:   "createRuntime, createContainer, startContainer and prestart hooks log to /b/hooks.log; the probe reads it",
		Probe: []string{"read:/b/hooks.log"},
		Edit: func(s *specs.Spec, env Env) {
			s.Mounts = append(s.Mounts, bind)
			s.Hooks = &specs.Hooks{
				Prestart:        []specs.Hook{hook(env.Self, "prestart")},
				CreateRuntime:   []specs.Hook{hook(env.Self, "createRuntime")},
				CreateContainer: []specs.Hook{hook(env.Self, "createContainer")},
				StartContainer:  []specs.Hook{hook("/probe", "startContainer")},
			}
		},
	}, {
		Name:  "hooks/createRuntime and sysctl order",
		Doc:   "sysctl net.ipv4.conf.lo.rp_filter=1 and a createRuntime hook that writes 0 to it (it starts at 2): the value left shows which ran last",
		Probe: []string{"read:/proc/sys/net/ipv4/conf/lo/rp_filter"},
		Edit: func(s *specs.Spec, env Env) {
			s.Linux.Sysctl = map[string]string{"net.ipv4.conf.lo.rp_filter": "1"}
			s.Hooks = &specs.Hooks{CreateRuntime: []specs.Hook{{Path: env.Self, Args: []string{"ocidiff", "hook-rpfilter"}, Env: []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}}}}
		},
	}, {
		Name:  "hooks/failing createRuntime",
		Doc:   "a createRuntime hook that exits 1 must stop the container",
		Probe: []string{"hostname"},
		Edit: func(s *specs.Spec, env Env) {
			s.Hooks = &specs.Hooks{CreateRuntime: []specs.Hook{{Path: env.Self, Args: []string{"ocidiff", "hook-fail"}}}}
		},
	}}
}
