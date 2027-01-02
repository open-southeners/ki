package hostupdates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	unattendedUpgrade = "usr/bin/unattended-upgrade"
	// autoConfFile sorts after the distribution's 20auto-upgrades, so it wins.
	autoConfFile = "etc/apt/apt.conf.d/99ki-agent-auto-updates"
)

// aptTimers download the package lists and install the updates every day.
var aptTimers = []string{"apt-daily.timer", "apt-daily-upgrade.timer"}

// automatic reports whether the system installs security updates by itself:
// unattended-upgrades is installed, apt's periodic settings turn it on and
// both timers run.
func (s *Service) automatic(ctx context.Context) bool {
	if !s.exists(unattendedUpgrade) {
		return false
	}
	out, err := s.run(ctx, "apt-config", "dump", "--no-empty", "--format", "%f=%v%n", "APT::Periodic")
	if err != nil {
		return false
	}
	conf := map[string]string{"Enable": "1"} // apt's default
	for line := range strings.Lines(string(out)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			conf[strings.TrimPrefix(k, "APT::Periodic::")] = v
		}
	}
	if !periodicOn(conf["Enable"]) || !periodicOn(conf["Update-Package-Lists"]) || !periodicOn(conf["Unattended-Upgrade"]) {
		return false
	}
	out, err = s.run(ctx, "systemctl", append([]string{"show", "-p", "ActiveState"}, aptTimers...)...)
	return err == nil && strings.Count(string(out), "ActiveState=active") == len(aptTimers)
}

// SetAutomatic turns the automatic installation of security updates on or off
// and reports whether anything had to change. It needs root. Rebooting stays
// with the operator. progress is called before each slow step.
func (s *Service) SetAutomatic(ctx context.Context, on bool, progress func(string)) (changed bool, err error) {
	if reason := s.unsupported(); reason != "" {
		return false, errors.New(reason)
	}
	if s.automatic(ctx) == on {
		return false, nil
	}
	if on && !s.exists(unattendedUpgrade) {
		progress("installing unattended-upgrades")
		for _, args := range [][]string{
			{"update"},
			{"install", "-y", "--no-install-recommends", "unattended-upgrades"},
		} {
			// The system may be running its own apt job right now.
			args = append([]string{"-q", "-o", "DPkg::Lock::Timeout=120"}, args...)
			if _, err := s.run(ctx, "apt-get", args...); err != nil {
				return false, fmt.Errorf("install unattended-upgrades: %w", err)
			}
		}
	}
	if err := s.writeAutoConf(on); err != nil {
		return false, err
	}
	if on {
		if _, err := s.run(ctx, "systemctl", append([]string{"enable", "--now"}, aptTimers...)...); err != nil {
			return false, fmt.Errorf("start apt's timers: %w", err)
		}
	}
	if s.automatic(ctx) != on {
		return false, fmt.Errorf("the setting was written to /%s but has no effect; look for another file in /etc/apt/apt.conf.d that sets APT::Periodic", autoConfFile)
	}
	return true, nil
}

// writeAutoConf writes apt's periodic settings. Turning updates off keeps the
// lists fresh, so pending updates are still noticed.
func (s *Service) writeAutoConf(on bool) error {
	upgrade := "0"
	if on {
		upgrade = "1"
	}
	content := "// Written by `ki agent host auto-updates`.\n" +
		"APT::Periodic::Enable \"1\";\n" +
		"APT::Periodic::Update-Package-Lists \"1\";\n" +
		"APT::Periodic::Unattended-Upgrade \"" + upgrade + "\";\n"
	path := s.path(autoConfFile)
	// apt ignores files with this extension, should a crash leave one behind.
	tmp := path + ".ki-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write apt settings: %w", err)
	}
	// Whatever the umask, the agent must be able to read it back.
	if err := os.Chmod(tmp, 0o644); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write apt settings: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write apt settings: %w", err)
	}
	return nil
}
