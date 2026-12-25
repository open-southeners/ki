package policy

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Check evaluates p against the policy for a project living in projectRoot and
// returns every violation, sorted by service, rule and detail. An empty result
// means the project is allowed. projectRoot is resolved (symlinks included)
// before any containment test.
func Check(projectRoot string, p *Project, opts Options) []Violation {
	c := &checker{opts: opts, p: p}
	if p == nil {
		return []Violation{{Rule: RuleUnparseable, Detail: "no project model"}}
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err == nil {
		c.root, err = resolvePath(absRoot)
	}
	if err != nil || projectRoot == "" {
		c.add("", RuleProjectRoot, fmt.Sprintf("cannot resolve project root %q: %v", projectRoot, err))
		return c.sorted()
	}
	c.allowed = map[string]bool{}
	caps := opts.AllowedCapabilities
	if caps == nil {
		caps = DefaultAllowedCapabilities
	}
	for _, cp := range caps {
		if n := normCap(cp); n != "ALL" {
			c.allowed[n] = true
		}
	}

	for _, k := range p.Unsupported {
		c.add("", RuleUnsupportedField, fmt.Sprintf("%s is not supported", k))
	}
	for _, name := range sortedKeys(p.Services) {
		if s := p.Services[name]; s != nil {
			c.service(name, s)
		}
	}
	for _, name := range sortedKeys(p.Networks) {
		c.network(name, p.Networks[name])
	}
	for _, name := range sortedKeys(p.Volumes) {
		c.volume(name, p.Volumes[name])
	}
	for _, name := range sortedKeys(p.Configs) {
		if f := p.Configs[name]; f != nil && f.File != "" {
			c.contained("", RuleConfigFile, fmt.Sprintf("config %q file", name), f.File)
		}
	}
	for _, name := range sortedKeys(p.Secrets) {
		if f := p.Secrets[name]; f != nil && f.File != "" {
			c.contained("", RuleSecretFile, fmt.Sprintf("secret %q file", name), f.File)
		}
	}
	c.nestedBinds()
	return c.sorted()
}

type checker struct {
	opts    Options
	p       *Project
	root    string
	allowed map[string]bool
	out     []Violation
}

func (c *checker) add(service, rule, detail string) {
	c.out = append(c.out, Violation{Service: service, Rule: rule, Detail: detail})
}

func (c *checker) sorted() []Violation {
	Sort(c.out)
	return c.out
}

// Sort orders violations by service, rule and detail.
func Sort(vs []Violation) {
	sort.SliceStable(vs, func(i, j int) bool {
		a, b := vs[i], vs[j]
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		return a.Detail < b.Detail
	})
}

func (c *checker) service(name string, s *Service) {
	for _, k := range s.Unsupported {
		c.add(name, RuleUnsupportedField, fmt.Sprintf("%s is not supported", k))
	}
	if s.UseAPISocket {
		c.add(name, RuleDockerSocket, "use_api_socket exposes the container engine socket")
	}
	if s.PrivilegedHook {
		c.add(name, RuleHookPrivileged, "privileged post_start and pre_stop hooks are not allowed")
	}
	c.logging(name, s)
	if s.Privileged {
		c.add(name, RulePrivileged, "privileged mode is not allowed")
	}
	c.nsMode(name, RuleNetworkMode, "network_mode", s.NetworkMode, "host")
	switch m := strings.TrimSpace(s.NetworkMode); strings.ToLower(m) {
	case "", "none", "bridge", "default", "host":
	default:
		if !strings.Contains(m, ":") && !slices.Contains(c.opts.AllowedNetworks, m) {
			c.add(name, RuleNetworkMode, fmt.Sprintf("network_mode: %s joins a network outside the project", m))
		}
	}
	c.nsMode(name, RulePid, "pid", s.Pid, "host")
	c.nsMode(name, RuleIpc, "ipc", s.Ipc, "host")
	if strings.EqualFold(strings.TrimSpace(s.Uts), "host") {
		c.add(name, RuleUts, "uts: host is not allowed")
	}
	if strings.EqualFold(strings.TrimSpace(s.UsernsMode), "host") {
		c.add(name, RuleUsernsMode, "userns_mode: host is not allowed")
	}
	if strings.EqualFold(strings.TrimSpace(s.Cgroup), "host") {
		c.add(name, RuleCgroup, "cgroup: host is not allowed")
	}
	for _, cp := range s.CapAdd {
		n := normCap(cp)
		switch {
		case n == "ALL":
			c.add(name, RuleCapAdd, "cap_add ALL is not allowed")
		case !c.allowed[n]:
			c.add(name, RuleCapAdd, fmt.Sprintf("capability %s is not allowed", n))
		}
	}
	for i := 0; i < s.Gpus; i++ {
		c.add(name, RuleDevices, "gpus reservation is not allowed")
	}
	for i := 0; i < s.DeployDevices; i++ {
		c.add(name, RuleDevices, "deploy.resources.reservations.devices is not allowed")
	}
	for _, d := range s.Devices {
		c.add(name, RuleDevices, fmt.Sprintf("device %q is not allowed", d))
	}
	for _, r := range s.DeviceCgroupRules {
		c.add(name, RuleDeviceCgroupRules, fmt.Sprintf("device cgroup rule %q is not allowed", r))
	}
	for _, o := range s.SecurityOpt {
		if unsafeSecurityOpt(o) {
			c.add(name, RuleSecurityOpt, fmt.Sprintf("security_opt %q is not allowed", o))
		}
	}
	if s.CgroupParent != "" {
		c.add(name, RuleCgroupParent, fmt.Sprintf("cgroup_parent %q is not allowed", s.CgroupParent))
	}
	for _, v := range s.VolumesFrom {
		c.add(name, RuleVolumesFrom, fmt.Sprintf("volumes_from %q is not allowed", v))
	}
	if s.Provider {
		c.add(name, RuleProvider, "provider services are not allowed")
	}
	if rt := strings.TrimSpace(s.Runtime); rt != "" && rt != "runc" {
		c.add(name, RuleRuntime, fmt.Sprintf("runtime %q is not allowed", s.Runtime))
	}
	for _, k := range sortedKeys(s.Labels) {
		if reservedLabel(k) {
			c.add(name, RuleReservedLabel, fmt.Sprintf("label %q is reserved", k))
		}
	}
	for _, k := range sortedKeys(s.Sysctls) {
		if !strings.HasPrefix(k, "net.") {
			c.add(name, RuleSysctls, fmt.Sprintf("sysctl %q is not allowed (only net.* is)", k))
		}
	}
	for _, m := range s.Volumes {
		c.mount(name, m)
	}
	if s.Build != nil && c.opts.NoBuild {
		c.add(name, RuleBuildNotAllowed, "compose projects cannot build: service has a build section")
	} else if s.Build != nil {
		c.buildContext(name, "build.context", s.Build.Context)
		c.dockerfile(name, s.Build)
		c.build(name, s.Build)
		for _, k := range s.Build.SSH {
			c.add(name, RuleBuildSSH, fmt.Sprintf("build.ssh %q forwards the host SSH agent", k))
		}
		for _, k := range sortedKeys(s.Build.AdditionalContexts) {
			c.buildContext(name, fmt.Sprintf("build.additional_contexts.%s", k), s.Build.AdditionalContexts[k])
		}
	}
	for _, f := range s.EnvFiles {
		c.contained(name, RuleEnvFile, "env_file", f)
	}
}

// nsMode checks a namespace-sharing mode. Values in bad (case-insensitive) and
// container:/ns: references are rejected; service:<svc> must name a service of
// this project. Anything else passes.
func (c *checker) nsMode(service, rule, field, v string, bad ...string) {
	l := strings.ToLower(strings.TrimSpace(v))
	if l == "" {
		return
	}
	for _, b := range bad {
		if l == b {
			c.add(service, rule, fmt.Sprintf("%s: %s is not allowed", field, v))
			return
		}
	}
	switch {
	case strings.HasPrefix(l, "container:"), strings.HasPrefix(l, "ns:"):
		c.add(service, rule, fmt.Sprintf("%s: %s joins a namespace outside the project", field, v))
	case strings.HasPrefix(l, "service:"):
		ref := strings.TrimSpace(v[len("service:"):])
		if _, ok := c.p.Services[ref]; !ok {
			c.add(service, rule, fmt.Sprintf("%s: %s references a service outside the project", field, v))
		}
	}
}

func (c *checker) mount(service string, m Mount) {
	switch m.Type {
	case "tmpfs", "image", "npipe":
		return
	case "volume":
		// Named and anonymous volumes are managed by the engine; see volume().
		// A volume "source" that is a path is a host path in disguise.
		if !strings.Contains(m.Source, "/") {
			return
		}
	case "bind":
		if m.Source == "" {
			c.add(service, RuleUnparseable, fmt.Sprintf("bind mount to %q has no source", m.Target))
			return
		}
	default:
		c.add(service, RuleUnparseable, fmt.Sprintf("unknown mount type %q for %q", m.Type, m.Target))
		return
	}
	switch strings.ToLower(m.Propagation) {
	case "", "private", "rprivate", "slave", "rslave":
	default:
		c.add(service, RuleBindMount, fmt.Sprintf("bind propagation %q carries mounts back to the host", m.Propagation))
	}
	src := m.Source
	if !filepath.IsAbs(src) {
		c.add(service, RuleBindMount, fmt.Sprintf("bind source %q is not an absolute path", src))
		return
	}
	clean := filepath.Clean(src)
	real, err := resolvePath(clean)
	if err != nil {
		c.add(service, RuleBindMount, fmt.Sprintf("bind source %q cannot be resolved: %v", src, err))
		real = ""
	} else if !within(c.root, real) {
		c.add(service, RuleBindMount, fmt.Sprintf("bind source %q resolves to %q outside the project root", src, real))
	}
	if touchesEngineSocketVia(clean, real) {
		c.add(service, RuleDockerSocket, fmt.Sprintf("mount of %q exposes the container engine socket", src))
	}
}

func (c *checker) volume(name string, v *Volume) {
	if v == nil {
		return
	}
	if v.External {
		c.add("", RuleExternalVolume, fmt.Sprintf("volume %q is external; it may hold another project's data", name))
		return
	}
	if v.Driver != "" && v.Driver != "local" {
		c.add("", RuleVolumeDriverOpts, fmt.Sprintf("volume %q uses driver %q; only the local driver is allowed", name, v.Driver))
		return
	}
	if len(v.DriverOpts) == 0 {
		return
	}
	bad := func(format string, args ...any) {
		c.add("", RuleVolumeDriverOpts, fmt.Sprintf("volume %q ", name)+fmt.Sprintf(format, args...))
	}
	for _, k := range sortedKeys(v.DriverOpts) {
		if k != "type" && k != "o" && k != "device" && k != "size" {
			bad("uses the driver option %q", k)
		}
	}
	typ := strings.ToLower(strings.TrimSpace(v.DriverOpts["type"]))
	dev := v.DriverOpts["device"]
	if isBindVolume(v) {
		if dev == "" {
			bad("is a bind volume without a device")
			return
		}
		c.contained("", RuleVolumeDriverOpts, fmt.Sprintf("volume %q device", name), dev)
		r, _ := resolvePath(dev)
		if filepath.IsAbs(dev) && touchesEngineSocketVia(dev, r) {
			c.add("", RuleDockerSocket, fmt.Sprintf("volume %q device exposes the container engine socket", name))
		}
		return
	}
	switch typ {
	case "tmpfs":
	case "nfs", "nfs4":
		if !strings.HasPrefix(dev, ":") {
			bad("has an NFS device %q that does not start with \":\"", dev)
		}
	case "":
		if dev != "" || v.DriverOpts["o"] != "" {
			bad("sets mount options without a type")
		}
	default:
		bad("mounts a %q filesystem; only tmpfs, nfs and binds inside the project are allowed", typ)
	}
}

// isBindVolume reports whether a local volume is a bind mount in disguise.
func isBindVolume(v *Volume) bool {
	switch strings.ToLower(strings.TrimSpace(v.DriverOpts["type"])) {
	case "none", "bind":
		return true
	}
	for _, f := range strings.Split(strings.ToLower(v.DriverOpts["o"]), ",") {
		if f = strings.TrimSpace(f); f == "bind" || f == "rbind" {
			return true
		}
	}
	return false
}

// engineNetworks exist on every Docker host and belong to no project.
var engineNetworks = map[string]bool{"host": true, "bridge": true, "none": true, "default": true, "ingress": true, "docker_gwbridge": true}

// bridgeOptions are the bridge driver options that only tune the project's own
// network.
var bridgeOptions = map[string]bool{
	"com.docker.network.bridge.enable_icc":           true,
	"com.docker.network.bridge.enable_ip_masquerade": true,
	"com.docker.network.bridge.host_binding_ipv4":    true,
	"com.docker.network.container_iface_prefix":      true,
	"com.docker.network.driver.mtu":                  true,
	"com.docker.network.enable_ipv4":                 true,
	"com.docker.network.enable_ipv6":                 true,
}

func (c *checker) network(key string, n *Network) {
	if n == nil {
		return
	}
	name := n.Name
	if name == "" {
		name = key
	}
	switch {
	case (n.External || n.Name != "") && engineNetworks[strings.ToLower(name)]:
		c.add("", RuleExternalNetwork, fmt.Sprintf("network %q is the engine's own %q network", key, name))
		return
	case n.External && !slices.Contains(c.opts.AllowedNetworks, name):
		c.add("", RuleExternalNetwork, fmt.Sprintf("network %q is external; an operator must list %q in deploys.allowed_networks", key, name))
		return
	case n.External:
		return // already exists: its driver settings are the operator's
	}
	if n.Driver != "" && n.Driver != "bridge" {
		c.add("", RuleNetworkDriver, fmt.Sprintf("network %q uses driver %q; only bridge is allowed", key, n.Driver))
	}
	if n.IPAMDriver != "" && n.IPAMDriver != "default" {
		c.add("", RuleNetworkDriver, fmt.Sprintf("network %q uses the IPAM driver %q", key, n.IPAMDriver))
	}
	for _, r := range n.Ranges {
		if !privateRange(r) {
			c.add("", RuleNetworkDriver, fmt.Sprintf("network %q uses the address range %q; use a private one, /16 or smaller for IPv4", key, r))
		}
	}
	for _, k := range sortedKeys(n.DriverOpts) {
		if !bridgeOptions[k] {
			c.add("", RuleNetworkDriver, fmt.Sprintf("network %q uses the driver option %q", key, k))
		}
	}
}

// privateRange reports whether r is a private address range small enough not
// to take over the host's routes: the engine routes the whole subnet to the
// project's bridge.
func privateRange(r string) bool {
	p, err := netip.ParsePrefix(r)
	if err != nil || p.Addr().Is4In6() || !p.Masked().Addr().IsPrivate() {
		return false
	}
	if p.Addr().Is4() {
		return p.Bits() >= 16
	}
	return p.Bits() >= 48
}

// logDrivers are the log drivers that need nothing from the host but the
// address given in their options.
var logDrivers = map[string]bool{
	"": true, "none": true, "json-file": true, "local": true, "journald": true,
	"syslog": true, "gelf": true, "fluentd": true, "splunk": true,
}

// logFileOptions name files the engine reads as root, relative ones included.
var logFileOptions = map[string]bool{
	"syslog-tls-ca-cert": true, "syslog-tls-cert": true, "syslog-tls-key": true, "splunk-capath": true,
}

func (c *checker) logging(service string, s *Service) {
	if !logDrivers[s.LogDriver] {
		c.add(service, RuleLogging, fmt.Sprintf("log driver %q is not allowed", s.LogDriver))
	}
	for _, k := range sortedKeys(s.LogOptions) {
		v := strings.ToLower(strings.TrimSpace(s.LogOptions[k]))
		if logFileOptions[strings.ToLower(k)] || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "unix") || strings.HasPrefix(v, "file:") {
			c.add(service, RuleLogging, fmt.Sprintf("logging option %q names a host path or socket", k))
		}
	}
}

