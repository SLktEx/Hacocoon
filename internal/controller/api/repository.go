package controlapi

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/SLktEx/Hacocoon/internal/core"
	capabilityapp "github.com/SLktEx/Hacocoon/internal/policy"
	"io"

	"github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/git"
)

const (
	MethodRepositoryAdd       = "repository.add"
	MethodWorkspaceCopy       = "workspace.copy"
	MethodGitConnect          = "git.connect"
	MethodGitConnectionStatus = "git.connection-status"
	MethodGitPending          = "git.pending"
	MethodGitDecide           = "git.decide"
	MethodGitStatus           = "git.status"
	MethodGitReconcile        = "git.reconcile"
)

type RepositoryAddRequest struct {
	Directory string `json:"directory,omitempty"`
	ID        string `json:"id"`
	Remote    string `json:"remote"`
}
type WorkspaceCopyRequest struct {
	Branch       string   `json:"branch,omitempty"`
	ID           string   `json:"id"`
	Repository   string   `json:"repository"`
	Repositories []string `json:"repositories,omitempty"`
}
type GitDecisionRequest struct {
	Save capabilityapp.SavedChoice `json:"save,omitempty"`

	ID       string `json:"id"`
	Approved bool   `json:"approved"`
}

type GitStatusRequest struct {
	Environment string `json:"environment"`
	RequestID   string `json:"request_id,omitempty"`
}

func gitStatusHandler(broker *gitrepo.Broker, reconcile bool) control.Handler {
	return func(ctx context.Context, payload json.RawMessage) (any, error) {
		var req GitStatusRequest
		decoder := json.NewDecoder(bytes.NewReader(payload))
		decoder.DisallowUnknownFields()
		if len(payload) > 4096 || decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
			return nil, control.ErrInvalidArgument
		}
		if reconcile {
			result, err := broker.ReconcilePush(ctx, req.Environment, req.RequestID)
			return result, translateError(err)
		}
		result, err := broker.PushStatus(ctx, req.Environment, req.RequestID)
		return result, translateError(err)
	}
}

func RegisterRepositories(server *control.Server, repositories *gitrepo.RepositoryService, broker *gitrepo.Broker) error {
	registrations := []struct {
		method  string
		handler control.Handler
	}{
		{MethodRepositoryManage, repositoryManageHandler(repositories)},
		{MethodGitStatus, gitStatusHandler(broker, false)},
		{MethodGitReconcile, gitStatusHandler(broker, true)},
		{MethodWorkspaceCopy, func(ctx context.Context, payload json.RawMessage) (any, error) {
			var req WorkspaceCopyRequest
			if json.Unmarshal(payload, &req) != nil {
				return nil, control.ErrInvalidArgument
			}
			if len(req.Repositories) != 0 {
				if req.Repository != "" || req.Branch != "" {
					return nil, control.ErrInvalidArgument
				}
				result, err := repositories.CopyWorkspaceSet(ctx, req.ID, req.Repositories)
				return result, translateError(err)
			}
			result, err := repositories.CopyWorkspaceBranch(ctx, req.ID, req.Repository, req.Branch)
			return result, translateError(err)
		}},
		{MethodGitConnectionStatus, func(ctx context.Context, payload json.RawMessage) (any, error) {
			req, err := decodeEnvironmentName(payload)
			if err != nil {
				return nil, err
			}
			result, err := broker.ConnectionStatus(ctx, req.Environment)
			return result, translateError(err)
		}},
		{MethodGitConnect, func(ctx context.Context, payload json.RawMessage) (any, error) {
			req, err := decodeEnvironmentName(payload)
			if err != nil {
				return nil, err
			}
			return nil, translateError(broker.Connect(ctx, req.Environment))
		}},
		{MethodGitPending, func(context.Context, json.RawMessage) (any, error) { return broker.Pending(), nil }},
		{MethodGitDecide, func(ctx context.Context, payload json.RawMessage) (any, error) {
			var req GitDecisionRequest
			decoder := json.NewDecoder(bytes.NewReader(payload))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
				return nil, control.ErrInvalidArgument
			}
			if req.Save == "" {
				return nil, translateError(broker.Decide(req.ID, req.Approved))
			}
			result, err := broker.DecideWithDecision(ctx, req.ID, capabilityapp.ApprovalDecision{Approved: req.Approved, Save: req.Save})
			return result, translateError(err)
		}},
	}
	for _, registration := range registrations {
		if err := server.Register(registration.method, registration.handler); err != nil {
			return err
		}
	}
	return registerRepositoryAdd(server, repositories)
}
func (c *Client) CopyWorkspace(ctx context.Context, request WorkspaceCopyRequest) (gitrepo.Object, error) {
	var response gitrepo.Object
	err := c.wire.Call(ctx, MethodWorkspaceCopy, request, &response)
	return response, err
}
func (c *Client) ConnectGit(ctx context.Context, environment string) error {
	return c.wire.Call(ctx, MethodGitConnect, EnvironmentNameRequest{Environment: environment}, nil)
}
func (c *Client) PendingGit(ctx context.Context) ([]gitrepo.Proposal, error) {
	var response []gitrepo.Proposal
	err := c.wire.Call(ctx, MethodGitPending, nil, &response)
	return response, err
}

func (c *Client) GitPushStatus(ctx context.Context, request GitStatusRequest, reconcile bool) (gitrepo.PushStatus, error) {
	method := MethodGitStatus
	if reconcile {
		method = MethodGitReconcile
	}
	var response gitrepo.PushStatus
	err := c.wire.Call(ctx, method, request, &response)
	return response, err
}
func (c *Client) DecideGit(ctx context.Context, id string, approved bool) error {
	return c.wire.Call(ctx, MethodGitDecide, GitDecisionRequest{ID: id, Approved: approved}, nil)
}

func (c *Client) DecideGitWithSavedChoice(ctx context.Context, id string, approved bool, save capabilityapp.SavedChoice) (core.CapabilityResult, error) {
	var result core.CapabilityResult
	if save == "" {
		return result, core.ErrInvalidArgument
	}
	pending, err := c.PendingGit(ctx)
	if err != nil {
		return result, err
	}
	supported := false
	for _, proposal := range pending {
		if proposal.ID == id && proposal.SavedScope != nil {
			supported = true
			break
		}
	}
	if !supported {
		return result, core.ErrUnsupported
	}
	err = c.wire.Call(ctx, MethodGitDecide, GitDecisionRequest{ID: id, Approved: approved, Save: save}, &result)
	if err == nil && result.SavedChoice != string(save) {
		return result, core.ErrIncompatibleState
	}
	return result, err
}

func (c *Client) GitConnectionStatus(ctx context.Context, environment string) (gitrepo.ConnectionStatus, error) {
	var wire struct {
		Configured *bool `json:"configured"`
		Connected  *bool `json:"connected"`
	}
	if err := c.wire.Call(ctx, MethodGitConnectionStatus, EnvironmentNameRequest{Environment: environment}, &wire); err != nil {
		return gitrepo.ConnectionStatus{}, err
	}
	if wire.Configured == nil || wire.Connected == nil || (*wire.Connected && !*wire.Configured) {
		return gitrepo.ConnectionStatus{}, control.ErrProtocol
	}
	return gitrepo.ConnectionStatus{Configured: *wire.Configured, Connected: *wire.Connected}, nil
}
