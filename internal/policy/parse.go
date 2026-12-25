package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ParseCompose decodes the JSON printed by `docker compose config --format
// json`. A known field with an unexpected type is an error, and unknown fields
// are recorded in the Unsupported lists, so that nothing the policy does not
// understand can pass silently.
func ParseCompose(b []byte) (*Project, error) {
	var raw struct {
		Name     string                     `json:"name"`
		Services map[string]json.RawMessage `json:"services"`
		Networks map[string]json.RawMessage `json:"networks"`
		Volumes  map[string]json.RawMessage `json:"volumes"`
		Configs  map[string]json.RawMessage `json:"configs"`
		Secrets  map[string]json.RawMessage `json:"secrets"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var whole json.RawMessage
	if err := dec.Decode(&whole); err != nil {
		return nil, fmt.Errorf("policy: parse compose model: %w", err)
	}
	if dec.More() {
		return nil, errors.New("policy: parse compose model: trailing data")
	}
	if err := json.Unmarshal(whole, &raw); err != nil {
		return nil, fmt.Errorf("policy: parse compose model: %w", err)
	}
	p := &Project{
		Name:     raw.Name,
		Services: make(map[string]*Service, len(raw.Services)),
		Networks: map[string]*Network{},
		Volumes:  map[string]*Volume{},
		Configs:  map[string]*File{},
		Secrets:  map[string]*File{},

		Unsupported: unsupported("", whole, projectKeys),
	}
	for name, msg := range raw.Services {
		var rs rawService
		if err := json.Unmarshal(msg, &rs); err != nil {
			return nil, fmt.Errorf("policy: service %q: %w", name, err)
		}
		p.Services[name] = rs.toService(name)
		p.Services[name].Unsupported = unsupportedInService(msg)
	}
	for n, msg := range raw.Networks {
		var r rawNetwork
		if err := json.Unmarshal(msg, &r); err != nil {
			return nil, fmt.Errorf("policy: network %q: %w", n, err)
		}
		where := "networks." + n + "."
		p.Networks[n] = &Network{Name: r.Name, Driver: r.Driver, DriverOpts: r.DriverOpts.m,
			External: r.External.v, IPAMDriver: r.Ipam.Driver}
		for _, cfg := range r.Ipam.Config {
			for _, v := range []string{cfg.Subnet, cfg.IPRange} {
				if v != "" {
					p.Networks[n].Ranges = append(p.Networks[n].Ranges, v)
				}
			}
		}
		var configs []json.RawMessage
		_ = json.Unmarshal(object(object(msg, "ipam"), "config"), &configs)
		for i, cfg := range configs {
			p.Unsupported = append(p.Unsupported, unsupported(fmt.Sprintf("%sipam.config[%d].", where, i), cfg, ipamConfigKeys)...)
		}
		p.Unsupported = append(p.Unsupported, unsupported(where, msg, networkKeys)...)
		p.Unsupported = append(p.Unsupported, unsupported(where+"ipam.", object(msg, "ipam"), ipamKeys)...)
	}
	for n, msg := range raw.Volumes {
		var r rawVolume
		if err := json.Unmarshal(msg, &r); err != nil {
			return nil, fmt.Errorf("policy: volume %q: %w", n, err)
		}
		p.Volumes[n] = &Volume{Name: r.Name, Driver: r.Driver, DriverOpts: r.DriverOpts, External: r.External.v}
		p.Unsupported = append(p.Unsupported, unsupported("volumes."+n+".", msg, volumeKeys)...)
	}
	for _, sec := range []struct {
		key string
		in  map[string]json.RawMessage
		out map[string]*File
	}{{"configs", raw.Configs, p.Configs}, {"secrets", raw.Secrets, p.Secrets}} {
		for n, msg := range sec.in {
			var r struct {
				File string `json:"file"`
			}
			if err := json.Unmarshal(msg, &r); err != nil {
				return nil, fmt.Errorf("policy: %s %q: %w", sec.key, n, err)
			}
			sec.out[n] = &File{File: r.File}
			p.Unsupported = append(p.Unsupported, unsupported(sec.key+"."+n+".", msg, fileKeys)...)
		}
	}
	return p, nil
}

type rawVolume struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	DriverOpts map[string]string `json:"driver_opts"`
	External   flexBool          `json:"external"`
}

type rawNetwork struct {
	Name       string   `json:"name"`
	Driver     string   `json:"driver"`
	DriverOpts flexKV   `json:"driver_opts"`
	External   flexBool `json:"external"`
	Ipam       struct {
		Driver string `json:"driver"`
		Config []struct {
			Subnet  string `json:"subnet"`
			IPRange string `json:"ip_range"`
		} `json:"config"`
	} `json:"ipam"`
}

type rawService struct {
	Privileged   bool        `json:"privileged"`
	NetworkMode  string      `json:"network_mode"`
	Pid          string      `json:"pid"`
	Ipc          string      `json:"ipc"`
	Uts          string      `json:"uts"`
	UsernsMode   string      `json:"userns_mode"`
	Cgroup       string      `json:"cgroup"`
	CgroupParent string      `json:"cgroup_parent"`
	CapAdd       []string    `json:"cap_add"`
	Devices      []rawDevice `json:"devices"`
	Gpus         presence    `json:"gpus"`
	Deploy       *struct {
		Resources *struct {
			Reservations *struct {
				Devices presence `json:"devices"`
			} `json:"reservations"`
		} `json:"resources"`
	} `json:"deploy"`
	DeviceCgroupRules []string        `json:"device_cgroup_rules"`
	SecurityOpt       []string        `json:"security_opt"`
	VolumesFrom       []string        `json:"volumes_from"`
	Sysctls           flexKV          `json:"sysctls"`
	Volumes           []rawMount      `json:"volumes"`
	Build             *rawBuild       `json:"build"`
	EnvFile           rawEnvFiles     `json:"env_file"`
	Runtime           string          `json:"runtime"`
	Labels            flexKV          `json:"labels"`
	Provider          json.RawMessage `json:"provider"`
	UseAPISocket      bool            `json:"use_api_socket"`
	PostStart         []rawHook       `json:"post_start"`
	PreStop           []rawHook       `json:"pre_stop"`
	Logging           struct {
		Driver  string `json:"driver"`
		Options flexKV `json:"options"`
	} `json:"logging"`
}

type rawHook struct {
	Privileged bool `json:"privileged"`
}

func (r *rawService) toService(name string) *Service {
	s := &Service{
		Name: name, Privileged: r.Privileged, NetworkMode: r.NetworkMode,
		Pid: r.Pid, Ipc: r.Ipc, Uts: r.Uts, UsernsMode: r.UsernsMode,
		Cgroup: r.Cgroup, CgroupParent: r.CgroupParent, CapAdd: r.CapAdd,
		DeviceCgroupRules: r.DeviceCgroupRules, SecurityOpt: r.SecurityOpt,
		VolumesFrom: r.VolumesFrom, Sysctls: r.Sysctls.m, EnvFiles: r.EnvFile.paths,
		Runtime: r.Runtime, Labels: r.Labels.m,
		// Any non-null value counts, even an empty object: the key alone
		// turns the service into a provider.
		Provider: len(r.Provider) > 0 && !bytes.Equal(bytes.TrimSpace(r.Provider), []byte("null")),
	}
	s.UseAPISocket = r.UseAPISocket
	s.LogDriver, s.LogOptions = r.Logging.Driver, r.Logging.Options.m
	for _, h := range append(r.PostStart, r.PreStop...) {
		s.PrivilegedHook = s.PrivilegedHook || h.Privileged
	}
	s.Gpus = int(r.Gpus)
	if r.Deploy != nil && r.Deploy.Resources != nil && r.Deploy.Resources.Reservations != nil {
		s.DeployDevices = int(r.Deploy.Resources.Reservations.Devices)
	}
	for _, d := range r.Devices {
		s.Devices = append(s.Devices, string(d))
	}
	for _, m := range r.Volumes {
		s.Volumes = append(s.Volumes, Mount(m))
	}
	if r.Build != nil {
		s.Build = &Build{Context: r.Build.Context, Dockerfile: r.Build.Dockerfile,
			SSH: sortedKeys(r.Build.SSH.m), AdditionalContexts: r.Build.AdditionalContexts.m,
			Network: r.Build.Network, Privileged: r.Build.Privileged, Entitlements: r.Build.Entitlements,
			Cache: append(append([]string(nil), r.Build.CacheFrom...), r.Build.CacheTo...)}
	}
	return s
}

// presence counts the entries of a list, or 1 for a non-empty string or
// object (compose may emit `gpus: all`-like scalars); null and empty values
// count 0. Any other type is an error.
type presence int

func (p *presence) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch t := v.(type) {
	case nil:
	case []any:
		*p = presence(len(t))
	case string:
		if t != "" {
			*p = 1
		}
	case map[string]any:
		if len(t) > 0 {
			*p = 1
		}
	default:
		return fmt.Errorf("unexpected value %s", b)
	}
	return nil
}

// flexBool accepts a bool or null.
type flexBool struct{ v bool }

func (f *flexBool) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &f.v) }

// rawDevice is a device entry: a short-syntax string or an object with
// source/target. Both reduce to a description string.
type rawDevice string

func (d *rawDevice) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*d = rawDevice(s)
		return nil
	}
	var o struct {
		Source string `json:"source"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return fmt.Errorf("device: want string or object: %w", err)
	}
	*d = rawDevice(o.Source + ":" + o.Target)
	return nil
}

