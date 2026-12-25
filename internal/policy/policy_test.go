package policy

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// loadFixture reads testdata/<name>.json, substitutes the @ROOT@ placeholder
// with a fresh temp dir and returns the parsed model and that root.
func loadFixture(t *testing.T, name string) (*Project, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseCompose([]byte(strings.ReplaceAll(string(b), "@ROOT@", root)))
	if err != nil {
		t.Fatalf("ParseCompose(%s): %v", name, err)
	}
	return p, root
}

func rulesOf(vs []Violation) []string {
	var r []string
	for _, v := range vs {
		r = append(r, v.Rule)
	}
	return r
}

func TestCleanFixturePasses(t *testing.T) {
	p, root := loadFixture(t, "clean")
	if got := len(p.Services); got != 2 {
		t.Fatalf("services = %d, want 2", got)
	}
	if vs := Check(root, p, Options{}); len(vs) != 0 {
		t.Fatalf("clean fixture violations: %+v", vs)
	}
}

func TestFeaturesFixturePasses(t *testing.T) {
	p, root := loadFixture(t, "clean__features")
	if vs := Check(root, p, Options{}); len(vs) != 0 {
		t.Fatalf("violations: %+v", vs)
	}
}

func TestRuleFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		if strings.HasPrefix(name, "clean") {
			continue
		}
		rule, _, _ := strings.Cut(name, "__") // <rule>[__<variant>]
		covered[rule] = true
		t.Run(name, func(t *testing.T) {
			p, root := loadFixture(t, name)
			vs := Check(root, p, Options{})
			if len(vs) == 0 {
				t.Fatal("no violations")
			}
			for _, v := range vs {
				if v.Rule != rule {
					t.Errorf("unexpected violation %+v, want only rule %q", v, rule)
				}
			}
		})
	}
	for _, rule := range Rules {
		if rule != RuleProjectRoot && rule != RuleUnparseable && rule != RuleBuildNotAllowed && rule != RuleForeignResource && !covered[rule] {
			t.Errorf("rule %q has no fixture", rule)
		}
	}
}

