package gitrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/SLktEx/Hacocoon/internal/adapters/git"
	capabilityapp "github.com/SLktEx/Hacocoon/internal/policy"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/logging"
)

const Capability = "git.repository"

type EnvironmentStore interface {
	GetEnvironment(context.Context, string) (core.Environment, error)
}
type CapabilityService interface {
	RequestWithApproval(context.Context, core.CapabilityRequest, func(context.Context, core.ApprovalRequest) (bool, error)) (core.CapabilityResult, error)
}

type Proposal struct {
	RequestID  string                  `json:"request_id,omitempty"`
	SavedScope *core.CapabilityRequest `json:"saved_scope,omitempty"`

	EnvironmentInstance string `json:"environment_instance,omitempty"`
	ID                  string `json:"id"`
	Environment         string `json:"environment"`
	Repository          string `json:"repository"`
	Remote              string `json:"remote"`
	Ref                 string `json:"ref"`
	OldOID              string `json:"old_oid"`
	NewOID              string `json:"new_oid"`
	Operation           string `json:"operation"`
	Summary             string `json:"summary,omitempty"`
}
type pendingProposal struct {
	approval  core.ApprovalRequest
	proposal  Proposal
	decision  chan capabilityapp.ApprovalDecision
	completed chan decisionCompletion
}
type decisionCompletion struct {
	result core.CapabilityResult
	err    error
}

type preparedOperation struct {
	request core.CapabilityRequest
	execute func(context.Context) (gitadapter.Response, error)
}
type operationContextKey struct{}
type binding struct {
	Environment  core.Environment `json:"environment"`
	Workspace    Object           `json:"workspace"`
	Repository   Object           `json:"repository"`
	Repositories []Object         `json:"repositories,omitempty"`
}
type boundServer struct {
	binding binding
	server  *http.Server
}

type Broker struct {
	DirectDevelopment bool

	Repositories    *RepositoryService
	Environments    EnvironmentStore
	Capabilities    CapabilityService
	PushAudit       capabilityapp.AuditSink
	AuditHistory    AuditHistory
	SocketDirectory string
	mu              sync.Mutex
	ctx             context.Context
	servers         map[string]boundServer
	pending         map[string]pendingProposal
	operations      map[string]preparedOperation
	active          map[string]bool
}

func NewBroker(repos *RepositoryService, environments EnvironmentStore, sockets string) *Broker {
	return &Broker{Repositories: repos, Environments: environments, SocketDirectory: sockets, servers: map[string]boundServer{}, pending: map[string]pendingProposal{}, operations: map[string]preparedOperation{}, active: map[string]bool{}}
}
func (*Broker) Capability() string { return Capability }

// Execute accepts only an exact operation prepared inside this broker. The
// general controller Capability API cannot turn supplied paths/URLs into Git.
func (b *Broker) Execute(ctx context.Context, request core.CapabilityRequest) (core.CapabilityResult, error) {
	b.mu.Lock()
	id := request.Attributes["operation_id"]
	operation, ok := b.operations[id]
	if ok && ctx.Value(operationContextKey{}) == id && reflect.DeepEqual(request, operation.request) {
		delete(b.operations, id)
	} else {
		ok = false
	}
	b.mu.Unlock()
	if !ok {
		return core.CapabilityResult{}, core.ErrCapabilityStale
	}
	_, err := operation.execute(ctx)
	return core.CapabilityResult{Provider: Capability, Output: "Git operation completed"}, err
}

func (b *Broker) Start(ctx context.Context) error {
	if b.DirectDevelopment {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ctx = ctx
	if err := os.MkdirAll(b.SocketDirectory, 0700); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(b.Repositories.Root, "bindings", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var bound binding
		if len(data) > 2<<20 || json.Unmarshal(data, &bound) != nil || !gitadapter.ValidID(bound.Environment.Name) {
			return core.ErrIncompatibleState
		}
		if err := b.validateBinding(ctx, bound); err != nil {
			continue
		} // Stale bindings never gain authority.
		if err := b.listenLocked(bound); err != nil {
			return err
		}
	}
	go func() { <-ctx.Done(); b.Close() }()
	return nil
}
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, entry := range b.servers {
		entry.server.Close()
		delete(b.servers, id)
	}
}

