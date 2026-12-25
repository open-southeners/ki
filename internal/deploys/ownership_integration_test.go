package deploys

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/open-southeners/ki/internal/compose"
	"github.com/open-southeners/ki/internal/policy"
	"github.com/open-southeners/ki/internal/runtime/docker"
)

// TestIntegrationForeignResources checks resource owners on the test engine:
// one project's volume and network are refused to another, and a project's own
// (named ones included) are not.
func TestIntegrationForeignResources(t *testing.T) {
	host := os.Getenv("KI_TEST_DOCKER_HOST")
	if host == "" {
		t.Skip("KI_TEST_DOCKER_HOST not set; run via `docker compose --profile test run --rm test`")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI not installed")
	}
	rt, err := docker.New(host)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	suffix := time.Now().Format("150405")
	owner, custom := "ki-own-"+suffix, "ki-custom-"+suffix
	model := []byte(`{"services":{"a":{"image":"busybox:latest","command":["true"],"volumes":[{"type":"volume","source":"data","target":"/d"}]}},
		"networks":{"default":{"name":"` + owner + `_default"}},"volumes":{"data":{"name":"` + custom + `"}}}`)
	labelled, err := compose.Label(model, owner)
	if err != nil {
		t.Fatal(err)
	}
	file := t.TempDir() + "/compose.json"
	if err := os.WriteFile(file, labelled, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rt.PruneProject(context.Background(), owner, true) })
	runner := &compose.Runner{DockerHost: host, Home: t.TempDir()}
	var log bytes.Buffer
	if err := runner.Up(ctx, file, owner, func(_, l string) { log.WriteString(l + "\n") }); err != nil {
		t.Fatalf("up: %v\n%s", err, log.String())
	}

	p, err := policy.ParseCompose(model)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{opts: Options{Runtime: rt}}
	if vs, err := m.foreignResources(ctx, owner, p); err != nil || len(vs) != 0 {
		t.Errorf("own resources: %+v, %v", vs, err)
	}
	vs, err := m.foreignResources(ctx, "ki-other-"+suffix, p)
	if err != nil || len(vs) != 2 {
		t.Fatalf("other project's resources: %+v, %v; want the network and the volume", vs, err)
	}
	for _, v := range vs {
		if v.Rule != policy.RuleForeignResource {
			t.Errorf("rule = %s", v.Rule)
		}
	}
}