// flexKV accepts a map (values string, number, bool or null) or a list of
// "key=value" strings; used for sysctls and additional_contexts.
type flexKV struct{ m map[string]string }

func (f *flexKV) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	f.m = map[string]string{}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var l []string
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		for _, e := range l {
			k, v, _ := strings.Cut(e, "=")
			f.m[k] = v
		}
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for k, v := range m {
		var s string
		var n json.Number
		var bl bool
		switch {
		case json.Unmarshal(v, &s) == nil:
			f.m[k] = s
		case json.Unmarshal(v, &n) == nil:
			f.m[k] = n.String()
		case json.Unmarshal(v, &bl) == nil:
			f.m[k] = fmt.Sprint(bl)
		case bytes.Equal(bytes.TrimSpace(v), []byte("null")):
			f.m[k] = ""
		default:
			return fmt.Errorf("key %q: unexpected value %s", k, v)
		}
	}
	return nil
}

// rawBuild is a build section: a context string or an object.
type rawBuild struct {
	Context            string   `json:"context"`
	Dockerfile         string   `json:"dockerfile"`
	SSH                flexKV   `json:"ssh"`
	AdditionalContexts flexKV   `json:"additional_contexts"`
	Network            string   `json:"network"`
	Privileged         bool     `json:"privileged"`
	Entitlements       []string `json:"entitlements"`
	CacheFrom          []string `json:"cache_from"`
	CacheTo            []string `json:"cache_to"`
}

