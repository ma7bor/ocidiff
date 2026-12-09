<h1 align="center">ocidiff</h1>

<p align="center">
  <b>Differential testing for OCI container runtimes.</b><br>
  Run the same bundles through runc, crun and youki, and see where they disagree.
</p>

<p align="center">
  <a href="https://github.com/ma7bor/ocidiff/actions/workflows/ci.yml"><img src="https://github.com/ma7bor/ocidiff/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache-2.0"></a>
  <img src="https://img.shields.io/badge/go-1.24%2B-00ADD8?logo=go" alt="Go 1.24+">
  <img src="https://img.shields.io/badge/runtimes-runc%20%7C%20crun%20%7C%20youki-informational" alt="Runtimes: runc, crun, youki">
  <img src="https://img.shields.io/badge/rootless-yes-success" alt="Rootless">
</p>

<p align="center">
  <img src="demo/ocidiff-demo.gif" alt="ocidiff runs three cases through runc, crun and youki: a sysctl only crun applies, a swap limit only youki accepts, and tmpfs options crun reads in the opposite order" width="900">
</p>

**18 of 110 cases differ** between runc 1.6, crun 1.31 and youki 0.8, and several are bugs
already reported upstream ([see below](#what-it-found)). One of them is the example here:

```console
$ ocidiff -run 'dummy0/100'
DIFF  sysctl/net.ipv4.conf.dummy0/100.rp_filter
      net.ipv4.conf.dummy0/100.rp_filter=2, in a network namespace that has the VLAN interface dummy0.100
  runc               refused: ... open sysctl net.ipv4.conf.dummy0/100.rp_filter file: open subpath in procfs failed ...
  youki              refused: ... open subpath in procfs failed: openat2([4]<"/">, "sys/net/ipv4/conf/dummy0/100/rp_filter" ...
  crun               exit 0
                       /proc/sys/net/ipv4/conf/dummy0.100/rp_filter = 2

1 cases on runc, crun, youki: 1 disagree
```

The [OCI runtime spec](https://github.com/opencontainers/runtime-spec) leaves room for
interpretation, and every runtime reads it a little differently. Kubernetes, Podman and
containerd let you swap runtimes, so those differences decide whether a pod that works under
runc still works, or stays as locked down, under crun, youki or Kata. ocidiff makes them
visible: each case is a small change to one base `config.json`, every runtime runs it, and a
probe inside the container prints what it actually got.

## Cases

110 cases in six groups, listed by `ocidiff -list`:

| Group | What changes | What the probe reads |
|---|---|---|
| `sysctl` | dotted and slashed names, an interface name with a dot, names that must be refused | `/proc/sys/...` |
| `mount` | tmpfs and bind options, recursive (`rro`, `rnoexec`) and conflicting options, odd destinations, masked and read-only paths | `/proc/self/mountinfo` |
| `devices` | the default `/dev`, `linux.devices` entries | type, mode and device numbers |
| `seccomp` | errno values, argument filters, kill and trace actions, architectures, flags | `Seccomp:` and the errno of a few harmless syscalls |
| `cgroup` | memory, swap, pids, cpu shares, quota and period, `unified` | `/sys/fs/cgroup/*` |
| `process`, `hooks` | capabilities, hostname, hook order and the state each hook is given | `/proc/self/status`, a log the hooks write |

Each run is compared on whether the container started, the exit code, and the probe's output.
Error messages are shown but not compared: two runtimes that both refuse a spec agree.

## What it found

Rootless, on Linux 6.6 (WSL2), runc 1.6.0, crun 1.31 and youki 0.8.0, 18 of the 110 cases
differ. The ones that look like bugs:

| Case | runc | crun | youki | Status |
|---|---|---|---|---|
| sysctl `net.ipv4.conf.dummy0/100.rp_filter` ([sysctl.d(5)](https://man7.org/linux/man-pages/man5/sysctl.d.5.html) swaps `.` and `/`) | fails | writes `dummy0.100` | fails | runc [#5489](https://github.com/opencontainers/runc/issues/5489), youki [#3979](https://github.com/youki-dev/youki/issues/3979) and [#3980](https://github.com/youki-dev/youki/pull/3980), Kata [#14646](https://github.com/kata-containers/kata-containers/issues/14646); crun fixed it in [#2265](https://github.com/containers/crun/pull/2265) |
| `pids.limit: 0`, which the spec says is a real limit | `pids.max` 0 | `max` | `max` | youki [#3644](https://github.com/youki-dev/youki/issues/3644); crun not reported |
| tmpfs with `nosymfollow` (a SHOULD option) | applied | EINVAL | EINVAL | not reported |
| tmpfs with `ro,rw` or `noexec,exec` | last wins | first wins | last wins | not reported |
| tmpfs with `rro` or `rnoexec` | ignored | applied | applied | not reported |
| `memory.swap` below `memory.limit` | refused | refused | accepted, swap left at `max` | not reported |
| `cpu.quota: -1` with `period: 50000` | `max 50000` | `max 50000` | `max 100000` | not reported |
| `defaultErrnoRet` with `SCMP_ACT_ALLOW` | refused | refused | accepted | youki [#3817](https://github.com/youki-dev/youki/issues/3817), fixed after 0.8.0 |
| hook state: `status` seen by startContainer hooks | `created` | `created` | `creating`, no `pid` | not reported |

The others are choices, not bugs:
- runc ignores an unknown capability, while crun and youki refuse it.
- youki creates `/dev/kcore` instead of `/dev/core`.
- crun reports `created` to createRuntime hooks and writes sysctls before running them; runc does both later.
- youki refuses the mount destination `/t/../u`.

One needs a closer look: under youki, a rootless createRuntime hook cannot open
`/proc/<pid>/ns/user`.

"Not reported" means no matching issue was found in that project's tracker on 2026-12-07.
Check against each project's main branch before you report one.

## Use

Linux with unprivileged user namespaces. The base spec maps only your own uid, so no
`newuidmap` is needed. The cgroup cases need a systemd user session with delegated controllers.
The sysctl cases with `dummy0.100` need `unshare`, `ip`, and the `dummy` and `8021q` modules.

```sh
go install github.com/ma7bor/ocidiff@latest
ocidiff                                    # runc, crun and youki from PATH; prints the cases that differ
ocidiff -runtime runc=/usr/bin/runc -runtime mine=./target/debug/youki
ocidiff -run '^seccomp/' -all              # one group, agreeing cases too
ocidiff -json > results.json
ocidiff -list
```

Any runtime with runc's command line (`--root`, `run --bundle`, `delete --force`) works.
`-systemd-cgroup=false` runs without systemd, and the cgroup cases then mostly fail.

The probe is ocidiff itself, built static: each bundle's rootfs holds only `/probe`, so no
image is downloaded.

The GIF at the top is recorded by `demo/record.sh` (rootless; needs asciinema and agg).

## Limits

- Rootless only. Running as root would cover device nodes, real cgroupfs and more of the mount
  code, and is the next step.
- Kata is not covered yet. It has no runc-style command line, so it needs a containerd
  (`ctr run --runtime io.containerd.kata.v2`) driver and a VM.
- A difference is a lead, not a verdict: read the spec, and check the runtime's main branch,
  before reporting it.

## License

Apache-2.0
