package hostupdates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Real output of apt-get -s -q dist-upgrade on Ubuntu 24.04 (arm64), plus a
// non-security update, a new package and a Debian origin.
const simulation = `Reading package lists...
Building dependency tree...
Reading state information...
Calculating upgrade...
The following NEW packages will be installed:
  linux-image-6.8.0-90-generic
The following packages will be upgraded:
  dpkg libc6 openssl perl tzdata
5 upgraded, 1 newly installed, 0 to remove and 0 not upgraded.
Inst tzdata [2025a-0ubuntu1] (2025b-0ubuntu1 Ubuntu:24.04/noble-updates [all])
Inst dpkg [1.22.6ubuntu6.6] (1.22.6ubuntu6.7 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64])
Conf dpkg (1.22.6ubuntu6.7 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64])
Inst perl [5.38.2-3.2ubuntu0.7] (5.38.2-3.2ubuntu0.9 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64]) []
Inst libc6 [2.39-0ubuntu8.13] (2.39-0ubuntu8.14 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64]) [perl:arm64 ]
Inst openssl [3.5.1-1] (3.5.4-1~deb13u1 Debian-Security:13/stable-security [arm64])
Inst linux-image-6.8.0-90-generic (6.8.0-90.91 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [arm64])
`

func TestParseSimulation(t *testing.T) {
	p := parseSimulation([]byte(simulation))
	if p.Total != 5 || p.Security != 4 || p.Truncated {
		t.Fatalf("total=%d security=%d truncated=%v", p.Total, p.Security, p.Truncated)
	}
	var names []string
	for _, it := range p.Items {
		names = append(names, it.Name)
	}
	if want := []string{"dpkg", "libc6", "openssl", "perl", "tzdata"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if got, want := p.Items[1], (Package{"libc6", "2.39-0ubuntu8.13", "2.39-0ubuntu8.14", true}); got != want {
		t.Errorf("libc6 = %+v", got)
	}

	var many strings.Builder
	for i := range maxPackages + 5 {
		fmt.Fprintf(&many, "Inst p%d [1] (2 Ubuntu:24.04/noble-updates [all])\n", i)
	}
	p = parseSimulation([]byte(many.String()))
	if p.Total != maxPackages+5 || len(p.Items) != maxPackages || !p.Truncated {
		t.Errorf("capped: total=%d items=%d truncated=%v", p.Total, len(p.Items), p.Truncated)
	}
}

// host is a fake system: files below root plus the answers of its commands.
type host struct {
	root     string
	aptRuns  int
	aptErr   error
	periodic string
	timers   int // how many of apt's timers are active
	ran      []string
}

func (h *host) write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(h.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (h *host) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	h.ran = append(h.ran, line)
	switch {
	case strings.HasPrefix(line, "apt-get -s "):
		h.aptRuns++
		return []byte(simulation), h.aptErr
	case name == "apt-get" && strings.HasSuffix(line, "install -y --no-install-recommends unattended-upgrades"):
		return nil, os.WriteFile(filepath.Join(h.root, unattendedUpgrade), nil, 0o755)
	case name == "apt-config":
		// Like apt: the file ki writes overrides the distribution's.
		out := h.periodic
		if b, err := os.ReadFile(filepath.Join(h.root, autoConfFile)); err == nil {
			for l := range strings.Lines(string(b)) {
				if k, v, ok := strings.Cut(strings.TrimRight(l, ";\n"), " "); ok && strings.HasPrefix(k, "APT::") {
					out += k + "=" + strings.Trim(v, `"`) + "\n"
				}
			}
		}
		return []byte(out), nil
	case strings.HasPrefix(line, "systemctl show"):
		return []byte(strings.Repeat("ActiveState=active\n\n", h.timers)), nil
	case strings.HasPrefix(line, "systemctl enable --now"):
		h.timers = len(aptTimers)
	}
	return nil, nil
}

func ubuntu(t *testing.T) (*host, *Service) {
	h := &host{root: t.TempDir()}
	h.write(t, osReleaseFile, "PRETTY_NAME=\"Ubuntu 24.04.5 LTS\"\nVERSION_ID=\"24.04\"\nID=ubuntu\n")
	h.write(t, kernelFile, "6.8.0-88-generic\n")
	h.write(t, systemdDir+"/x", "")
	h.write(t, aptGet, "")
	h.write(t, dpkgStatus, "")
	h.write(t, aptLists+"/noble_InRelease", "")
	h.write(t, rebootReporters[0], "")
	h.write(t, "etc/apt/apt.conf.d/20auto-upgrades", "")
	h.write(t, "usr/bin/x", "")
	return h, NewWith(h.root, h.run)
}

func TestStatus(t *testing.T) {
	h, s := ubuntu(t)
	st := s.Status(t.Context())
	if !st.Supported || st.OS != (OS{"ubuntu", "24.04", "Ubuntu 24.04.5 LTS", "6.8.0-88-generic"}) {
		t.Fatalf("status = %+v", st)
	}
	if st.Reboot.Required == nil || *st.Reboot.Required || st.Reboot.FlaggedAt != nil {
		t.Errorf("reboot = %+v, want not required", st.Reboot)
	}
	if st.Packages == nil || st.Packages.Security != 4 || st.Packages.RefreshedAt == nil {
		t.Errorf("packages = %+v", st.Packages)
	}
	if st.Automatic {
		t.Error("automatic updates reported without unattended-upgrades")
	}

	h.write(t, rebootFlag, "*** System restart required ***\n")
	h.write(t, rebootPackages, "libc6\nlibc6\nlinux-base\n")
	st = s.Status(t.Context())
	if st.Reboot.Required == nil || !*st.Reboot.Required || st.Reboot.FlaggedAt == nil ||
		!slices.Equal(st.Reboot.Packages, []string{"libc6", "linux-base"}) {
		t.Errorf("reboot = %+v", st.Reboot)
	}
}

func TestRebootUnknownWithoutReporter(t *testing.T) {
	h, s := ubuntu(t)
	if err := os.Remove(filepath.Join(h.root, rebootReporters[0])); err != nil {
		t.Fatal(err)
	}
	if r := s.Status(t.Context()).Reboot; r.Required != nil {
		t.Errorf("required = %v, want unknown", *r.Required)
	}
}

func TestUnsupported(t *testing.T) {
	for _, missing := range []string{systemdDir, aptGet} {
		h, s := ubuntu(t)
		if err := os.RemoveAll(filepath.Join(h.root, missing)); err != nil {
			t.Fatal(err)
		}
		st := s.Status(t.Context())
		if st.Supported || st.Reason == "" || st.Reboot != nil || st.Packages != nil || len(h.ran) != 0 {
			t.Errorf("without %s: %+v, ran %v", missing, st, h.ran)
		}
		if _, err := s.SetAutomatic(t.Context(), true, func(string) {}); err == nil {
			t.Errorf("without %s: SetAutomatic succeeded", missing)
		}
	}
}

func TestPackagesCache(t *testing.T) {
	h, s := ubuntu(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	check := func(what string, want int) {
		t.Helper()
		if st := s.Status(t.Context()); st.Packages == nil {
			t.Fatalf("%s: %s", what, st.PackagesError)
		}
		if h.aptRuns != want {
			t.Errorf("%s: apt ran %d times, want %d", what, h.aptRuns, want)
		}
	}
	check("first", 1)
	check("unchanged", 1)
	later := now.Add(time.Minute)
	if err := os.Chtimes(filepath.Join(h.root, dpkgStatus), later, later); err != nil {
		t.Fatal(err)
	}
	check("a package was installed", 2)
	h.write(t, aptUpdateStamp, "")
	check("the lists were refreshed", 3)
	now = now.Add(maxCacheAge)
	check("the answer got old", 4)
}

func TestPackagesErrorIsReportedAndNotCached(t *testing.T) {
	h, s := ubuntu(t)
	h.aptErr = errors.New("E: broken sources")
	if st := s.Status(t.Context()); st.Packages != nil || !strings.Contains(st.PackagesError, "broken sources") {
		t.Fatalf("status = %+v", st)
	}
	h.aptErr = nil
	if st := s.Status(t.Context()); st.Packages == nil || st.PackagesError != "" {
		t.Errorf("status after recovery = %+v", st)
	}
}

func TestAutomatic(t *testing.T) {
	const on = "APT::Periodic::Update-Package-Lists=1\nAPT::Periodic::Unattended-Upgrade=1\n"
	for name, tt := range map[string]struct {
		periodic string
		timers   int
		want     bool
	}{
		"on":              {on, 2, true},
		"every 12 hours":  {strings.ReplaceAll(on, "=1", "=12h"), 2, true},
		"timer stopped":   {on, 1, false},
		"periodic off":    {on + "APT::Periodic::Enable=0\n", 2, false},
		"only lists":      {"APT::Periodic::Update-Package-Lists=1\n", 2, false},
		"never refreshed": {"APT::Periodic::Unattended-Upgrade=1\n", 2, false},
	} {
		h, s := ubuntu(t)
		h.write(t, unattendedUpgrade, "")
		h.periodic, h.timers = tt.periodic, tt.timers
		if got := s.Status(t.Context()).Automatic; got != tt.want {
			t.Errorf("%s: automatic = %v, want %v", name, got, tt.want)
		}
	}
}

func TestSetAutomatic(t *testing.T) {
	h, s := ubuntu(t)
	set := func(on, wantChanged bool) {
		t.Helper()
		changed, err := s.SetAutomatic(t.Context(), on, func(string) {})
		if err != nil || changed != wantChanged {
			t.Fatalf("SetAutomatic(%v) = %v, %v; want %v", on, changed, err, wantChanged)
		}
		if got := s.Status(t.Context()).Automatic; got != on {
			t.Fatalf("automatic = %v after SetAutomatic(%v)", got, on)
		}
	}
	set(false, false)
	set(true, true)
	set(true, false)
	set(false, true)
	b, err := os.ReadFile(filepath.Join(h.root, autoConfFile))
	if err != nil || !strings.Contains(string(b), `Update-Package-Lists "1"`) {
		t.Errorf("off must keep refreshing the lists: %s (%v)", b, err)
	}
}

func TestSetAutomaticReportsAnOverride(t *testing.T) {
	_, s := ubuntu(t)
	run := s.run
	s.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "apt-config" {
			return []byte("APT::Periodic::Enable=0\n"), nil
		}
		return run(ctx, name, args...)
	}
	if _, err := s.SetAutomatic(t.Context(), true, func(string) {}); err == nil || !strings.Contains(err.Error(), "no effect") {
		t.Errorf("err = %v", err)
	}
}