func (b *Broker) connectionBinding(ctx context.Context, name string) (binding, error) {
	environment, err := b.Environments.GetEnvironment(ctx, name)
	if err != nil {
		return binding{}, err
	}
	if !gitadapter.ValidID(name) || !strings.HasPrefix(environment.Workspace.Path, "managed:") {
		return binding{}, core.ErrInvalidArgument
	}
	workspace, err := b.Repositories.Get("work", strings.TrimPrefix(environment.Workspace.Path, "managed:"))
	if err != nil {
		return binding{}, err
	}
	bound := binding{Environment: environment, Workspace: workspace}
	for _, member := range workspace.Copies() {
		if member.Remote == "" {
			continue // Offline data never selects a same-name Host repository.
		}
		repo, err := b.Repositories.Get("repo", member.Repository)
		if err != nil {
			if errors.Is(err, core.ErrNotFound) && validSavedID(workspace.RestoredFrom) {
				// Saved data remains usable without today's source registry. No
				// route or credentials are granted until the exact source exists.
				return binding{}, core.ErrUnsupported
			}
			return binding{}, err
		}
		if repo.Remote != member.Remote {
			return binding{}, core.ErrCapabilityStale
		}
		if len(workspace.Members) == 0 {
			bound.Repository = repo
		} else {
			bound.Repositories = append(bound.Repositories, repo)
		}
	}
	if bound.Repository.ID == "" && len(bound.Repositories) == 0 {
		return binding{}, core.ErrUnsupported // No Git route, endpoint or credential grant.
	}
	if err := b.validateBinding(ctx, bound); err != nil {
		return binding{}, err
	}
	return bound, nil
}

func (b *Broker) Connect(ctx context.Context, name string) error {
	if b.DirectDevelopment {
		return core.ErrUnsupported
	}
	bound, err := b.connectionBinding(ctx, name)
	if err != nil {
		return err
	}
	environment, workspace := bound.Environment, bound.Workspace
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx == nil {
		return core.ErrRuntimeUnavailable
	}
	if old, exists := b.servers[name]; exists && !reflect.DeepEqual(old.binding, bound) {
		// A canonical runtime replacement invalidates the old binding. It may
		// be replaced only after the old Environment identity is stale.
		stale := b.validateBinding(ctx, old.binding)
		if !errors.Is(stale, core.ErrCapabilityStale) && !errors.Is(stale, core.ErrNotFound) {
			return core.ErrIncompatibleState
		}
		old.server.Close()
		delete(b.servers, name)
	}
	if err := writeRecord(filepath.Join(b.Repositories.Root, "bindings", name+".json"), bound); err != nil {
		return err
	}
	if err := b.listenLocked(bound); err != nil {
		return err
	}
	return b.Repositories.Backend.ConnectGit(ctx, environment, workspace, b.socket(name))
}
func (b *Broker) socket(name string) string { return filepath.Join(b.SocketDirectory, name+".sock") }
func (b *Broker) listenLocked(bound binding) error {
	if _, exists := b.servers[bound.Environment.Name]; exists {
		return nil
	}
	listener, err := control.ListenUnix(b.socket(bound.Environment.Name), 0600)
	if err != nil {
		return err
	}
	slot := make(chan struct{}, 1)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return b.ctx }}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			http.Error(w, "busy", http.StatusConflict)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/git" {
			http.NotFound(w, r)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		w.Header().Set("Content-Type", "application/octet-stream")
		_ = http.NewResponseController(w).EnableFullDuplex()
		err := gitadapter.ServeExchange(ctx, r.Body, gitResponseWriter{w}, func(ctx context.Context, request gitadapter.Request) (gitadapter.Response, error) {
			return b.exchange(ctx, bound, request)
		})
		if err != nil {
			logging.FromContext(ctx).ErrorContext(ctx, "Git operation failed", "component", "git", "operation", "git_request", "environment_id", bound.Environment.Name, "error", err)
		}
	})
	b.servers[bound.Environment.Name] = boundServer{binding: bound, server: server}
	go server.Serve(listener)
	return nil
}
func (b *Broker) validateBinding(ctx context.Context, bound binding) error {
	current, err := b.Environments.GetEnvironment(ctx, bound.Environment.Name)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, bound.Environment) || current.Workspace.ID != core.WorkspaceID("workspace:managed:"+bound.Workspace.Owner) || current.Workspace.Path != "managed:"+bound.Workspace.ID {
		return core.ErrCapabilityStale
	}
	workspace, err := b.Repositories.Get("work", bound.Workspace.ID)
	if err != nil || !reflect.DeepEqual(workspace, bound.Workspace) {
		return core.ErrCapabilityStale
	}
	repos := bound.repositories()
	i := 0
	for _, member := range workspace.Copies() {
		if member.Remote == "" {
			continue
		}
		if i >= len(repos) {
			return core.ErrCapabilityStale
		}
		repo, err := b.Repositories.Get("repo", member.Repository)
		if err != nil || !reflect.DeepEqual(repo, repos[i]) || repo.Remote != member.Remote {
			return core.ErrCapabilityStale
		}
		i++
	}
	if i == 0 || i != len(repos) {
		return core.ErrCapabilityStale
	}
	return nil
}

