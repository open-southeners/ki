package deploys

import (
	"context"
	"errors"
	"fmt"

	"github.com/open-southeners/ki/internal/policy"
	"github.com/open-southeners/ki/internal/runtime"
)

// composeProjectLabel is what Compose puts on the networks and volumes it
// creates.
const composeProjectLabel = "com.docker.compose.project"

// foreignResources reports the networks and volumes of the model that already
// exist but were not created for slug. A `name:` can point at any resource of
// the engine, and Compose would use another project's with only a warning.
func (m *Manager) foreignResources(ctx context.Context, slug string, p *policy.Project) ([]policy.Violation, error) {
	var out []policy.Violation
	check := func(kind runtime.ResourceKind, key, name string) error {
		if name == "" {
			name = slug + "_" + key
		}
		labels, err := m.opts.Runtime.ResourceLabels(ctx, kind, name)
		if errors.Is(err, runtime.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if labels[runtime.LabelProject] == slug || labels[composeProjectLabel] == slug {
			return nil
		}
		out = append(out, policy.Violation{Rule: policy.RuleForeignResource,
			Detail: fmt.Sprintf("%s %q uses %q, which exists and was not created by this project", kind, key, name)})
		return nil
	}
	for key, n := range p.Networks {
		if n != nil && !n.External {
			if err := check(runtime.KindNetwork, key, n.Name); err != nil {
				return nil, err
			}
		}
	}
	for key, v := range p.Volumes {
		if v != nil && !v.External {
			if err := check(runtime.KindVolume, key, v.Name); err != nil {
				return nil, err
			}
		}
	}
	policy.Sort(out)
	return out, nil
}
