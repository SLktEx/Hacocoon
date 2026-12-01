package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/controller/api"
	"github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/storage/cache"
)

// Check the method, resource identity and review revision at the controller boundary.
type cacheExchange struct {
	method string
	fields map[string]string
	result any
}

func cacheCommandPeer(t *testing.T, steps []cacheExchange) *controlapi.Client {
	t.Helper()
	var peers sync.WaitGroup
	calls := 0
	client, err := controlapi.NewClientWithDialer(func(context.Context) (net.Conn, error) {
		if calls >= len(steps) {
			t.Errorf("unexpected call after %d exchanges", calls)
			return nil, errors.New("unexpected cache call")
		}
		step := steps[calls]
		calls++
		local, peer := net.Pipe()
		peers.Go(func() {
			defer func() { _ = peer.Close() }()
			_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
			var request struct {
				Method  string
				Payload map[string]string
			}
			if err := json.NewDecoder(peer).Decode(&request); err != nil {
				t.Errorf("reading %s: %v", step.method, err)
				return
			}
			if request.Method != step.method || !maps.Equal(request.Payload, step.fields) {
				t.Errorf("got %s %+v; want %s %+v", request.Method, request.Payload, step.method, step.fields)
			}
			// A dropped connection after the request models losing the mutation reply.
			if step.result != nil {
				reply := map[string]any{"version": control.ProtocolVersion, "payload": step.result}
				if err := json.NewEncoder(peer).Encode(reply); err != nil {
					t.Errorf("replying to %s: %v", step.method, err)
				}
			}
		})
		return local, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		peers.Wait()
		if calls != len(steps) {
			t.Errorf("got %d controller calls, want %d", calls, len(steps))
		}
	})
	return client
}

func TestCacheCommandReportsPartialMaintenanceAndReviewedScope(t *testing.T) {
	t.Setenv("HACO_UI_LANGUAGE", "en")
	revision := strings.Repeat("b", 64)
	area := map[string]string{"environment": "dev", "area": "compiler"}
	reviewedArea := map[string]string{"environment": "dev", "area": "compiler", "revision": revision}
	entry := cache.HistoryEntry{Origin: 3, State: "retained"}
	history := cache.History{Name: "compiler", Path: "/cache", Current: 3, Revision: revision}
	preflight := cacheExchange{controlapi.MethodCacheHistory, area, controlapi.CacheMaintenanceResponse{History: history}}
	reset := cache.ClearResult{Reset: true, Entries: []cache.HistoryEntry{entry}}
	recovered := cache.RecoveryResult{Entries: []cache.HistoryEntry{{Origin: 4, State: "current"}}}
	groups := []cache.CatalogGroup{{History: history, Environments: []string{"dev", "build"}}, {History: cache.History{Entries: []cache.HistoryEntry{entry}}}}
	catalog := controlapi.CacheCatalogResponse{Catalog: cache.CatalogHistory{Revision: revision, Groups: groups}}
	allHistory := cacheExchange{controlapi.MethodCacheCatalog, map[string]string{"operation": "history"}, catalog}
	partial := controlapi.CacheCatalogResponse{Failure: "recovery_required", Catalog: cache.CatalogHistory{Groups: []cache.CatalogGroup{
		{State: "partial", Result: reset, Recovery: recovered, Failure: "recovery_required"},
		{State: "not_started"},
	}}}
	clearAll := cacheExchange{controlapi.MethodCacheCatalog, map[string]string{"operation": "clear", "revision": revision}, partial}
	recoverAll := cacheExchange{controlapi.MethodCacheCatalog, map[string]string{"operation": "recover", "revision": revision}, partial}

	for _, tc := range []struct {
		name, args     string
		steps          []cacheExchange
		code           int
		stdout, stderr []string
	}{
		{"area history", "history --json dev compiler", []cacheExchange{preflight}, 0, []string{`"revision":"` + revision, `"current":3`}, nil},
		{"clear review stale", "clear --yes dev compiler", []cacheExchange{preflight, {controlapi.MethodCacheClear, reviewedArea, controlapi.CacheMaintenanceResponse{Failure: "incompatible_state"}}}, 1, nil, []string{"reviewed source changed", "/cache"}},
		{"clear partial", "clear --yes dev compiler", []cacheExchange{preflight, {controlapi.MethodCacheClear, reviewedArea, controlapi.CacheMaintenanceResponse{Result: reset, Failure: "recovery_required"}}}, 1, []string{"Reuse source reset", "retained, not currently selected"}, []string{"Some data remains owned"}},
		{"recovery completed", "recover dev compiler", []cacheExchange{preflight, {controlapi.MethodCacheRecover, area, controlapi.CacheMaintenanceResponse{Recovery: recovered}}}, 0, []string{"selected for new Environments", cliMessage("cache.recovered")}, nil},
		{"recovery incomplete", "recover dev compiler", []cacheExchange{preflight, {controlapi.MethodCacheRecover, area, controlapi.CacheMaintenanceResponse{Recovery: cache.RecoveryResult{Entries: []cache.HistoryEntry{{State: "future-state"}}}, Failure: "recovery_required"}}}, 1, []string{"copy requires recovery"}, []string{"keep this Environment stopped"}},
		{"lost mutation reply", "clear --yes dev compiler", []cacheExchange{preflight, {controlapi.MethodCacheClear, reviewedArea, nil}}, 1, nil, []string{cliMessage("cache.failed")}},
		{"catalog history", "history --all", []cacheExchange{allHistory}, 0, []string{"current generation 3", "Independent copies remain in: dev, build", "no existing Environment", "No retained collection data"}, nil},
		{"empty catalog", "history --all", []cacheExchange{{controlapi.MethodCacheCatalog, map[string]string{"operation": "history"}, controlapi.CacheCatalogResponse{}}}, 0, []string{"No retained collection data"}, nil},
		{"catalog JSON", "history --all --json", []cacheExchange{allHistory}, 0, []string{`"environments":["dev","build"]`, revision}, nil},
		{"catalog clear partial", "clear --all --yes", []cacheExchange{allHistory, clearAll}, 1, []string{"Reuse source reset", "retained, not currently selected", "Not started"}, []string{"Some data remains owned", "Independent copies remain in: dev, build"}},
		{"catalog recovery partial", "recover --all", []cacheExchange{allHistory, recoverAll}, 1, []string{"selected for new Environments", "keep this Environment stopped", "Not started"}, []string{"Some data remains owned"}},
		{"catalog recovery JSON", "recover --all --json", []cacheExchange{allHistory, recoverAll}, 1, []string{`"state":"not_started"`, `"failure":"recovery_required"`}, []string{"Some data remains owned"}},
		{"lost catalog mutation reply", "recover --all", []cacheExchange{allHistory, {controlapi.MethodCacheCatalog, recoverAll.fields, nil}}, 1, nil, []string{cliMessage("cache.failed")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCacheOutput(t, tc.args, tc.steps, tc.code, tc.stdout, tc.stderr)
		})
	}
}