func (c *checker) build(service string, b *Build) {
	if b.Privileged {
		c.add(service, RuleBuildHostAccess, "build.privileged is not allowed")
	}
	for _, e := range b.Entitlements {
		c.add(service, RuleBuildHostAccess, fmt.Sprintf("build.entitlements %q is not allowed", e))
	}
	switch strings.ToLower(strings.TrimSpace(b.Network)) {
	case "", "default", "none":
	default:
		c.add(service, RuleBuildHostAccess, fmt.Sprintf("build.network: %s is not allowed", b.Network))
	}
	for _, e := range b.Cache {
		if !safeCache(e) {
			c.add(service, RuleBuildCache, fmt.Sprintf("build cache %q is not an image, registry or inline cache", e))
		}
	}
}

// cacheKeys are the fields allowed in a registry or inline cache entry. None
// of them names a path.
var cacheKeys = map[string]bool{
	"type": true, "ref": true, "mode": true, "compression": true, "compression-level": true,
	"force-compression": true, "oci-mediatypes": true, "image-manifest": true, "ignore-error": true,
}

// safeCache accepts a cache entry that is an image reference or a list of
// known key=value fields of type registry or inline. buildx reads entries as
// CSV and trims them, so anything that could be read in two ways (quotes,
// whitespace, repeated types) is refused.
func safeCache(entry string) bool {
	for _, r := range entry {
		if r <= ' ' || r > '~' || r == '"' {
			return false
		}
	}
	if !strings.Contains(entry, "=") {
		return !strings.Contains(entry, ",")
	}
	types := 0
	for _, f := range strings.Split(entry, ",") {
		k, v, _ := strings.Cut(f, "=")
		if !cacheKeys[k] {
			return false
		}
		if k == "type" {
			if types++; v != "registry" && v != "inline" {
				return false
			}
		}
	}
	return types == 1
}