func (bound binding) repositories() []Object {
	if len(bound.Workspace.Members) != 0 {
		return bound.Repositories
	}
	return []Object{bound.Repository}
}

func (b *Broker) exchange(ctx context.Context, bound binding, req gitadapter.Request) (gitadapter.Response, error) {
	if !gitadapter.ValidHaves(req.Operation, req.Haves) {
		return gitadapter.Response{}, core.ErrInvalidArgument
	}
	if err := b.validateBinding(ctx, bound); err != nil {
		return gitadapter.Response{}, err
	}
	var repo Object
	for _, candidate := range bound.repositories() {
		if candidate.ID == req.Repository {
			repo = candidate
			break
		}
	}
	ref := ""
	if repo.ID == "" || req.Repository != repo.ID {
		return gitadapter.Response{}, core.ErrPolicyDenied
	}
	agent := gitadapter.AgentRequest{Operation: req.Operation, Repository: repo.ID, Remote: repo.Remote, OldOID: req.OldOID, NewOID: req.NewOID, Pack: req.Pack, PackOutput: req.PackOutput, Heads: append([]gitadapter.Head(nil), req.Heads...)}
	for _, member := range bound.Workspace.Copies() {
		if member.Repository == repo.ID {
			agent.Branch = member.Branch
			break
		}
	}
	agent.Haves = append([]string(nil), req.Haves...)
	switch req.Operation {
	case "list":
		if req.Ref != "" || req.OldOID != "" || req.NewOID != "" || req.Pack != nil || len(req.Heads) != 0 {
			return gitadapter.Response{}, core.ErrInvalidArgument
		}
	case "fetch":
		if _, err := gitadapter.ValidateHeads(req.Heads); err != nil || len(req.Heads) != 1 || req.Ref != "" || req.NewOID != "" || req.OldOID != "" || req.Pack != nil {
			return gitadapter.Response{}, core.ErrInvalidArgument
		}
	case "push":
		if !gitadapter.ValidHeadRef(req.Ref) || !gitadapter.ValidOID(req.NewOID) || req.NewOID == gitadapter.ZeroOID || !gitadapter.ValidOID(req.OldOID) || req.Pack == nil || len(req.Heads) != 0 {
			return gitadapter.Response{}, core.ErrInvalidArgument
		}
		ref, agent.Ref = req.Ref, req.Ref
	default:
		return gitadapter.Response{}, core.ErrUnsupported
	}
	proposal := Proposal{Environment: bound.Environment.Name, Repository: repo.ID, Remote: repo.Remote, Ref: ref, OldOID: req.OldOID, NewOID: req.NewOID, Operation: "fetch"}
	if req.Operation == "list" {
		proposal.Ref = gitadapter.AllHeadsRef
		listed, err := b.perform(ctx, bound, proposal, func(ctx context.Context) (gitadapter.Response, error) { return b.Repositories.RunGit(ctx, repo, agent) })
		if err != nil {
			return gitadapter.Response{}, err
		}
		if _, err := gitadapter.ValidateHeads(listed.Heads); err != nil {
			return gitadapter.Response{}, err
		}
		// Broad discovery cannot bypass a narrower ref deny. Only publish the
		// names/OIDs after each exact ref passes the common capability service.
		for _, head := range listed.Heads {
			proposal.Ref = head.Ref
			if _, err := b.perform(ctx, bound, proposal, func(context.Context) (gitadapter.Response, error) { return gitadapter.Response{}, nil }); err != nil {
				return gitadapter.Response{}, err
			}
		}
		return listed, nil
	}
	if req.Operation == "fetch" {
		proposal.Ref, proposal.NewOID = req.Heads[0].Ref, req.Heads[0].OID
		return b.perform(ctx, bound, proposal, func(ctx context.Context) (gitadapter.Response, error) { return b.Repositories.RunGit(ctx, repo, agent) })
	}
	// Fetch authorization covers the remote observation used to prepare a push.
	// It does not authorize the later external write.
	agent.Operation = "prepare"
	prepared, err := b.perform(ctx, bound, proposal, func(ctx context.Context) (gitadapter.Response, error) { return b.Repositories.RunGit(ctx, repo, agent) })
	if err != nil {
		return gitadapter.Response{}, err
	}
	if prepared.Ref != req.Ref || prepared.OID != req.OldOID || prepared.Error != "" || prepared.PackBytes != 0 || len(prepared.Summary) > 8192 {
		return gitadapter.Response{}, core.ErrIncompatibleState
	}
	proposal.Operation = "push"
	proposal.Summary = prepared.Summary
	agent.Operation = "push"
	agent.Pack = nil
	return b.perform(ctx, bound, proposal, func(ctx context.Context) (gitadapter.Response, error) {
		result, err := b.Repositories.RunGit(ctx, repo, agent)
		if err != nil {
			return gitadapter.Response{}, err
		}
		if result.Ref != req.Ref || result.OID != req.NewOID || result.Error != "" {
			return gitadapter.Response{}, core.ErrRecoveryRequired
		}
		return result, nil
	})
}

