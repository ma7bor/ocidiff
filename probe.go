package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// probeMarker is the probe's first line, so a run that printed it got as far as
// the container process.
const probeMarker = "ocidiff-probe"

var probeSyscalls = map[string]uintptr{
	"personality": syscall.SYS_PERSONALITY,
	"getpgrp":     syscall.SYS_GETPGRP,
	"getppid":     syscall.SYS_GETPPID,
	"umask":       syscall.SYS_UMASK,
}

// probe runs inside the container. Each op prints one line or more:
//
//	read:PATH          the file's content
//	mount:PATH         fs type and sorted mount options of the mount at PATH
//	ls:DIR             entries with type, mode and device numbers
//	stat:PATH          the same for one path
//	syscall:NAME[:ARG] "ok" or the errno the call returned
//	status             NoNewPrivs, Seccomp and capability sets
//	hostname           the UTS hostname
func probe(ops []string) {
	fmt.Println(probeMarker)
	for _, op := range ops {
		kind, arg, _ := strings.Cut(op, ":")
		switch kind {
		case "read":
			b, err := os.ReadFile(arg)
			fmt.Printf("%s = %s\n", arg, result(strings.TrimSpace(string(b)), err))
		case "mount":
			fmt.Printf("mount %s = %s\n", arg, mountAt(arg))
		case "ls":
			ls(arg)
		case "stat":
			fmt.Println(statLine(arg))
		case "syscall":
			name, a, _ := strings.Cut(arg, ":")
			v, _ := strconv.ParseUint(a, 0, 64)
			_, _, errno := syscall.RawSyscall(probeSyscalls[name], uintptr(v), 0, 0)
			out := "ok"
			if errno != 0 {
				out = errnoName(errno)
			}
			fmt.Printf("syscall %s = %s\n", arg, out)
		case "status":
			b, _ := os.ReadFile("/proc/self/status")
			for l := range strings.SplitSeq(string(b), "\n") {
				if strings.HasPrefix(l, "Cap") || strings.HasPrefix(l, "NoNewPrivs") || strings.HasPrefix(l, "Seccomp:") {
					fmt.Println(strings.Join(strings.Fields(l), " "))
				}
			}
		case "hostname":
			h, err := os.Hostname()
			fmt.Printf("hostname = %s\n", result(h, err))
		default:
			fmt.Printf("unknown op %q\n", op)
		}
	}
}

func result(v string, err error) string {
	if err == nil {
		return v
	}
	if e, ok := err.(*os.PathError); ok {
		if n, ok := e.Err.(syscall.Errno); ok {
			return errnoName(n)
		}
	}
	return "error " + err.Error()
}

func errnoName(e syscall.Errno) string {
	names := map[syscall.Errno]string{
		syscall.EPERM: "EPERM", syscall.ENOENT: "ENOENT", syscall.EACCES: "EACCES",
		syscall.EROFS: "EROFS", syscall.ENOSYS: "ENOSYS", syscall.EINVAL: "EINVAL",
		syscall.EIO: "EIO", syscall.ENOTDIR: "ENOTDIR", syscall.EBADF: "EBADF",
	}
	if n, ok := names[e]; ok {
		return n
	}
	return fmt.Sprintf("errno %d", int(e))
}

// mountAt reads the last mountinfo entry for path: the one a lookup sees.
func mountAt(path string) string {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return result("", err)
	}
	found := "not a mount point"
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 10 || f[4] != path {
			continue
		}
		sep := 6
		for f[sep] != "-" {
			sep++
		}
		opts := strings.Split(f[5], ",")
		for _, o := range strings.Split(f[sep+3], ",") {
			// Superblock options that vary by host, not by runtime.
			if o != "rw" && o != "ro" && !strings.HasPrefix(o, "inode64") && !strings.HasPrefix(o, "uid=") && !strings.HasPrefix(o, "gid=") {
				opts = append(opts, "sb:"+o)
			}
		}
		sort.Strings(opts)
		found = f[sep+1] + " " + strings.Join(opts, ",")
	}
	return found
}

func ls(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Printf("ls %s = %s\n", dir, result("", err))
		return
	}
	for _, e := range entries {
		fmt.Println(statLine(dir + "/" + e.Name()))
	}
}

// statLine is a path's type and mode, with device numbers or link target.
func statLine(p string) string {
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return p + " " + result("", err)
	}
	line := fmt.Sprintf("%s %s %04o", p, fileType(st.Mode), st.Mode&07777)
	if t := st.Mode & syscall.S_IFMT; t == syscall.S_IFCHR || t == syscall.S_IFBLK {
		line += fmt.Sprintf(" %d:%d", (st.Rdev>>8)&0xfff, (st.Rdev&0xff)|((st.Rdev>>12)&0xfff00))
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFLNK {
		t, _ := os.Readlink(p)
		line += " -> " + t
	}
	return line
}

func fileType(m uint32) string {
	switch m & syscall.S_IFMT {
	case syscall.S_IFDIR:
		return "dir"
	case syscall.S_IFCHR:
		return "char"
	case syscall.S_IFBLK:
		return "block"
	case syscall.S_IFLNK:
		return "link"
	case syscall.S_IFREG:
		return "file"
	}
	return "other"
}