// nestedBinds reports host paths a container of the project could replace
// before the engine mounts them again (see [RuleNestedBind]).
func (c *checker) nestedBinds() {
	type use struct{ service, what, path string }
	var uses []use
	var writable []string
	for _, name := range sortedKeys(c.p.Services) {
		s := c.p.Services[name]
		if s == nil {
			continue
		}
		for _, m := range s.Volumes {
			if (m.Type != "bind" && m.Type != "volume") || !filepath.IsAbs(m.Source) {
				continue
			}
			uses = append(uses, use{name, "bind source", filepath.Clean(m.Source)})
			if real, err := resolvePath(m.Source); err == nil && !m.ReadOnly {
				writable = append(writable, real)
			}
		}
	}
	for _, name := range sortedKeys(c.p.Volumes) {
		v := c.p.Volumes[name]
		if v == nil || !isBindVolume(v) || !filepath.IsAbs(v.DriverOpts["device"]) {
			continue
		}
		dev := v.DriverOpts["device"]
		uses = append(uses, use{"", fmt.Sprintf("volume %q device", name), filepath.Clean(dev)})
		if real, err := resolvePath(dev); err == nil {
			writable = append(writable, real)
		}
	}
	for _, sec := range []struct {
		what  string
		files map[string]*File
	}{{"config", c.p.Configs}, {"secret", c.p.Secrets}} {
		for _, name := range sortedKeys(sec.files) {
			if f := sec.files[name]; f != nil && filepath.IsAbs(f.File) {
				uses = append(uses, use{"", fmt.Sprintf("%s %q file", sec.what, name), filepath.Clean(f.File)})
			}
		}
	}
	for _, u := range uses {
		// The path as written matters, not where it leads: replacing any
		// component below the writable directory redirects it.
		for _, w := range writable {
			if c.replaceable(w, u.path) {
				c.add(u.service, RuleNestedBind, fmt.Sprintf("%s %q is inside %q, which the project mounts writable; mount that directory read-only or keep the two apart", u.what, u.path, w))
				break
			}
		}
	}
}

