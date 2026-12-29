package experimental

import "testing"

func TestProfileExtensionPolicy(t *testing.T) {
	v, err := ParseVSCode([]byte(`
extensions: {minReleaseAge: 30d, preRelease: deny}
bases:
  dev:
    extensions: {minReleaseAge: 14d, preRelease: allow}
projects:
  demo:
    extensions: {minReleaseAge: 7d}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ base, project, age, pre string }{
		{"dev", "demo", "7d", "allow"},
		{"dev", "other", "14d", "allow"},
		{"other", "demo", "7d", "deny"},
		{"", "", "30d", "deny"},
	} {
		got, err := v.ForWorkspace(tc.base, tc.project)
		if err != nil || got.Extensions.MinReleaseAge != tc.age || got.Extensions.PreRelease != tc.pre {
			t.Fatal(tc, got, err)
		}
	}
}

func TestProfileValidation(t *testing.T) {
	for _, input := range []string{
		"projects: []",
		"bases: {' ': {}}",
		"bases: {dev: {projects: {}}}",
		"projects: {demo: {extensions: false}}",
		"projects: {demo: {extensions: {install: ['bad']}}}",
		"projects: {demo: {extensions: {install: [{id: null}]}}}",
		"bases: {dev: {extensions: {preRelease: maybe}}}",
	} {
		if _, err := ParseVSCode([]byte(input)); err == nil {
			t.Fatal("accepted", input)
		}
	}
	// Programmatic callers must validate inactive profiles as well.
	cfg := VSCode{Bases: map[string]Profile{"bad": {Extensions: Extensions{MinReleaseAge: "-1d"}}}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("invalid profile was ignored")
	}
}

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