func TestCacheStatusAndSettingsExplainAreaScopeAndFailures(t *testing.T) {
	t.Setenv("HACO_UI_LANGUAGE", "en")
	settings := cache.SettingsSnapshot{Revision: strings.Repeat("c", 64), Configuration: cache.Configuration{Areas: []cache.Area{
		{Name: "compiler", Path: "obj", Repository: "sdk", Compatibility: "linux-amd64", Scope: "shared", Group: "release"},
		{Name: "packages", Path: "/cache/pkgs", Compatibility: "v1"},
	}}}
	sharedScope := []string{"sdk:obj", "shared group release", "one Workspace"}
	badState := controlapi.CacheResponse{Areas: []cache.AreaStatus{{Name: "compiler", State: "unknown"}}, Failure: "incompatible_state"}
	status := controlapi.MethodCacheStatus
	collect := controlapi.MethodCacheCollect
	read := controlapi.MethodCacheSettings
	env := map[string]string{"environment": "dev"}
	area := map[string]string{"environment": "dev", "area": "compiler"}
	for _, tc := range []struct {
		name, args     string
		step           cacheExchange
		code           int
		stdout, stderr []string
	}{
		{"shared and local scopes", "settings", cacheExchange{read, nil, settings}, 0, sharedScope, nil},
		{"configured JSON", "settings --json", cacheExchange{read, nil, settings}, 0, []string{`"group":"release"`}, nil},
		{"no configuration", "settings", cacheExchange{read, nil, cache.SettingsSnapshot{}}, 0, []string{cliMessage("cache.none_settings")}, nil},
		{"no enrolled areas", "status dev", cacheExchange{status, env, controlapi.CacheResponse{}}, 0, []string{cliMessage("cache.none_env")}, nil},
		{"incompatible area", "status dev", cacheExchange{status, env, badState}, 1, []string{cliMessage("cache.state.failed")}, []string{cliMessage("cache.stop_first")}},
		{"area not found", "collect dev compiler", cacheExchange{collect, area, controlapi.CacheResponse{Failure: "not_found"}}, 1, nil, []string{cliMessage("cache.not_found")}},
		{"recovery JSON", "collect --json dev compiler", cacheExchange{collect, area, controlapi.CacheResponse{Failure: "recovery_required"}}, 1, []string{`"failure":"recovery_required"`}, []string{cliMessage("cache.recovery")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCacheOutput(t, tc.args, []cacheExchange{tc.step}, tc.code, tc.stdout, tc.stderr)
		})
	}
}

// An empty expectation means the stream must remain empty. JSON stdout must
// contain one complete value even when the operation reports partial progress.
func checkCacheOutput(t *testing.T, args string, steps []cacheExchange, wantCode int, stdout, stderr []string) {
	t.Helper()
	var out, diagnostic bytes.Buffer
	code := runCacheWith(strings.Fields(args), cacheCommandPeer(t, steps), &out, &diagnostic)
	if code != wantCode {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, &out, &diagnostic)
	}
	if strings.Contains(args, "--json") && !json.Valid(out.Bytes()) {
		t.Fatalf("invalid JSON: %s", &out)
	}
	for _, stream := range []struct {
		name, got string
		want      []string
	}{{"stdout", out.String(), stdout}, {"stderr", diagnostic.String(), stderr}} {
		if len(stream.want) == 0 && stream.got != "" {
			t.Errorf("unexpected %s: %q", stream.name, stream.got)
		}
		for _, part := range stream.want {
			if !strings.Contains(stream.got, part) {
				t.Errorf("%s %q missing %q", stream.name, stream.got, part)
			}
		}
	}
}