// replaceable reports whether path, or a symlink on the way to it, lies
// strictly below the resolved directory dir.
func (c *checker) replaceable(dir, path string) bool {
	paths := symlinkTrail(path)
	if real, err := resolvePath(path); err == nil {
		paths = append(paths, real)
	}
	// The project root may itself be reached through a symlink.
	if real, err := resolvePath(filepath.Dir(path)); err == nil {
		paths = append(paths, filepath.Join(real, filepath.Base(path)))
	}
	for _, p := range paths {
		if p != dir && within(dir, p) {
			return true
		}
	}
	return false
}

func (c *checker) buildContext(service, what, ctx string) {
	if ctx == "" || isRemoteContext(ctx) {
		return
	}
	c.contained(service, RuleBuildContext, what, ctx)
}

// dockerfile checks that a local build's Dockerfile (relative paths are
// relative to the context) lies inside the project root.
func (c *checker) dockerfile(service string, b *Build) {
	if b.Dockerfile == "" || b.Context == "" || isRemoteContext(b.Context) {
		return
	}
	df := b.Dockerfile
	if !filepath.IsAbs(df) {
		if !filepath.IsAbs(b.Context) {
			c.add(service, RuleBuildContext, fmt.Sprintf("build.dockerfile %q has a relative context", df))
			return
		}
		df = filepath.Join(b.Context, df)
	}
	c.contained(service, RuleBuildContext, "build.dockerfile", df)
}

