// Package hostupdates reports the pending operating system updates of the
// server, whether it needs a reboot, and whether security updates install
// themselves. It only reads, and works as the unprivileged agent user; turning
// automatic updates on or off (see [Service.SetAutomatic]) needs root.
//
// Debian and Ubuntu are supported. apt resolves what would be upgraded and
// unattended-upgrades installs security updates: nothing here reimplements
// them.
package hostupdates

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-southeners/ki/internal/rpc"
)

// MethodStatus is the RPC method returning [Status].
const MethodStatus = "host.updates"

const (
	// maxPackages caps the packages listed in one answer; the counts always
	// cover all of them.
	maxPackages = 200
	// aptTimeout stays below the 30 s a control plane usually waits.
	aptTimeout = 25 * time.Second
	// maxCacheAge bounds how long apt's answer is reused when nothing changed
	// on disk: phased updates become eligible with time alone.
	maxCacheAge = 6 * time.Hour
)

// Files read, below the root directory.
const (
	osReleaseFile  = "etc/os-release"
	kernelFile     = "proc/sys/kernel/osrelease"
	systemdDir     = "run/systemd/system"
	aptGet         = "usr/bin/apt-get"
	dpkgStatus     = "var/lib/dpkg/status"
	aptLists       = "var/lib/apt/lists"
	aptUpdateStamp = "var/lib/apt/periodic/update-success-stamp"
	rebootFlag     = "run/reboot-required"
	rebootPackages = "run/reboot-required.pkgs"
)

// rebootReporters are the hooks that create the reboot flag. Without any of
// them a missing flag says nothing.
var rebootReporters = []string{
	"usr/share/update-notifier/notify-reboot-required",
	"etc/kernel/postinst.d/unattended-upgrades",
}

// Status is the host.updates payload.
type Status struct {
	// Supported is false when the agent cannot tell, for the given Reason;
	// Reboot and Packages are then nil.
	Supported bool      `json:"supported"`
	Reason    string    `json:"reason,omitempty"`
	OS        OS        `json:"os"`
	Reboot    *Reboot   `json:"reboot"`
	Packages  *Packages `json:"packages"`
	// PackagesError says why Packages is nil on a supported system.
	PackagesError string `json:"packages_error,omitempty"`
	// Automatic reports whether security updates install themselves.
	Automatic bool `json:"automatic_security_updates"`
}

// OS identifies the operating system.
type OS struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Kernel  string `json:"kernel"`
}

// Reboot tells whether installed updates wait for a reboot.
type Reboot struct {
	// Required is nil when nothing on the system reports it.
	Required *bool    `json:"required"`
	Packages []string `json:"packages"`
	// FlaggedAt is when a package last asked for the reboot, not the first time.
	FlaggedAt *time.Time `json:"flagged_at"`
}

// Packages summarises the pending package upgrades.
type Packages struct {
	Total    int `json:"total"`
	Security int `json:"security"`
	// Items lists up to maxPackages upgrades, security ones first.
	Items     []Package `json:"items"`
	Truncated bool      `json:"truncated"`
	// RefreshedAt is when the package lists were last downloaded, nil if never.
	RefreshedAt *time.Time `json:"refreshed_at"`
}

// Package is one pending upgrade.
type Package struct {
	Name      string `json:"name"`
	Current   string `json:"current"`
	Candidate string `json:"candidate"`
	Security  bool   `json:"security"`
}

// Runner executes a command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Service answers host.updates.
type Service struct {
	root string
	run  Runner
	now  func() time.Time

	// mu also serialises apt, so concurrent callers share one run.
	mu       sync.Mutex
	cacheKey string
	cachedAt time.Time
	cached   *Packages
}

// New returns a Service reading the real system.
func New() *Service { return NewWith("/", execRunner) }

// NewWith returns a Service reading files below root and running commands
// with run.
func NewWith(root string, run Runner) *Service {
	return &Service{root: root, run: run, now: time.Now}
}

// Register installs host.updates on r.
func (s *Service) Register(r *rpc.Router) {
	r.Handle(MethodStatus, func(ctx context.Context, _ *rpc.Peer, _ json.RawMessage) (any, error) {
		return s.Status(ctx), nil
	})
}

// Status reports the host's updates. The reboot flag is read every time; apt
// only runs again when the installed packages or the package lists changed.
func (s *Service) Status(ctx context.Context) Status {
	st := Status{OS: s.readOS()}
	if st.Reason = s.unsupported(); st.Reason != "" {
		return st
	}
	st.Supported = true
	st.Reboot = s.reboot()
	st.Automatic = s.automatic(ctx)
	pkgs, err := s.packages(ctx)
	if err != nil {
		st.PackagesError = err.Error()
	}
	st.Packages = pkgs
	return st
}

func (s *Service) path(name string) string { return filepath.Join(s.root, name) }

func (s *Service) exists(name string) bool {
	_, err := os.Stat(s.path(name))
	return err == nil
}

