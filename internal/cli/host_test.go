package cli

import (
	"strings"
	"testing"

	"github.com/open-southeners/ki/internal/rpc"
)

const hostUpdatesJSON = `{"supported":true,
"os":{"id":"ubuntu","version":"24.04","name":"Ubuntu 24.04.5 LTS","kernel":"6.8.0-88-generic"},
"reboot":{"required":true,"packages":["libc6"],"flagged_at":"2026-12-25T07:56:00Z"},
"packages":{"total":2,"security":1,"truncated":false,"refreshed_at":"2026-12-25T07:00:00Z","items":[
{"name":"libexpat1","current":"2.6.1-2","candidate":"2.6.1-3","security":true},
{"name":"tzdata","current":"2025a","candidate":"2025b","security":false}]},
"automatic_security_updates":false}`

func TestHostUpdates(t *testing.T) {
	sock := startAgent(t, func(r *rpc.Router) { r.Handle(stub(&calls{}, "host.updates", hostUpdatesJSON)) })
	out, _, err := runCLI(t, sock, "", "host", "updates")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Ubuntu 24.04.5 LTS (kernel 6.8.0-88-generic)", "required by libc6 (last flagged",
		"2 pending, 1 of them security updates", "(old; refresh", "sudo ki agent host auto-updates on", "libexpat1", "2.6.1-3"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	out, _, err = runCLI(t, sock, "", "status")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Ubuntu 24.04.5 LTS: reboot required, 2 pending updates (1 security)"; !strings.Contains(out, want) {
		t.Errorf("status missing %q:\n%s", want, out)
	}
}

func TestHostUpdatesUnknownIsNotUpToDate(t *testing.T) {
	for name, tt := range map[string]struct{ result, want string }{
		"unsupported": {`{"supported":false,"reason":"only Debian and Ubuntu are supported","os":{},"reboot":null,"packages":null}`,
			"not supported: only Debian and Ubuntu"},
		"never refreshed": {`{"supported":true,"os":{},"reboot":{"required":null,"packages":[]},"packages":{"total":0,"items":[],"refreshed_at":null}}`,
			"never downloaded"},
		"apt failed": {`{"supported":true,"os":{},"reboot":{"required":null,"packages":[]},"packages":null,"packages_error":"E: broken"}`,
			"unknown: E: broken"},
	} {
		sock := startAgent(t, func(r *rpc.Router) { r.Handle(stub(&calls{}, "host.updates", tt.result)) })
		out, _, err := runCLI(t, sock, "", "host", "updates")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, tt.want) || strings.Contains(out, "none pending") {
			t.Errorf("%s: want %q in:\n%s", name, tt.want, out)
		}
	}
}

func TestHostAutoUpdatesNeedsRoot(t *testing.T) {
	old := hostGeteuid
	hostGeteuid = func() int { return 1000 }
	t.Cleanup(func() { hostGeteuid = old })
	_, _, err := runCLI(t, "", "", "host", "auto-updates", "on")
	if err == nil || !strings.Contains(err.Error(), "sudo ki agent host auto-updates on") {
		t.Errorf("err = %v", err)
	}
	if _, _, err := runCLI(t, "", "", "host", "auto-updates", "maybe"); err == nil {
		t.Error("an invalid argument was accepted")
	}
}