func (b *Broker) perform(ctx context.Context, bound binding, proposal Proposal, execute func(context.Context) (gitadapter.Response, error)) (gitadapter.Response, error) {
	if b.Capabilities == nil {
		return gitadapter.Response{}, core.ErrPolicyDenied
	}
	proposal.ID = randomID()
	request := core.CapabilityRequest{Capability: Capability, Action: proposal.Operation, Environment: proposal.Environment, Resource: proposal.Remote, Attributes: map[string]string{"repository": proposal.Repository, "remote": proposal.Remote, "target_ref": proposal.Ref, "old_oid": proposal.OldOID, "new_oid": proposal.NewOID, "operation_id": proposal.ID}}
	if proposal.Operation == "push" {
		request.Attributes["update_kind"] = "fast-forward"
		if proposal.OldOID == gitadapter.ZeroOID {
			request.Attributes["update_kind"] = "create"
		}
	}
	if identities, ok := b.Environments.(interface {
		EnvironmentInstance(context.Context, core.Environment) (string, error)
	}); ok {
		instance, err := identities.EnvironmentInstance(ctx, bound.Environment)
		if err != nil {
			return gitadapter.Response{}, err
		}
		request.EnvironmentInstance = instance
		proposal.EnvironmentInstance = instance
	}
	var response gitadapter.Response
	operation := preparedOperation{request: request, execute: func(ctx context.Context) (gitadapter.Response, error) {
		if request.EnvironmentInstance != "" {
			identities := b.Environments.(interface {
				EnvironmentInstance(context.Context, core.Environment) (string, error)
			})
			current, err := identities.EnvironmentInstance(ctx, bound.Environment)
			if err != nil {
				return gitadapter.Response{}, err
			}
			if current != request.EnvironmentInstance {
				return gitadapter.Response{}, core.ErrCapabilityStale
			}
		}
		if err := ctx.Err(); err != nil {
			return gitadapter.Response{}, err
		}
		if err := b.validateBinding(ctx, bound); err != nil {
			return gitadapter.Response{}, err
		}
		var receipt core.CapabilityAuditEvent
		if proposal.Operation == "push" {
			var err error
			receipt, err = b.beginPush(ctx, bound, request)
			if err != nil {
				return gitadapter.Response{}, err
			}
		}
		var err error
		response, err = execute(ctx)
		if err == nil && proposal.Operation == "push" {
			if response.Ref != proposal.Ref || response.OID != proposal.NewOID || response.Error != "" {
				return gitadapter.Response{}, core.ErrRecoveryRequired
			}
			receipt.Type = pushConfirmed
			receipt.Time = time.Now().UTC()
			if recordErr := b.PushAudit.Record(ctx, receipt); recordErr != nil {
				return gitadapter.Response{}, errors.Join(core.ErrAuditIncomplete, core.ErrRecoveryRequired, recordErr)
			}
		}
		return response, err
	}}
	b.mu.Lock()
	b.operations[proposal.ID] = operation
	b.active[proposal.ID] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.operations, proposal.ID)
		delete(b.pending, proposal.ID)
		delete(b.active, proposal.ID)
		b.mu.Unlock()
	}()
	ctx = context.WithValue(ctx, operationContextKey{}, proposal.ID)
	completed := make(chan decisionCompletion, 1)
	decide := func(ctx context.Context, prompt core.ApprovalRequest) (capabilityapp.ApprovalDecision, error) {
		proposal.RequestID = prompt.RequestID
		proposal.SavedScope = cloneScope(prompt.SavedScope)
		decision := make(chan capabilityapp.ApprovalDecision, 1)
		b.mu.Lock()
		b.pending[proposal.ID] = pendingProposal{approval: capabilityapp.CloneApprovalRequest(prompt), proposal: proposal, decision: decision, completed: completed}
		b.mu.Unlock()
		select {
		case approved := <-decision:
			return approved, nil
		case <-ctx.Done():
			return capabilityapp.ApprovalDecision{}, ctx.Err()
		}
	}
	var result core.CapabilityResult
	var err error
	if typed, ok := b.Capabilities.(interface {
		RequestWithDecision(context.Context, core.CapabilityRequest, func(context.Context, core.ApprovalRequest) (capabilityapp.ApprovalDecision, error)) (core.CapabilityResult, error)
	}); ok {
		result, err = typed.RequestWithDecision(ctx, request, decide)
	} else {
		result, err = b.Capabilities.RequestWithApproval(ctx, request, func(ctx context.Context, prompt core.ApprovalRequest) (bool, error) {
			d, e := decide(ctx, prompt)
			if d.Save != "" {
				return false, core.ErrUnsupported
			}
			return d.Approved, e
		})
	}
	completed <- decisionCompletion{result: result, err: err}
	return response, err
}
func (b *Broker) Pending() []Proposal {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]Proposal, 0, len(b.pending))
	for _, pending := range b.pending {
		proposal := pending.proposal
		proposal.SavedScope = cloneScope(proposal.SavedScope)
		result = append(result, proposal)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
func (b *Broker) Decide(id string, approved bool) error {
	_, err := b.submitDecision(id, capabilityapp.ApprovalDecision{Approved: approved})
	return err
}

func (b *Broker) submitDecision(id string, decision capabilityapp.ApprovalDecision) (<-chan decisionCompletion, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending, ok := b.pending[id]
	if !ok {
		return nil, fmt.Errorf("approval is no longer pending: %w", core.ErrNotFound)
	}
	if decision.Save != "" {
		if pending.proposal.SavedScope == nil {
			return nil, core.ErrUnsupported
		}
		rule, err := capabilityapp.RuleForSavedScope(*pending.proposal.SavedScope, decision.Save)
		if err != nil {
			return nil, err
		}
		if rule.Decision != core.PolicyRequireApproval && (rule.Decision == core.PolicyAllow) != decision.Approved {
			return nil, core.ErrInvalidArgument
		}
	}
	delete(b.pending, id)
	pending.decision <- decision
	return pending.completed, nil
}

// A persistent response is acknowledged only after durable save and audit.
// The request itself may still be denied by current Policy or fail at Git.
func (b *Broker) DecideWithDecision(ctx context.Context, id string, decision capabilityapp.ApprovalDecision) (core.CapabilityResult, error) {
	if err := ctx.Err(); err != nil {
		return core.CapabilityResult{}, err
	}
	completed, err := b.submitDecision(id, decision)
	if err != nil {
		return core.CapabilityResult{}, err
	}
	select {
	case outcome := <-completed:
		if decision.Save != "" && outcome.result.SavedChoice != string(decision.Save) {
			if outcome.err != nil {
				return outcome.result, outcome.err
			}
			return outcome.result, core.ErrIncompatibleState
		}
		if errors.Is(outcome.err, core.ErrAuditIncomplete) {
			return outcome.result, outcome.err
		}
		if !decision.Approved && (errors.Is(outcome.err, core.ErrApprovalDenied) || outcome.err == core.ErrPolicyDenied) {
			return outcome.result, nil
		}
		return outcome.result, outcome.err
	case <-ctx.Done():
		return core.CapabilityResult{}, ctx.Err()
	}
}

// PendingApprovals exposes the original trusted prompt to the common review
// application, without reconstructing authority from a display summary.
func (b *Broker) PendingApprovals() []core.ApprovalRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	requests := make([]core.ApprovalRequest, 0, len(b.pending))
	for _, item := range b.pending {
		requests = append(requests, capabilityapp.CloneApprovalRequest(item.approval))
	}
	return requests
}

