package deploys

import "testing"

// A project keeps using its own resources, whatever they are called and
// whether ki or plain Compose created them, and shared networks the operator
// listed.
func TestDeployWithOwnResources(t *testing.T) {
	f := newFixture(t, fixtureOpts{tweak: func(o *Options) { o.AllowedNetworks = []string{"proxy"} }})
	f.comp.model = `{"services":{"web":{"image":"example/web"}},
		"networks":{"default":{"name":"app_default"},"n":{"name":"proxy","external":true}},
		"volumes":{"a":{"name":"my-data"},"b":{"name":"app_b"},"new":{"name":"fresh"}}}`
	f.rt.set(func(r *fakeRT) {
		r.owners = map[string]map[string]string{
			"network/app_default": {"ki.project": "app"},
			"volume/my-data":      {"com.docker.compose.project": "app"},
			"volume/app_b":        {"ki.project": "app", "com.docker.compose.project": "app"},
		}
	})
	if got := f.wait(t, f.trigger(t, "").ID); got.Status != StatusSucceeded {
		t.Fatalf("deploy = %+v, error %+v", got, got.Error)
	}
}