// unsupported says why this system cannot be inspected, "" if it can. An
// agent in a container would describe the container, not the server.
func (s *Service) unsupported() string {
	switch {
	case !s.exists(systemdDir):
		return "the agent does not run directly on a systemd host"
	case !s.exists(aptGet) || !s.exists(dpkgStatus):
		return "only Debian and Ubuntu are supported"
	}
	return ""
}

func (s *Service) readOS() OS {
	var o OS
	if b, err := os.ReadFile(s.path(kernelFile)); err == nil {
		o.Kernel = strings.TrimSpace(string(b))
	}
	b, err := os.ReadFile(s.path(osReleaseFile))
	if err != nil {
		return o
	}
	for line := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			o.ID = v
		case "VERSION_ID":
			o.Version = v
		case "PRETTY_NAME":
			o.Name = v
		}
	}
	return o
}

func (s *Service) reboot() *Reboot {
	r := &Reboot{Packages: []string{}}
	fi, err := os.Stat(s.path(rebootFlag))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && slices.ContainsFunc(rebootReporters, s.exists) {
			r.Required = new(bool)
		}
		return r
	}
	required, at := true, fi.ModTime().UTC()
	r.Required, r.FlaggedAt = &required, &at
	// The hook appends a line per upgraded package, so names repeat.
	if b, err := os.ReadFile(s.path(rebootPackages)); err == nil {
		for _, name := range strings.Fields(string(b)) {
			if !slices.Contains(r.Packages, name) && len(r.Packages) < maxPackages {
				r.Packages = append(r.Packages, name)
			}
		}
	}
	return r
}

// modTime returns the modification time of name, zero if it does not exist.
func (s *Service) modTime(name string) time.Time {
	fi, err := os.Stat(s.path(name))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func (s *Service) packages(ctx context.Context) (*Packages, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lists, stamp := s.modTime(aptLists), s.modTime(aptUpdateStamp)
	key := fmt.Sprint(s.modTime(dpkgStatus).UnixNano(), lists.UnixNano(), stamp.UnixNano())
	if s.cached != nil && key == s.cacheKey && s.now().Sub(s.cachedAt) < maxCacheAge {
		return s.cached, nil
	}

	ctx, cancel := context.WithTimeout(ctx, aptTimeout)
	defer cancel()
	// A simulation needs neither root nor the dpkg lock. dist-upgrade because
	// a kernel update installs new packages, which upgrade would hold back.
	out, err := s.run(ctx, "apt-get", "-s", "-q", "-o", "APT::Get::Show-User-Simulation-Note=0", "dist-upgrade")
	if err != nil {
		return nil, fmt.Errorf("apt could not list the pending updates: %w", err)
	}
	p := parseSimulation(out)
	// The stamp is written on every successful refresh, where Ubuntu provides
	// it; the directory only changes when a list did.
	if stamp.After(lists) {
		lists = stamp
	}
	if !lists.IsZero() && s.hasLists() {
		at := lists.UTC()
		p.RefreshedAt = &at
	}
	s.cached, s.cacheKey, s.cachedAt = p, key, s.now()
	return p, nil
}

// hasLists reports whether any package list was ever downloaded.
func (s *Service) hasLists() bool {
	m, err := filepath.Glob(s.path(aptLists) + "/*Release")
	return err == nil && len(m) > 0
}

// instLine matches an upgrade in apt-get's simulation, such as
//
//	Inst libc6 [2.39-0ubuntu8.13] (2.39-0ubuntu8.14 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64]) []
//
// Newly installed packages have no current version and are left out.
var instLine = regexp.MustCompile(`^Inst (\S+) \[([^\]]+)\] \((\S+) ([^\[\)]*)`)

func parseSimulation(out []byte) *Packages {
	p := &Packages{Items: []Package{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := instLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		pkg := Package{Name: m[1], Current: m[2], Candidate: m[3], Security: fromSecurity(m[4])}
		p.Total++
		if pkg.Security {
			p.Security++
		}
		p.Items = append(p.Items, pkg)
	}
	slices.SortStableFunc(p.Items, func(a, b Package) int {
		if a.Security != b.Security {
			if a.Security {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(p.Items) > maxPackages {
		p.Items, p.Truncated = p.Items[:maxPackages], true
	}
	return p
}

// fromSecurity reports whether one of the comma-separated origins of a
// candidate is a security archive (noble-security, stable-security, ...).
func fromSecurity(origins string) bool {
	for o := range strings.SplitSeq(origins, ",") {
		if strings.HasSuffix(strings.TrimSpace(o), "-security") {
			return true
		}
	}
	return false
}

// execRunner runs a command in the C locale, turning a failure into the last
// line it wrote to standard error.
func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// needrestart would otherwise restart services behind the operator's back
	// when installing a package.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1")
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		lines := strings.Split(strings.TrimSpace(string(ee.Stderr)), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
			return nil, errors.New(last)
		}
	}
	return out, err
}

// periodicOn interprets an APT::Periodic interval: "0" and "" are off, any
// other number of days, "12h" or "always" are on.
func periodicOn(v string) bool {
	if v == "" {
		return false
	}
	n, err := strconv.Atoi(v)
	return err != nil || n > 0
}
