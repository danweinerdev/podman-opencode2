package host

import (
	"errors"
	"strings"
)

// GitHubCLIVar names the host variable that selects the GitHub CLI.
const GitHubCLIVar = "OPENCODE_CONTAINER_GH"

// RequireLocalForGitHubAuth refuses unless podman reports that it runs its own
// engine. A remote client copies build secrets into the build context and
// sends them to the server. podman's answer is its effective mode, whether set
// by the podman-remote binary, CONTAINER_HOST, CONTAINER_CONNECTION or
// containers.conf. Anything but a clear "false" is refused, without podman's
// output, which can hold connection details.
func (p *Podman) RequireLocalForGitHubAuth() error {
	out, ok, err := output(p.Path, "info", "--format", "{{.Host.ServiceIsRemote}}")
	answer := strings.TrimSuffix(lineText(out), "\n")
	switch {
	case err != nil || !ok || (answer != "false" && answer != "true"):
		return errors.New("--github-auth: unable to confirm that Podman is local; check that podman info works")
	case answer == "true":
		return errors.New("--github-auth: Podman is using a remote service, which would receive the token; " +
			"use a local Podman engine (check CONTAINER_HOST, CONTAINER_CONNECTION and containers.conf)")
	}
	return nil
}

// GitHubCLI finds the GitHub CLI that build --github-auth asks for a token:
// the executable GitHubCLIVar names, or gh when it is unset or empty. A value
// with a slash is a path, relative to invocationRoot; any other is a name to
// find through PATH. It is one executable, never a command line, and an
// unusable one is refused rather than replaced by gh. Refusals leave the
// value out.
func GitHubCLI(invocationRoot string) (string, error) {
	name := Getenv(GitHubCLIVar)
	if name == "" {
		path, ok := LookPath("gh")
		if !ok {
			return "", errors.New("--github-auth: gh is not on PATH; install the GitHub CLI, or set " +
				GitHubCLIVar + " to its path")
		}
		return path, nil
	}
	if strings.Contains(name, "/") && !strings.HasPrefix(name, "/") {
		name = invocationRoot + "/" + name
	}
	path, ok := LookPath(name)
	if !ok {
		return "", errors.New("--github-auth: " + GitHubCLIVar + " does not name an executable file; " +
			"it must be one path or a name on PATH, without arguments")
	}
	return path, nil
}

// GitHubToken asks cli, a path from GitHubCLI, for the github.com token. No
// error carries anything cli printed, on either stream: it may hold the token.
func GitHubToken(cli string) (string, error) {
	out, ok, err := output(cli, "auth", "token", "--hostname", "github.com")
	if err != nil {
		if Getenv(GitHubCLIVar) != "" {
			return "", errors.New("--github-auth: unable to run the executable " + GitHubCLIVar + " names")
		}
		return "", errors.New("--github-auth: unable to run gh")
	}
	if !ok {
		return "", errors.New("--github-auth: the GitHub CLI supplied no token for github.com; " +
			"check gh auth status --hostname github.com, or log in with gh auth login")
	}
	token := strings.TrimSuffix(lineText(out), "\n")
	if token == "" {
		return "", errors.New("--github-auth: the GitHub CLI printed an empty token for github.com")
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] > '~' {
			return "", errors.New("--github-auth: the GitHub CLI printed something other than a single token")
		}
	}
	return token, nil
}