func TestRuntimeAndProviderRules(t *testing.T) {
	root := t.TempDir()
	tests := []struct {
		name    string
		service string
		want    []string
	}{
		{"runtime empty", `{}`, nil},
		{"runtime runc", `{"runtime":"runc"}`, nil},
		{"runtime runc padded", `{"runtime":" runc "}`, nil},
		{"runtime other", `{"runtime":"nvidia"}`, []string{RuleRuntime}},
		{"runtime case differs", `{"runtime":"RUNC"}`, []string{RuleRuntime}},
		{"provider object", `{"provider":{"type":"model"}}`, []string{RuleProvider}},
		{"provider empty object", `{"provider":{}}`, []string{RuleProvider}},
		{"provider null", `{"provider":null}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := ParseCompose([]byte(`{"name":"t","services":{"a":` + tt.service + `}}`))
			if err != nil {
				t.Fatal(err)
			}
			if got := rulesOf(Check(root, p, Options{})); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("rules = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDockerSocketFixtureAlsoInsideRoot(t *testing.T) {
	// The socket rule fires even though ./run/docker.sock is inside the root.
	p, root := loadFixture(t, "docker_socket")
	vs := Check(root, p, Options{})
	if len(vs) != 1 || vs[0].Service != "a" {
		t.Fatalf("got %+v", vs)
	}
}

func TestParseShapes(t *testing.T) {
	p, _ := loadFixture(t, "clean")
	web := p.Services["web"]
	if web.Build == nil || !strings.HasSuffix(web.Build.Context, "/web") {
		t.Errorf("build = %+v", web.Build)
	}
	if len(web.EnvFiles) != 1 || !strings.HasSuffix(web.EnvFiles[0], "/app.env") {
		t.Errorf("env files = %v", web.EnvFiles)
	}
	if web.Sysctls["net.core.somaxconn"] != "1024" {
		t.Errorf("sysctls = %v", web.Sysctls)
	}
	if len(web.Volumes) != 4 || web.Volumes[0].Type != "bind" || web.Volumes[2].Type != "volume" {
		t.Errorf("volumes = %+v", web.Volumes)
	}
	if !web.Volumes[1].ReadOnly {
		t.Errorf("read_only lost: %+v", web.Volumes[1])
	}
	if p.Configs["nginx_conf"].File == "" || p.Secrets["db_password"].File == "" {
		t.Errorf("config/secret files lost")
	}
	if p.Volumes["dbdata"] == nil || p.Volumes["cache"].Driver != "local" {
		t.Errorf("volumes = %+v", p.Volumes)
	}
	if p.Services["db"].NetworkMode != "service:web" {
		t.Errorf("db network_mode = %q", p.Services["db"].NetworkMode)
	}
}

func TestParseVariantShapes(t *testing.T) {
	in := `{"services":{"a":{
		"build":"/x/ctx",
		"env_file":"/x/e.env",
		"sysctls":["net.a=1","kernel.b=2"],
		"devices":["/dev/sda:/dev/sda"],
		"volumes":["/h:/c:ro","named:/n","/anon","./rel:/r"],
		"command":null,"privileged":null}}}`
	p, err := ParseCompose([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	a := p.Services["a"]
	if a.Build.Context != "/x/ctx" || a.EnvFiles[0] != "/x/e.env" || a.Sysctls["kernel.b"] != "2" || len(a.Devices) != 1 {
		t.Errorf("a = %+v", a)
	}
	want := []Mount{
		{Type: "bind", Source: "/h", Target: "/c", ReadOnly: true},
		{Type: "volume", Source: "named", Target: "/n"},
		{Type: "volume", Target: "/anon"},
		{Type: "bind", Source: "./rel", Target: "/r"},
	}
	if !reflect.DeepEqual(a.Volumes, want) {
		t.Errorf("volumes = %+v", a.Volumes)
	}
}

func TestParseRejectsBadTypes(t *testing.T) {
	bad := map[string]string{
		"not json":          `nope`,
		"trailing":          `{} {}`,
		"services array":    `{"services":[]}`,
		"service string":    `{"services":{"a":"x"}}`,
		"privileged string": `{"services":{"a":{"privileged":"true"}}}`,
		"network_mode num":  `{"services":{"a":{"network_mode":5}}}`,
		"cap_add string":    `{"services":{"a":{"cap_add":"ALL"}}}`,
		"volumes object":    `{"services":{"a":{"volumes":{}}}}`,
		"volume number":     `{"services":{"a":{"volumes":[1]}}}`,
		"env_file number":   `{"services":{"a":{"env_file":3}}}`,
		"env_file obj":      `{"services":{"a":{"env_file":[{"x":1}]}}}`,
		"build number":      `{"services":{"a":{"build":1}}}`,
		"gpus number":       `{"services":{"a":{"gpus":3}}}`,
		"sysctl obj value":  `{"services":{"a":{"sysctls":{"k":{}}}}}`,
		"top volume string": `{"volumes":{"v":"x"}}`,
		"driver_opts list":  `{"volumes":{"v":{"driver_opts":[]}}}`,
		"config file num":   `{"configs":{"c":{"file":1}}}`,
	}
	for name, in := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCompose([]byte(in)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

// check runs Check against a one-service project built in code.
func check(t *testing.T, s Service, opts Options) []Violation {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	s.Name = "a"
	return Check(root, &Project{Services: map[string]*Service{"a": &s, "b": {Name: "b"}}}, opts)
}

func TestServiceRuleVariants(t *testing.T) {
	tests := []struct {
		name string
		s    Service
		want []string
	}{
		{"empty", Service{}, nil},
		{"net host", Service{NetworkMode: "host"}, []string{RuleNetworkMode}},
		{"net HOST", Service{NetworkMode: "HOST"}, []string{RuleNetworkMode}},
		{"net container", Service{NetworkMode: "container:x"}, []string{RuleNetworkMode}},
		{"net ns", Service{NetworkMode: "ns:/proc/1/ns/net"}, []string{RuleNetworkMode}},
		{"net service ok", Service{NetworkMode: "service:b"}, nil},
		{"net service unknown", Service{NetworkMode: "service:zzz"}, []string{RuleNetworkMode}},
		{"net none", Service{NetworkMode: "none"}, nil},
		{"net bridge", Service{NetworkMode: "bridge"}, nil},
		{"net custom", Service{NetworkMode: "mynet"}, []string{RuleNetworkMode}},
		{"net default", Service{NetworkMode: "default"}, nil},
		{"pid host", Service{Pid: "host"}, []string{RulePid}},
		{"pid container", Service{Pid: "container:x"}, []string{RulePid}},
		{"pid service ok", Service{Pid: "service:b"}, nil},
		{"ipc host", Service{Ipc: "host"}, []string{RuleIpc}},
		{"ipc container", Service{Ipc: "container:x"}, []string{RuleIpc}},
		{"ipc shareable", Service{Ipc: "shareable"}, nil},
		{"uts host", Service{Uts: "host"}, []string{RuleUts}},
		{"userns host", Service{UsernsMode: "host"}, []string{RuleUsernsMode}},
		{"cgroup host", Service{Cgroup: "host"}, []string{RuleCgroup}},
		{"cgroup private", Service{Cgroup: "private"}, nil},
		{"cap default ok", Service{CapAdd: []string{"NET_BIND_SERVICE"}}, nil},
		{"cap prefix ok", Service{CapAdd: []string{"cap_net_bind_service"}}, nil},
		{"cap sys_admin", Service{CapAdd: []string{"SYS_ADMIN"}}, []string{RuleCapAdd}},
		{"cap all", Service{CapAdd: []string{"all"}}, []string{RuleCapAdd}},
		{"gpus", Service{Gpus: 1}, []string{RuleDevices}},
		{"deploy devices", Service{DeployDevices: 1}, []string{RuleDevices}},
		{"build ssh", Service{Build: &Build{Context: "https://x/y", SSH: []string{"default"}}}, []string{RuleBuildSSH}},
		{"dockerfile remote ctx", Service{Build: &Build{Context: "https://x/y", Dockerfile: "../x"}}, nil},
		{"devices", Service{Devices: []string{"/dev/x"}}, []string{RuleDevices}},
		{"dev cgroup rules", Service{DeviceCgroupRules: []string{"a *:* rwm"}}, []string{RuleDeviceCgroupRules}},
		{"cgroup_parent", Service{CgroupParent: "x"}, []string{RuleCgroupParent}},
		{"volumes_from", Service{VolumesFrom: []string{"b"}}, []string{RuleVolumesFrom}},
		{"sysctl net ok", Service{Sysctls: map[string]string{"net.ipv4.ip_forward": "1"}}, nil},
		{"sysctl kernel", Service{Sysctls: map[string]string{"kernel.core_pattern": "|x"}}, []string{RuleSysctls}},
		{"mount type cluster", Service{Volumes: []Mount{{Type: "cluster", Source: "x", Target: "/x"}}}, []string{RuleUnparseable}},
		{"mount type empty", Service{Volumes: []Mount{{Source: "x", Target: "/x"}}}, []string{RuleUnparseable}},
		{"bind no source", Service{Volumes: []Mount{{Type: "bind", Target: "/x"}}}, []string{RuleUnparseable}},
		{"bind relative", Service{Volumes: []Mount{{Type: "bind", Source: "./x", Target: "/x"}}}, []string{RuleBindMount}},
		{"named volume", Service{Volumes: []Mount{{Type: "volume", Source: "v", Target: "/x"}}}, nil},
		{"volume path source", Service{Volumes: []Mount{{Type: "volume", Source: "/etc", Target: "/x"}}}, []string{RuleBindMount}},
		{"tmpfs", Service{Volumes: []Mount{{Type: "tmpfs", Target: "/x"}}}, nil},
		{"build remote", Service{Build: &Build{Context: "https://github.com/x/y.git", AdditionalContexts: map[string]string{"a": "docker-image://alpine", "b": "service:b"}}}, nil},
		{"build relative", Service{Build: &Build{Context: "."}}, []string{RuleBuildContext}},
		{"build additional outside", Service{Build: &Build{Context: "https://x/y", AdditionalContexts: map[string]string{"e": "/etc"}}}, []string{RuleBuildContext}},
		{"env_file relative", Service{EnvFiles: []string{"a.env"}}, []string{RuleEnvFile}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := rulesOf(check(t, tc.s, Options{}))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSecurityOpt(t *testing.T) {
	bad := []string{"seccomp=unconfined", "seccomp:unconfined", "SECCOMP=Unconfined", "apparmor=unconfined",
		"label=disable", "label:disable", "label=type:spc_t", "systempaths=unconfined",
		"no-new-privileges=false", "no-new-privileges:false", " seccomp = unconfined ",
		"seccomp=/etc/profile.json", "apparmor=chrome", "label=user:u", "label=type:container_t", "writable-cgroups=true", "future-option"}
	for _, o := range bad {
		if got := rulesOf(check(t, Service{SecurityOpt: []string{o}}, Options{})); !reflect.DeepEqual(got, []string{RuleSecurityOpt}) {
			t.Errorf("%q: rules = %v", o, got)
		}
	}
	ok := []string{"no-new-privileges=true", "no-new-privileges", "seccomp=builtin", "apparmor=docker-default", "label=level:s0:c1,c2"}
	for _, o := range ok {
		if got := check(t, Service{SecurityOpt: []string{o}}, Options{}); len(got) != 0 {
			t.Errorf("%q: unexpected %+v", o, got)
		}
	}
}

func TestCapabilityOptions(t *testing.T) {
	s := Service{CapAdd: []string{"CHOWN", "NET_BIND_SERVICE"}}
	if got := rulesOf(check(t, s, Options{})); !reflect.DeepEqual(got, []string{RuleCapAdd}) {
		t.Errorf("default: %v", got)
	}
	if got := check(t, s, Options{AllowedCapabilities: []string{"CAP_CHOWN", "net_bind_service"}}); len(got) != 0 {
		t.Errorf("custom allowlist: %+v", got)
	}
	if got := check(t, Service{CapAdd: []string{"NET_BIND_SERVICE"}}, Options{AllowedCapabilities: []string{}}); len(got) != 1 {
		t.Errorf("empty allowlist should allow nothing: %+v", got)
	}
	if got := check(t, Service{CapAdd: []string{"ALL"}}, Options{AllowedCapabilities: []string{"ALL"}}); len(got) != 1 {
		t.Errorf("ALL must never be allowed: %+v", got)
	}
}

func TestPathContainment(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	root := filepath.Join(base, "app")
	evil := filepath.Join(base, "app-evil")
	for _, d := range []string{root, evil, filepath.Join(root, "data")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Symlinks inside the project pointing out of it.
	if err := os.Symlink("/", filepath.Join(root, "rootlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, filepath.Join(root, "evillink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "data"), filepath.Join(root, "okay")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing-target", filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	// The project root itself reached through a symlink.
	rootAlias := filepath.Join(base, "alias")
	if err := os.Symlink(root, rootAlias); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, source string
		bad          bool
	}{
		{"root itself", root, false},
		{"child", filepath.Join(root, "data"), false},
		{"not yet existing child", filepath.Join(root, "new", "deep", "dir"), false},
		{"dotdot inside", filepath.Join(root, "data", "..", "data"), false},
		{"symlink inside", filepath.Join(root, "okay"), false},
		{"via root alias", filepath.Join(rootAlias, "data"), false},
		{"parent", base, true},
		{"sibling with shared prefix", evil, true},
		{"file in shared-prefix sibling", filepath.Join(evil, "x"), true},
		{"dotdot escape", filepath.Join(root, "..", "app-evil"), true},
		{"dotdot escape to missing", filepath.Join(root, "data", "..", "..", "nothing"), true},
		{"symlink to /", filepath.Join(root, "rootlink"), true},
		{"below symlink to /", filepath.Join(root, "rootlink", "etc"), true},
		{"below symlink to sibling", filepath.Join(root, "evillink", "x", "y"), true},
		{"dangling symlink", filepath.Join(root, "dangling"), true},
		{"below dangling symlink", filepath.Join(root, "dangling", "x"), true},
		{"filesystem root", "/", true},
		{"etc", "/etc", true},
	}
	for _, tc := range tests {
		for _, r := range []string{root, rootAlias} {
			t.Run(tc.name, func(t *testing.T) {
				p := &Project{Services: map[string]*Service{"a": {Name: "a", Volumes: []Mount{{Type: "bind", Source: tc.source, Target: "/x"}}, EnvFiles: []string{tc.source}}}}
				vs := Check(r, p, Options{})
				if tc.bad != (len(vs) > 0) {
					t.Fatalf("root %s source %s: violations = %+v, want bad=%v", r, tc.source, vs, tc.bad)
				}
				if tc.bad {
					rs := rulesOf(vs)
					if !contains(rs, RuleBindMount) || !contains(rs, RuleEnvFile) {
						t.Fatalf("rules = %v", rs)
					}
				}
			})
		}
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestSymlinkToSocketInsideRoot(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	link := filepath.Join(root, "sock")
	if err := os.Symlink("/var/run/docker.sock", link); err != nil {
		t.Fatal(err)
	}
	p := &Project{Services: map[string]*Service{"a": {Name: "a", Volumes: []Mount{{Type: "bind", Source: link, Target: "/s"}}}}}
	rs := rulesOf(Check(root, p, Options{}))
	if !contains(rs, RuleDockerSocket) || !contains(rs, RuleBindMount) {
		t.Fatalf("rules = %v", rs)
	}
}

func TestSymlinkToMissingSocketInsideRoot(t *testing.T) {
	// A link to a socket path must trip docker_socket even when the target
	// does not exist on the machine running the check (e.g. a container).
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.Symlink("/nonexistent-dir/docker.sock", filepath.Join(root, "l1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/run/podman/podman.sock", filepath.Join(root, "l2")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/var/run", filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"l1", "l2", "dir", "dir/docker.sock"} {
		p := &Project{Services: map[string]*Service{"a": {Name: "a", Volumes: []Mount{{Type: "bind", Source: filepath.Join(root, src), Target: "/s"}}}}}
		if rs := rulesOf(Check(root, p, Options{})); !contains(rs, RuleDockerSocket) {
			t.Errorf("%s: rules = %v", src, rs)
		}
	}
}

func TestDockerSocketRule(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	tests := []struct {
		source string
		want   bool
	}{
		{"/var/run/docker.sock", true},
		{"/run/docker.sock", true},
		{"/run/containerd/containerd.sock", true},
		{"/run/podman/podman.sock", true},
		{"/some/where/docker.sock", true},
		{filepath.Join(root, "docker.sock"), true},
		{"/run", true},
		{"/var/run", true},
		{"/var", true},
		{"/run/containerd", true},
		{"/", true},
		{"/var/run/../run/docker.sock", true},
		{"/var/run/docker.sock/", true},
		{"/etc", false},
		{"/run/user", false},
		{"/var/runner", false},
		{filepath.Join(root, "data"), false},
	}
	for _, tc := range tests {
		p := &Project{Services: map[string]*Service{"a": {Name: "a", Volumes: []Mount{{Type: "bind", Source: tc.source, Target: "/x"}}}}}
		got := contains(rulesOf(Check(root, p, Options{})), RuleDockerSocket)
		if got != tc.want {
			t.Errorf("source %q: docker_socket = %v, want %v", tc.source, got, tc.want)
		}
	}
}

func TestVolumeDriverOpts(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	tests := []struct {
		name string
		v    Volume
		want []string
	}{
		{"plain", Volume{}, nil},
		{"local", Volume{Driver: "local"}, nil},
		{"nfs", Volume{Driver: "local", DriverOpts: map[string]string{"type": "nfs", "o": "addr=1.2.3.4", "device": ":/x"}}, nil},
		{"external", Volume{External: true, DriverOpts: map[string]string{"o": "bind", "device": "/etc"}}, []string{RuleExternalVolume}},
		{"plugin driver", Volume{Driver: "rexray"}, []string{RuleVolumeDriverOpts}},
		{"bind inside", Volume{DriverOpts: map[string]string{"o": "bind", "type": "none", "device": filepath.Join(root, "d")}}, nil},
		{"bind outside", Volume{DriverOpts: map[string]string{"o": "bind", "type": "none", "device": "/etc"}}, []string{RuleVolumeDriverOpts}},
		{"o only", Volume{DriverOpts: map[string]string{"o": "ro,Bind", "device": "/etc"}}, []string{RuleVolumeDriverOpts}},
		{"rbind", Volume{DriverOpts: map[string]string{"o": "rbind", "device": "/etc"}}, []string{RuleVolumeDriverOpts}},
		{"type none only", Volume{DriverOpts: map[string]string{"type": "none", "device": "/etc"}}, []string{RuleVolumeDriverOpts}},
		{"no device", Volume{DriverOpts: map[string]string{"o": "bind"}}, []string{RuleVolumeDriverOpts}},
		{"relative device", Volume{DriverOpts: map[string]string{"o": "bind", "device": "data"}}, []string{RuleVolumeDriverOpts}},
		{"socket device", Volume{DriverOpts: map[string]string{"o": "bind", "device": "/var/run/docker.sock"}}, []string{RuleDockerSocket, RuleVolumeDriverOpts}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &Project{Volumes: map[string]*Volume{"v": &tc.v}}
			got := rulesOf(Check(root, p, Options{}))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConfigAndSecretFiles(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	p := &Project{
		Configs: map[string]*File{"in": {File: filepath.Join(root, "a")}, "out": {File: "/etc/passwd"}, "env": {}},
		Secrets: map[string]*File{"in": {File: filepath.Join(root, "s")}, "out": {File: "/etc/shadow"}},
	}
	got := rulesOf(Check(root, p, Options{}))
	if !reflect.DeepEqual(got, []string{RuleConfigFile, RuleSecretFile}) {
		t.Fatalf("rules = %v", got)
	}
}

func TestBadProjectRoot(t *testing.T) {
	p := &Project{Services: map[string]*Service{"a": {Name: "a", Privileged: true}}}
	vs := Check("", p, Options{})
	if len(vs) != 1 || vs[0].Rule != RuleProjectRoot {
		t.Fatalf("empty root: %+v", vs)
	}
	if vs := Check(t.TempDir(), nil, Options{}); len(vs) != 1 || vs[0].Rule != RuleUnparseable {
		t.Fatalf("nil project: %+v", vs)
	}
}

func TestOutputSorted(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	p := &Project{Services: map[string]*Service{
		"z": {Name: "z", Privileged: true, Uts: "host"},
		"a": {Name: "a", Pid: "host", Privileged: true},
		"m": {Name: "m", Cgroup: "host"},
	}}
	vs := Check(root, p, Options{})
	var got []string
	for _, v := range vs {
		got = append(got, v.Service+"/"+v.Rule)
	}
	want := []string{"a/pid", "a/privileged", "m/cgroup", "z/privileged", "z/uts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if again := Check(root, p, Options{}); !reflect.DeepEqual(vs, again) {
		t.Fatal("non-deterministic output")
	}
}

func TestRulesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Rules {
		if seen[r] {
			t.Errorf("duplicate rule %q", r)
		}
		seen[r] = true
	}
}

func TestReservedLabelRule(t *testing.T) {
	root := t.TempDir()
	tests := []struct {
		name   string
		labels string
		want   []string // reserved keys, in sorted order
	}{
		{"none", `{}`, nil},
		{"app labels", `{"com.example.a":"1","kiwi.x":"1","traefik":"1","ki":"1"}`, nil},
		{"expose allowed", `{"ki.expose.port":"80","ki.expose.domains":"a.test","ki.expose.path":"/x"}`, nil},
		{"traefik", `{"traefik.enable":"true"}`, []string{"traefik.enable"}},
		{"traefik case", `{"Traefik.http.routers.x":"1"}`, []string{"Traefik.http.routers.x"}},
		{"ki other", `{"ki.foo":"1","ki.expose":"1","ki.expose.port.x":"1"}`, []string{"ki.expose", "ki.expose.port.x", "ki.foo"}},
		{"ki case", `{"KI.expose.port":"80"}`, []string{"KI.expose.port"}},
		{"list form", `["traefik.enable=true","ki.expose.port=80","ki.bad=secretvalue"]`, []string{"ki.bad", "traefik.enable"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := ParseCompose([]byte(`{"name":"t","services":{"a":{"labels":` + tt.labels + `}}}`))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, v := range Check(root, p, Options{}) {
				if v.Rule != RuleReservedLabel || v.Service != "a" {
					t.Fatalf("unexpected violation %+v", v)
				}
				if strings.Contains(v.Detail, "secretvalue") {
					t.Fatalf("detail leaks value: %q", v.Detail)
				}
				got = append(got, v.Detail)
			}
			var want []string
			for _, k := range tt.want {
				want = append(want, `label "`+k+`" is reserved`)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("details = %q, want %q", got, want)
			}
		})
	}
}

func TestParseLabelsBadType(t *testing.T) {
	if _, err := ParseCompose([]byte(`{"services":{"a":{"labels":"x"}}}`)); err == nil {
		t.Fatal("want error for string labels")
	}
}

func TestNoBuildOption(t *testing.T) {
	p, root := loadFixture(t, "build_ssh")
	for _, v := range Check(root, p, Options{}) {
		if v.Rule == RuleBuildNotAllowed {
			t.Fatalf("build_not_allowed reported without NoBuild: %+v", v)
		}
	}
	found := false
	for _, v := range Check(root, p, Options{NoBuild: true}) {
		found = found || (v.Rule == RuleBuildNotAllowed && v.Service == "a")
	}
	if !found {
		t.Fatal("NoBuild did not report build_not_allowed")
	}
}

func TestUnsupportedFields(t *testing.T) {
	for name, tt := range map[string]struct {
		model string
		want  string // the key named by the only violation; "" means none
	}{
		"future top-level key": {`{"daemons":{"x":{"a":1}}}`, "daemons"},
		"future service key":   {`{"services":{"a":{"host_exec":["id"]}}}`, "host_exec"},
		"future build key":     {`{"services":{"a":{"build":{"context":"https://x/y","host":true}}}}`, "build.host"},
		"future deploy key":    {`{"services":{"a":{"deploy":{"resources":{"reservations":{"generic_resources":[1]}}}}}}`, "deploy.resources.reservations.generic_resources"},
		"future hook key":      {`{"services":{"a":{"pre_stop":[{"command":["x"]},{"cap_add":["ALL"]}]}}}`, "pre_stop[1].cap_add"},
		"future mount key":     {`{"services":{"a":{"volumes":[{"type":"volume","source":"v","target":"/x","volume":{"driver":"x"}}]}}}`, "volumes[0].volume.driver"},
		"future volume key":    {`{"volumes":{"v":{"driver_config":{"x":1}}}}`, "volumes.v.driver_config"},
		"future network key":   {`{"networks":{"n":{"config_from":"x"}}}`, "networks.n.config_from"},
		"future secret key":    {`{"secrets":{"s":{"driver":"x"}}}`, "secrets.s.driver"},
		"case matters":         {`{"services":{"a":{"Image":"x"}}}`, "Image"},
		"unset values":         {`{"services":{"a":{"x_new":null,"y_new":[],"z_new":{},"s_new":"","b_new":false}}}`, ""},
		"extensions":           {`{"x-top":1,"services":{"a":{"x-any":{"privileged":true}}},"volumes":{"v":{"x-y":1}}}`, ""},
		"pre_start":            {`{"services":{"a":{"pre_start":[{"image":"x","privileged":true}]}}}`, "pre_start"},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := ParseCompose([]byte(tt.model))
			if err != nil {
				t.Fatal(err)
			}
			vs := Check(t.TempDir(), p, Options{})
			if tt.want == "" {
				if len(vs) != 0 {
					t.Fatalf("violations: %+v", vs)
				}
				return
			}
			if len(vs) != 1 || vs[0].Rule != RuleUnsupportedField || !strings.HasPrefix(vs[0].Detail, tt.want+" ") {
				t.Fatalf("violations = %+v, want only %q", vs, tt.want)
			}
		})
	}
}

func TestAllowedNetworks(t *testing.T) {
	opts := Options{AllowedNetworks: []string{"proxy", "host", "bridge"}}
	root := t.TempDir()
	for name, tt := range map[string]struct {
		n    Network
		want []string
	}{
		"listed":                {Network{Name: "proxy", External: true}, nil},
		"not listed":            {Network{Name: "shop_default", External: true}, []string{RuleExternalNetwork}},
		"key is the name":       {Network{External: true}, []string{RuleExternalNetwork}},
		"host even when listed": {Network{Name: "host", External: true}, []string{RuleExternalNetwork}},
		"host without external": {Network{Name: "host"}, []string{RuleExternalNetwork}},
		"own":                   {Network{Name: "app_n", Driver: "bridge"}, nil},
		"private range":         {Network{Ranges: []string{"172.30.0.0/24", "fd00:1::/64"}}, nil},
		"public range":          {Network{Ranges: []string{"1.1.1.0/24"}}, []string{RuleNetworkDriver}},
		"mapped ten":            {Network{Ranges: []string{"::ffff:10.0.0.0/104"}}, []string{RuleNetworkDriver}},
		"whole ten":             {Network{Ranges: []string{"10.0.0.0/8"}}, []string{RuleNetworkDriver}},
		"link-local":            {Network{Ranges: []string{"169.254.169.0/24"}}, []string{RuleNetworkDriver}},
		"ipam plugin":           {Network{IPAMDriver: "x"}, []string{RuleNetworkDriver}},
	} {
		vs := Check(root, &Project{Networks: map[string]*Network{"n": &tt.n}}, opts)
		if got := rulesOf(vs); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
	if got := check(t, Service{NetworkMode: "proxy"}, opts); len(got) != 0 {
		t.Errorf("listed network_mode: %+v", got)
	}
	if got := rulesOf(check(t, Service{NetworkMode: "host"}, opts)); !reflect.DeepEqual(got, []string{RuleNetworkMode}) {
		t.Errorf("host network_mode: %v", got)
	}
}

func TestVolumeDriverOptions(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for name, tt := range map[string]struct {
		opts map[string]string
		bad  bool
	}{
		"none":           {nil, false},
		"size":           {map[string]string{"size": "1g"}, false},
		"tmpfs":          {map[string]string{"type": "tmpfs", "device": "tmpfs", "o": "size=1m"}, false},
		"nfs":            {map[string]string{"type": "nfs", "device": ":/x", "o": "addr=10.0.0.1"}, false},
		"nfs as bind":    {map[string]string{"type": "nfs", "device": "/etc", "o": "addr=10.0.0.1,bind"}, true},
		"nfs host path":  {map[string]string{"type": "nfs", "device": "/etc", "o": "addr=10.0.0.1"}, true},
		"tmpfs as bind":  {map[string]string{"type": "tmpfs", "device": "/etc", "o": "BIND"}, true},
		"bind inside":    {map[string]string{"type": "none", "device": root + "/d", "o": "bind"}, false},
		"bind outside":   {map[string]string{"type": "none", "device": "/etc", "o": "bind"}, true},
		"cifs":           {map[string]string{"type": "cifs", "device": "//h/x", "o": "credentials=/etc/x"}, true},
		"disk":           {map[string]string{"type": "btrfs", "device": "/dev/sda1"}, true},
		"untyped device": {map[string]string{"device": "/dev/sda1"}, true},
		"unknown option": {map[string]string{"mountpoint": "/etc"}, true},
	} {
		vs := Check(root, &Project{Volumes: map[string]*Volume{"v": {DriverOpts: tt.opts}}}, Options{})
		if (len(vs) > 0) != tt.bad {
			t.Errorf("%s: %+v", name, vs)
		}
		for _, v := range vs {
			if v.Rule != RuleVolumeDriverOpts {
				t.Errorf("%s: rule %s", name, v.Rule)
			}
		}
	}
}

func TestBuildCacheAndContexts(t *testing.T) {
	for entry, ok := range map[string]bool{
		"shop/web:cache": true, "type=registry,ref=x/y,mode=max": true, "type=inline": true, "ref=x,type=registry": true,
		"type=local,src=/x": false, "TYPE=LOCAL,dest=/x": false, ` "type"="local",dest=/x`: false,
		"type=registry,\ttype=local,src=/x": false, "type=registry,\n\"type=local\"": false, "type=registry,src=/x": false, "a,b": false,
		"src=/x": false, "type=registry,type=local,src=/x": false, "type=gha": false, "type=s3,bucket=b": false,
	} {
		if safeCache(entry) != ok {
			t.Errorf("safeCache(%q) = %v", entry, !ok)
		}
	}
	for ctx, remote := range map[string]bool{
		"https://github.com/a/b.git": true, "docker-image://alpine": true, "git@github.com:a/b": true,
		"oci-layout:///var/x": false, "file:///etc": false, "/etc": false, "local://x": false,
	} {
		if isRemoteContext(ctx) != remote {
			t.Errorf("isRemoteContext(%q) = %v", ctx, !remote)
		}
	}
}

func TestNestedBinds(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for _, d := range []string{"data/sub", "conf"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("data/sub", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	bind := func(src string, ro bool) Mount {
		return Mount{Type: "bind", Source: filepath.Join(root, src), Target: "/x", ReadOnly: ro}
	}
	for name, tt := range map[string]struct {
		a, b    []Mount
		volumes map[string]*Volume
		bad     int
	}{
		"apart":                  {a: []Mount{bind("data", false)}, b: []Mount{bind("conf", true)}},
		"same directory twice":   {a: []Mount{bind("data", false)}, b: []Mount{bind("data", false)}},
		"outer read-only":        {a: []Mount{bind(".", true)}, b: []Mount{bind("conf", true)}},
		"whole project alone":    {a: []Mount{bind(".", false)}},
		"inside the project":     {a: []Mount{bind(".", false)}, b: []Mount{bind("conf", true)}, bad: 1},
		"same service":           {a: []Mount{bind(".", false), bind("conf", false)}, bad: 1},
		"missing path":           {a: []Mount{bind("data", false)}, b: []Mount{bind("data/new", false)}, bad: 1},
		"through a symlink":      {a: []Mount{bind("data", false)}, b: []Mount{bind("alias", false)}, bad: 1},
		"prefix is not a parent": {a: []Mount{bind("data", false)}, b: []Mount{bind("database", false)}},
		"volume device inside":   {a: []Mount{bind("data", false)}, volumes: map[string]*Volume{"v": {DriverOpts: map[string]string{"type": "none", "o": "bind", "device": filepath.Join(root, "data/sub")}}}, bad: 1},
	} {
		p := &Project{Services: map[string]*Service{"a": {Name: "a", Volumes: tt.a}, "b": {Name: "b", Volumes: tt.b}}, Volumes: tt.volumes}
		vs := Check(root, p, Options{})
		if len(vs) != tt.bad {
			t.Errorf("%s: %+v, want %d", name, vs, tt.bad)
		}
		for _, v := range vs {
			if v.Rule != RuleNestedBind {
				t.Errorf("%s: rule %s", name, v.Rule)
			}
		}
	}
}

func TestLoggingOptions(t *testing.T) {
	for name, tt := range map[string]struct {
		driver string
		opts   map[string]string
		bad    bool
	}{
		"remote syslog":     {"syslog", map[string]string{"syslog-address": "tcp://10.0.0.5:514", "tag": "x"}, false},
		"unix socket":       {"fluentd", map[string]string{"fluentd-address": "unix:///run/x"}, true},
		"relative key file": {"syslog", map[string]string{"syslog-tls-key": "etc/ssl/key.pem"}, true},
		"splunk ca":         {"splunk", map[string]string{"splunk-capath": "etc/x"}, true},
		"cloud driver":      {"gcplogs", nil, true},
	} {
		if vs := check(t, Service{LogDriver: tt.driver, LogOptions: tt.opts}, Options{}); (len(vs) > 0) != tt.bad {
			t.Errorf("%s: %+v", name, vs)
		}
	}
}
