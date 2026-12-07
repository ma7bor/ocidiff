// Command ocidiff runs the same OCI bundles through several container runtimes
// and reports where they disagree.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type runtimeFlag []Runtime

type Runtime struct{ Name, Path string }

func (r *runtimeFlag) String() string { return fmt.Sprint(*r) }
func (r *runtimeFlag) Set(v string) error {
	name, path, ok := strings.Cut(v, "=")
	if !ok {
		path, name = v, filepath.Base(v)
	}
	*r = append(*r, Runtime{name, path})
	return nil
}

// Outcome is what one runtime did with one case.
type Outcome struct {
	Started bool   `json:"started"`         // the probe ran
	Exit    int    `json:"exit"`            // the runtime's exit code
	Output  string `json:"output"`          // the probe's output, compared across runtimes
	Error   string `json:"error,omitempty"` // the runtime's last error line, shown only
}

func (o Outcome) key() string {
	if !o.Started {
		return "refused"
	}
	return fmt.Sprintf("exit %d\n%s", o.Exit, o.Output)
}

type Result struct {
	Case     string             `json:"case"`
	Doc      string             `json:"doc"`
	Agree    bool               `json:"agree"`
	Outcomes map[string]Outcome `json:"outcomes"`
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "probe":
			probe(os.Args[2:])
			return
		case "hook-log", "hook-rpfilter", "hook-fail":
			err := errors.New("failing on purpose")
			switch os.Args[1] {
			case "hook-log":
				err = logHook(os.Args[2])
			case "hook-rpfilter":
				err = rpFilterHook()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "ocidiff hook:", err)
				os.Exit(1)
			}
			return
		}
	}
	var rts runtimeFlag
	flag.Var(&rts, "runtime", "`name=path` of a runc-compatible runtime; repeat it (default: runc, crun and youki from PATH)")
	run := flag.String("run", "", "only cases whose name matches this `regexp`")
	list := flag.Bool("list", false, "list the cases and exit")
	all := flag.Bool("all", false, "also print cases where the runtimes agree")
	asJSON := flag.Bool("json", false, "print results as JSON")
	systemd := flag.Bool("systemd-cgroup", true, "pass --systemd-cgroup to the runtimes (rootless cgroups need systemd delegation)")
	keep := flag.Bool("keep", false, "keep the bundles")
	verbose := flag.Bool("v", false, "print each run on stderr")
	timeout := flag.Duration("timeout", 30*time.Second, "time limit for one run")
	flag.Parse()

	filter, err := regexp.Compile(*run)
	if err != nil {
		fatal(err)
	}
	var selected []Case
	for _, c := range cases() {
		if filter.MatchString(c.Name) {
			selected = append(selected, c)
		}
	}
	if *list {
		for _, c := range selected {
			fmt.Printf("%-45s %s\n", c.Name, c.Doc)
		}
		return
	}
	if len(rts) == 0 {
		for _, n := range []string{"runc", "crun", "youki"} {
			if p, err := exec.LookPath(n); err == nil {
				rts = append(rts, Runtime{n, p})
			}
		}
	}
	if len(rts) < 2 {
		fatal(errors.New("need at least two runtimes: pass -runtime name=path"))
	}

	self, err := os.Executable()
	if err != nil {
		fatal(err)
	}
	work, err := os.MkdirTemp("", "ocidiff-")
	if err != nil {
		fatal(err)
	}
	if !*keep {
		defer os.RemoveAll(work)
	}
	// The probe is hard-linked into each rootfs, so it must sit on the same filesystem.
	probeBin := filepath.Join(work, "probe")
	if err := copyFile(self, probeBin); err != nil {
		fatal(err)
	}
	r := runner{work: work, self: probeBin, probe: probeBin, systemd: *systemd, timeout: *timeout}

	var results []Result
	for i, c := range selected {
		res := Result{Case: c.Name, Doc: c.Doc, Outcomes: map[string]Outcome{}, Agree: true}
		for _, rt := range rts {
			if *verbose {
				fmt.Fprintf(os.Stderr, "[%d/%d] %s: %s\n", i+1, len(selected), rt.Name, c.Name)
			}
			o, err := r.run(i, c, rt)
			if err != nil {
				fatal(err)
			}
			res.Outcomes[rt.Name] = o
			if o.key() != res.Outcomes[rts[0].Name].key() {
				res.Agree = false
			}
		}
		results = append(results, res)
		if !*asJSON && (*all || !res.Agree) {
			printResult(os.Stdout, res, rts)
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(results)
		return
	}
	differ := 0
	for _, res := range results {
		if !res.Agree {
			differ++
		}
	}
	var names []string
	for _, rt := range rts {
		names = append(names, rt.Name)
	}
	fmt.Printf("%d cases on %s: %d disagree\n", len(results), strings.Join(names, ", "), differ)
	if *keep {
		fmt.Println("bundles kept in", work)
	}
}

