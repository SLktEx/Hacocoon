package experimental

import "testing"

func TestVSCodeProfiles(t *testing.T) {
	cfg, err := ParseVSCode([]byte(`
settings: {a: common, b: common}
extensions: {install: [{id: a.b}, {id: a.c}]}
bases:
  dev:
    settings: {a: base, b: base}
projects:
  demo:
    settings: {b: project}
    extensions: {install: [{id: A.B, version: 1.2.3}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := cfg.ForWorkspace("dev", "demo")
	if err != nil || got.Settings["a"] != "base" || got.Settings["b"] != "project" || len(got.Extensions.Install) != 2 || got.Extensions.Install[0].Version != "1.2.3" {
		t.Fatal(got, err)
	}
	other, err := cfg.ForWorkspace("", "other")
	if err != nil || other.Settings["b"] != "common" || other.Extensions.Install[0].Version != "" {
		t.Fatal(other, err)
	}
	for _, bad := range []string{"projects: {demo: null}", "bases: {dev: {extensions: {install: null}}}", "projects: {demo: {bases: {}}}"} {
		if _, err := ParseVSCode([]byte(bad)); err == nil {
			t.Fatal(bad)
		}
	}
}
