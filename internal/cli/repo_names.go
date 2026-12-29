package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/SLktEx/Hacocoon/internal/adapters/git"
	"github.com/SLktEx/Hacocoon/internal/controller/api"
	"github.com/SLktEx/Hacocoon/internal/git"
)

func validRepoArgument(value string) bool {
	first, last, pair := strings.Cut(value, "/")
	return gitrepo.ValidDirectory(first) && (!pair || gitrepo.ValidDirectory(last))
}

func sourceLabel(all []gitrepo.SourceUse, source gitrepo.Object) string {
	owner, name := gitrepo.RemoteNames(source.Remote)
	if name == "" {
		return source.ID
	}
	label := name
	for _, use := range all {
		if use.Source.ID == source.ID {
			continue
		}
		other, leaf := gitrepo.RemoteNames(use.Source.Remote)
		if leaf != name && use.Source.ID != name {
			continue
		}
		if owner == "" || (owner == other && name == leaf) {
			return source.ID
		}
		label = owner + "/" + name
	}
	return label
}

func sourceMatches(all []gitrepo.SourceUse, value string) ([]*gitrepo.SourceUse, error) {
	var matches []*gitrepo.SourceUse
	seen := map[string]bool{}
	for i := range all {
		source := &all[i]
		id := source.Source.ID
		if seen[id] || !gitadapter.ValidID(id) {
			return nil, errors.New("invalid repository inventory")
		}
		seen[id] = true
		owner, name := gitrepo.RemoteNames(source.Source.Remote)
		if id == value || name == value || (owner != "" && owner+"/"+name == value) {
			matches = append(matches, source)
		}
	}
	return matches, nil
}

func promptLine(in io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(in, 257)).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func selectSource(all []gitrepo.SourceUse, value string, in io.Reader, diagnostic io.Writer, interactive bool) (*gitrepo.SourceUse, error) {
	matches, err := sourceMatches(all, value)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, errors.New(cliMessage("source.missing"))
	case 1:
		return matches[0], nil
	}
	return disambiguateSource(all, matches, in, diagnostic, interactive)
}

func disambiguateSource(all []gitrepo.SourceUse, matches []*gitrepo.SourceUse, in io.Reader, out io.Writer, interactive bool) (*gitrepo.SourceUse, error) {
	prompt := false
	for i, match := range matches {
		label := sourceLabel(all, match.Source)
		prompt = prompt || label == match.Source.ID
		if _, err := fmt.Fprintf(out, "%d) %s [%s] %q\n", i+1, label, match.Source.ID, match.Source.Remote); err != nil {
			return nil, err
		}
	}
	if !prompt || !interactive || !interactiveInput(in) {
		return nil, errors.New(cliMessage("source.ambiguous"))
	}
	if _, err := fmt.Fprint(out, cliMessage("source.choose")); err != nil {
		return nil, err
	}
	line, err := promptLine(in)
	n, parseErr := strconv.Atoi(line)
	if err != nil || parseErr != nil || n < 1 || n > len(matches) {
		return nil, errors.New(cliMessage("source.cancel"))
	}
	return matches[n-1], nil
}

// Resolve only new user input. Persist IDs, never aliases, in path references.
func resolveRepoArgs(ctx context.Context, c sourceManageClient, value string, diag io.Writer, interactive bool) (string, error) {
	if value == "" {
		return "", nil
	}
	parts := strings.Split(value, ",")
	all, err := c.RepositoryManage(ctx, controlapi.RepositoryManageRequest{Operation: "list"})
	if err != nil {
		return "", err
	}
	for i, part := range parts {
		if !validRepoArgument(part) {
			return "", errors.New(cliMessage("source.missing"))
		}
		matches, err := sourceMatches(all.Sources, part)
		if err != nil {
			return "", err
		}
		// Fork can select a saved member whose registration is no longer active.
		if len(matches) == 0 && gitadapter.ValidID(part) {
			continue
		}
		selected, err := selectSource(all.Sources, part, os.Stdin, diag, interactive)
		if err != nil {
			return "", err
		}
		parts[i] = selected.Source.ID
	}
	return strings.Join(parts, ","), nil
}