type runner struct {
	work, self, probe string
	systemd           bool
	timeout           time.Duration
}

func (r runner) run(i int, c Case, rt Runtime) (Outcome, error) {
	bundle := filepath.Join(r.work, fmt.Sprintf("%03d-%s", i, rt.Name))
	for _, d := range []string{"rootfs", "hostdir"} {
		if err := os.MkdirAll(filepath.Join(bundle, d), 0o755); err != nil {
			return Outcome{}, err
		}
	}
	if err := os.WriteFile(filepath.Join(bundle, "hostdir", "hello"), []byte("hello\n"), 0o644); err != nil {
		return Outcome{}, err
	}
	if err := os.Link(r.probe, filepath.Join(bundle, "rootfs", "probe")); err != nil {
		return Outcome{}, err
	}
	env := Env{Self: r.self}
	if c.Holder {
		h, err := startHolder()
		if err != nil {
			return Outcome{}, err
		}
		defer h.stop()
		env.Holder = h.cmd.Process.Pid
	}
	spec := baseSpec(c.Probe)
	c.Edit(spec, env)
	b, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return Outcome{}, err
	}
	if err := os.WriteFile(filepath.Join(bundle, "config.json"), b, 0o644); err != nil {
		return Outcome{}, err
	}

	global := []string{"--root", filepath.Join(r.work, "state-"+rt.Name)}
	if r.systemd {
		global = append(global, "--systemd-cgroup")
	}
	id := fmt.Sprintf("ocidiff-%d-%03d-%s", os.Getpid(), i, rt.Name)
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, rt.Path, append(global, "run", "--bundle", bundle, id)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &stdout, &stderr
	// A process left behind can hold stdout open after the runtime exits.
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	_ = exec.Command(rt.Path, append(global, "delete", "--force", id)...).Run()

	o := Outcome{Error: lastError(stderr.String())}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		o.Exit = exit.ExitCode()
	case err != nil:
		return Outcome{}, fmt.Errorf("%s: %w", rt.Name, err)
	}
	if ctx.Err() != nil {
		o.Error = "timed out"
	}
	out, found := strings.CutPrefix(stdout.String(), probeMarker+"\n")
	o.Started = found
	if found {
		o.Output = out
	}
	return o, nil
}

var logMsg = regexp.MustCompile(`msg="((?:[^"\\]|\\.)*)"`)

// lastError is the runtime's last stderr line, without log decoration.
func lastError(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if m := logMsg.FindStringSubmatch(l); m != nil {
		l = m[1]
	}
	if len(l) > 200 {
		l = l[:200] + "…"
	}
	return l
}

func printResult(w io.Writer, res Result, rts []Runtime) {
	tag := "DIFF"
	if res.Agree {
		tag = "same"
	}
	fmt.Fprintf(w, "%s  %s\n      %s\n", tag, res.Case, res.Doc)
	done := map[string]bool{}
	for _, rt := range rts {
		k := res.Outcomes[rt.Name].key()
		if done[k] {
			continue
		}
		done[k] = true
		var group []string
		for _, other := range rts {
			if res.Outcomes[other.Name].key() == k {
				group = append(group, other.Name)
			}
		}
		o := res.Outcomes[rt.Name]
		if !o.Started {
			// Refusals compare equal whatever the message, so show each one.
			for _, name := range group {
				fmt.Fprintf(w, "  %-18s refused: %s\n", name, res.Outcomes[name].Error)
			}
			continue
		}
		fmt.Fprintf(w, "  %-18s exit %d\n", strings.Join(group, ", "), o.Exit)
		for l := range strings.SplitSeq(strings.TrimRight(o.Output, "\n"), "\n") {
			fmt.Fprintf(w, "  %-18s   %s\n", "", l)
		}
	}
	fmt.Fprintln(w)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o755)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ocidiff:", err)
	os.Exit(2)
}