// contained reports a violation of rule unless path is an absolute path that
// resolves inside the project root.
func (c *checker) contained(service, rule, what, path string) {
	if !filepath.IsAbs(path) {
		c.add(service, rule, fmt.Sprintf("%s %q is not an absolute path", what, path))
		return
	}
	real, err := resolvePath(path)
	if err != nil {
		c.add(service, rule, fmt.Sprintf("%s %q cannot be resolved: %v", what, path, err))
		return
	}
	if !within(c.root, real) {
		c.add(service, rule, fmt.Sprintf("%s %q resolves to %q outside the project root", what, path, real))
	}
}

func normCap(s string) string {
	return strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "CAP_")
}

// unsafeSecurityOpt reports every option but the ones that can only keep or
// tighten the engine's default confinement. Both the key=value and legacy
// key:value spellings are recognised.
func unsafeSecurityOpt(o string) bool {
	n := strings.ToLower(strings.Join(strings.Fields(o), ""))
	if !strings.Contains(n, "=") {
		n = strings.Replace(n, ":", "=", 1)
	}
	switch n {
	case "no-new-privileges", "no-new-privileges=true", "seccomp=builtin", "apparmor=docker-default":
		return false
	}
	return !strings.HasPrefix(n, "label=level:")
}

// allowedKiLabels are the only `ki.` labels a project may set.
var allowedKiLabels = map[string]bool{
	"ki.expose.port": true, "ki.expose.domains": true, "ki.expose.path": true,
}

// reservedLabel reports whether a service label key is in a namespace the
// agent owns. The prefixes match case-insensitively (and ignoring surrounding
// space), so `Traefik.x` and `KI.foo` are reserved; the allowed ki.expose.*
// keys must match exactly.
func reservedLabel(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if strings.HasPrefix(k, "traefik.") {
		return true
	}
	return strings.HasPrefix(k, "ki.") && !allowedKiLabels[key]
}
