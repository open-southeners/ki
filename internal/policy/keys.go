package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The key sets below are every Compose key the policy knows. A key outside
// them is a violation ([RuleUnsupportedField]), so a Compose release that adds
// a way to reach the host stays blocked until someone has looked at it.
// Before adding a key, make sure it is harmless or that [Check] inspects it.

func keySet(names string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}

var (
	projectKeys = keySet(`name version services networks volumes configs secrets`)

	// Left out on purpose:
	//   use_api_socket   mounts the engine socket (reported as docker_socket)
	//   pre_start        init containers: a second, unchecked service definition
	//   models           starts Docker Model Runner through a host-side plugin
	//   annotations      switches features of OCI runtimes
	//   external_links   links to containers of other projects
	//   volume_driver    volume plugin for the service's volumes
	//   credential_spec, isolation   Windows only
	serviceKeys = keySet(`
		attach blkio_config build cap_add cap_drop cgroup cgroup_parent command
		configs container_name cpu_count cpu_percent cpu_period cpu_quota
		cpu_rt_period cpu_rt_runtime cpu_shares cpus cpuset depends_on deploy
		develop device_cgroup_rules devices dns dns_opt dns_search domainname
		entrypoint env_file environment expose extra_hosts gpus group_add
		healthcheck hostname image init ipc label_file labels links logging
		mac_address mem_limit mem_reservation mem_swappiness memswap_limit
		network_mode networks oom_kill_disable oom_score_adj pid pids_limit
		platform ports post_start pre_stop privileged profiles provider
		pull_policy read_only restart runtime scale secrets security_opt shm_size
		stdin_open stop_grace_period stop_signal storage_opt sysctls tmpfs tty
		ulimits use_api_socket user userns_mode uts volumes volumes_from
		working_dir`)

	buildKeys = keySet(`
		additional_contexts args cache_from cache_to context dockerfile
		dockerfile_inline entitlements extra_hosts labels network no_cache
		no_cache_filter platforms privileged provenance pull sbom secrets
		shm_size ssh tags target ulimits`)

	deployKeys       = keySet(`endpoint_mode labels mode placement replicas resources restart_policy rollback_config update_config`)
	resourcesKeys    = keySet(`limits reservations`)
	limitsKeys       = keySet(`cpus memory pids`)
	reservationsKeys = keySet(`cpus memory devices`)
	hookKeys         = keySet(`command environment privileged user working_dir`)
	loggingKeys      = keySet(`driver options`)

	mountKeys       = keySet(`bind consistency image read_only source target tmpfs type volume`)
	mountBindKeys   = keySet(`create_host_path propagation recursive selinux`)
	mountVolumeKeys = keySet(`labels nocopy subpath`)
	mountTmpfsKeys  = keySet(`mode size`)
	mountImageKeys  = keySet(`subpath`)

	volumeKeys     = keySet(`driver driver_opts external labels name`)
	networkKeys    = keySet(`attachable driver driver_opts enable_ipv4 enable_ipv6 external internal ipam labels name`)
	ipamKeys       = keySet(`config driver`)
	ipamConfigKeys = keySet(`aux_addresses gateway ip_range subnet`)
	fileKeys       = keySet(`content environment external file labels name`)
)

// unsupported returns the keys of the JSON object b that carry a value but are
// not in known, prefixed with path. Extension keys (x-...) are ignored, as
// Compose does. A b that is not an object has none: its type is checked where
// it is decoded.
func unsupported(path string, b []byte, known map[string]bool) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	var out []string
	for _, k := range sortedKeys(m) {
		if known[k] || strings.HasPrefix(k, "x-") || isUnset(m[k]) {
			continue
		}
		out = append(out, path+k)
	}
	return out
}

// isUnset reports whether a value is one Compose prints for a key nobody set.
func isUnset(v json.RawMessage) bool {
	switch string(bytes.Join(bytes.Fields(v), nil)) {
	case "null", `""`, "[]", "{}", "false":
		return true
	}
	return false
}

// object decodes b[key] of the object b; it is nil when absent.
func object(b []byte, key string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m[key]
}

// unsupportedInService collects the unknown keys of a service, including those
// of its nested sections.
func unsupportedInService(b []byte) []string {
	out := unsupported("", b, serviceKeys)
	out = append(out, unsupported("build.", object(b, "build"), buildKeys)...)
	out = append(out, unsupported("logging.", object(b, "logging"), loggingKeys)...)

	deploy := object(b, "deploy")
	res := object(deploy, "resources")
	out = append(out, unsupported("deploy.", deploy, deployKeys)...)
	out = append(out, unsupported("deploy.resources.", res, resourcesKeys)...)
	out = append(out, unsupported("deploy.resources.limits.", object(res, "limits"), limitsKeys)...)
	out = append(out, unsupported("deploy.resources.reservations.", object(res, "reservations"), reservationsKeys)...)

	for _, key := range []string{"post_start", "pre_stop"} {
		var hooks []json.RawMessage
		_ = json.Unmarshal(object(b, key), &hooks) // its type is checked by rawService
		for i, h := range hooks {
			out = append(out, unsupported(fmt.Sprintf("%s[%d].", key, i), h, hookKeys)...)
		}
	}

	var mounts []json.RawMessage
	_ = json.Unmarshal(object(b, "volumes"), &mounts)
	for i, m := range mounts {
		p := fmt.Sprintf("volumes[%d].", i)
		out = append(out, unsupported(p, m, mountKeys)...)
		out = append(out, unsupported(p+"bind.", object(m, "bind"), mountBindKeys)...)
		out = append(out, unsupported(p+"volume.", object(m, "volume"), mountVolumeKeys)...)
		out = append(out, unsupported(p+"tmpfs.", object(m, "tmpfs"), mountTmpfsKeys)...)
		out = append(out, unsupported(p+"image.", object(m, "image"), mountImageKeys)...)
	}
	return out
}