func (r *rawBuild) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		r.Context = s
		return nil
	}
	type plain rawBuild // without this method
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return fmt.Errorf("build: want string or object: %w", err)
	}
	return nil
}

// rawEnvFiles is env_file: a string, or a list of strings and
// {path, required} objects.
type rawEnvFiles struct{ paths []string }

func (r *rawEnvFiles) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		r.paths = []string{s}
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(b, &items); err != nil {
		return fmt.Errorf("env_file: want string or list: %w", err)
	}
	for _, it := range items {
		if err := json.Unmarshal(it, &s); err == nil {
			r.paths = append(r.paths, s)
			continue
		}
		var o struct {
			Path *string `json:"path"`
		}
		if err := json.Unmarshal(it, &o); err != nil || o.Path == nil {
			return fmt.Errorf("env_file: unexpected entry %s", it)
		}
		r.paths = append(r.paths, *o.Path)
	}
	return nil
}

// rawMount is a volumes entry, long syntax object or short syntax string.
type rawMount Mount

func (m *rawMount) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*m = rawMount(parseShortMount(s))
		return nil
	}
	var o struct {
		Type     string   `json:"type"`
		Source   string   `json:"source"`
		Target   string   `json:"target"`
		ReadOnly flexBool `json:"read_only"`
		Bind     struct {
			Propagation string `json:"propagation"`
		} `json:"bind"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return fmt.Errorf("volume: want string or object: %w", err)
	}
	*m = rawMount{Type: o.Type, Source: o.Source, Target: o.Target, ReadOnly: o.ReadOnly.v, Propagation: o.Bind.Propagation}
	return nil
}

// parseShortMount converts "src:dst[:opts]" to a Mount. A source that looks
// like a path (absolute, ./, ../, ~) is a bind mount, otherwise a named volume.
func parseShortMount(s string) Mount {
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		return Mount{Type: "volume", Target: parts[0]}
	default:
		m := Mount{Source: parts[0], Target: parts[1]}
		if strings.HasPrefix(m.Source, "/") || strings.HasPrefix(m.Source, ".") || strings.HasPrefix(m.Source, "~") {
			m.Type = "bind"
		} else {
			m.Type = "volume"
		}
		if len(parts) > 2 {
			for _, o := range strings.Split(parts[2], ",") {
				if o == "ro" {
					m.ReadOnly = true
				}
			}
		}
		return m
	}
}

// sortedKeys returns map keys in order, for deterministic iteration.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