func (b *Broker) DecideApproval(ctx context.Context, requestID string, decision capabilityapp.ApprovalDecision) (core.CapabilityResult, error) {
	b.mu.Lock()
	id := ""
	for proposalID, item := range b.pending {
		if item.approval.RequestID == requestID && requestID != "" {
			if id != "" {
				b.mu.Unlock()
				return core.CapabilityResult{}, core.ErrIncompatibleState
			}
			id = proposalID
		}
	}
	b.mu.Unlock()
	if id == "" {
		return core.CapabilityResult{}, core.ErrNotFound
	}
	return b.DecideWithDecision(ctx, id, decision)
}

func cloneScope(scope *core.CapabilityRequest) *core.CapabilityRequest {
	if scope == nil {
		return nil
	}
	copy := *scope
	copy.Attributes = maps.Clone(scope.Attributes)
	copy.Parameters = nil
	return &copy
}

// Only a context-bound operation prepared in this broker can declare reusable
// scope. The fixed request is still required by Execute and by the Git backend.
func (b *Broker) SavedApprovalScope(ctx context.Context, request core.CapabilityRequest) (core.CapabilityRequest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := request.Attributes["operation_id"]
	operation, ok := b.operations[id]
	if !ok || ctx.Value(operationContextKey{}) != id || !reflect.DeepEqual(request, operation.request) {
		return core.CapabilityRequest{}, core.ErrCapabilityStale
	}
	if request.Action == "push" && request.Attributes["update_kind"] != "fast-forward" && request.Attributes["update_kind"] != "create" {
		return core.CapabilityRequest{}, core.ErrUnsupported
	}
	scope := *cloneScope(&request)
	for _, key := range []string{"operation_id", "old_oid", "new_oid"} {
		scope.Attributes[key] = "*"
	}
	return scope, nil
}

// Bound a stalled response write, not the duration of a healthy Git operation.
// Flush each frame fragment so counters are visible before pack production.
type gitResponseWriter struct{ http.ResponseWriter }

func (w gitResponseWriter) Write(p []byte) (int, error) {
	c := http.NewResponseController(w.ResponseWriter)
	if err := c.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return 0, err
	}
	n, err := w.ResponseWriter.Write(p)
	if err == nil {
		err = c.Flush()
	}
	return n, err
}
