package pluginpkg

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Git endpoints are variables so tests can point them at an httptest server.
var (
	githubWebBase = "https://github.com"
	githubAPIBase = "https://api.github.com"
	repoHTTP      = &http.Client{Timeout: 3 * time.Minute}
	// gitRemoteForRef is injectable so tests can point unknown hosts at a local
	// bare repository without touching the network.
	gitRemoteForRef = func(r RepoRef) string { return r.CloneURL() }
	// hostArchiveBase overrides https://<host> for tests and enterprise mirrors.
	hostArchiveBase = map[string]string{}
)

func archiveBase(host string) string {
	if base := strings.TrimRight(hostArchiveBase[host], "/"); base != "" {
		return base
	}
	return "https://" + host
}

var (
	repoSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	repoRefPattern     = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	hostPattern        = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$`)
)

const defaultRepoHost = "github.com"

type repoHostKind int

const (
	hostUnknown repoHostKind = iota
	hostGitHub
	hostGitLab
	hostGitee
	hostGitea
)

// RepoRef identifies a plugin source hosted in a Git repository on any host.
// An empty Host means github.com so existing owner/repo shorthands and
// release.lock.json entries stay valid. Owner may be a nested namespace/group
// path (e.g. "acme/plugins") on non-GitHub hosts.
type RepoRef struct {
	Host  string // normalised lowercase hostname, e.g. github.com, gitlab.com, gitee.com
	Owner string // user, organisation, or group path (segments separated by "/")
	Repo  string // repository name (without .git)
	Ref   string // branch, tag, or commit; empty means the default branch
}

func (r RepoRef) host() string {
	if strings.TrimSpace(r.Host) == "" {
		return defaultRepoHost
	}
	return strings.ToLower(r.Host)
}

func isGitHubHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "" || h == "github.com" || h == "www.github.com"
}

func (r RepoRef) isGitHub() bool {
	return isGitHubHost(r.Host)
}

func (r RepoRef) kind() repoHostKind {
	switch r.host() {
	case "github.com", "www.github.com":
		return hostGitHub
	case "gitlab.com":
		return hostGitLab
	case "gitee.com":
		return hostGitee
	case "codeberg.org", "gitea.com":
		return hostGitea
	default:
		return hostUnknown
	}
}

// String renders the canonical [https://host/]owner/repo[@ref] form. GitHub
// shorthand is preserved for backwards compatibility with lock files and logs.
func (r RepoRef) String() string {
	base := r.Owner + "/" + r.Repo
	if !r.isGitHub() {
		base = "https://" + r.host() + "/" + base
	}
	if r.Ref != "" {
		base += "@" + r.Ref
	}
	return base
}

// pathPrefix renders owner/repo with each path segment escaped.
func (r RepoRef) pathPrefix() string {
	segs := splitPath(r.Owner)
	segs = append(segs, r.Repo)
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

// CloneURL returns the HTTPS git remote URL for r.
func (r RepoRef) CloneURL() string {
	return "https://" + r.host() + "/" + r.pathPrefix() + ".git"
}

// ParseRepoRef accepts a repository URL on any Git host (https://host/owner/repo,
// host/owner/repo, git@host:owner/repo.git), a GitHub owner/repo shorthand, or
// a full URL with a ref suffix (/tree/<ref>, /-/tree/<ref>,
// /releases/tag/<tag>, /-/tags/<tag>, or @<ref>). ref is the explicit -ref
// flag value; when both carry a ref they must agree. Non-GitHub hosts also
// accept nested group namespaces such as gitlab.com/acme/plugins/demo.
func ParseRepoRef(raw, ref string) (RepoRef, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return RepoRef{}, errors.New("repo: empty repository")
	}
	ref = strings.TrimSpace(ref)

	var host string
	switch {
	case strings.HasPrefix(s, "git@"):
		rest := strings.TrimPrefix(s, "git@")
		h, p, ok := strings.Cut(rest, ":")
		if !ok || !validHost(strings.ToLower(h)) {
			return RepoRef{}, fmt.Errorf("repo: invalid git SSH URL %q", raw)
		}
		s = "https://" + h + "/" + strings.TrimPrefix(p, "/")
	case strings.HasPrefix(s, "http://"), strings.HasPrefix(s, "https://"):
		// absolute URL
	default:
		first, _, _ := strings.Cut(s, "/")
		if isHostLike(first) {
			s = "https://" + s
		}
	}

	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil {
			return RepoRef{}, fmt.Errorf("repo: parse %q: %w", raw, err)
		}
		host = strings.ToLower(u.Hostname())
		if !validHost(host) {
			return RepoRef{}, fmt.Errorf("repo: invalid host in %q", raw)
		}
		if u.User != nil {
			return RepoRef{}, fmt.Errorf("repo: %q must not embed credentials in the URL", raw)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return RepoRef{}, fmt.Errorf("repo: %q must not carry a query or fragment", raw)
		}
		return finishRepoRef(host, splitPath(u.Path), ref, raw)
	}

	return finishRepoRef(defaultRepoHost, splitPath(s), ref, raw)
}

func parseRepoPath(parts []string, raw string, allowNested bool) (owner, repo, urlRef string, err error) {
	if len(parts) < 2 {
		return "", "", "", fmt.Errorf("repo: %q is missing owner/repo", raw)
	}
	work := append([]string(nil), parts...)
	if at := strings.LastIndex(work[len(work)-1], "@"); at > 0 {
		suffixRef := work[len(work)-1][at+1:]
		work[len(work)-1] = work[len(work)-1][:at]
		urlRef = suffixRef
	}

	// Strip a known ref suffix, leaving only the namespace/repo segments.
	for i := 2; i < len(work); i++ {
		var rest int
		switch {
		case work[i] == "tree":
			rest = i + 1
		case work[i] == "releases" && i+1 < len(work) && work[i+1] == "tag":
			rest = i + 2
		case work[i] == "-" && i+1 < len(work) && (work[i+1] == "tree" || work[i+1] == "tags"):
			rest = i + 2
		default:
			continue
		}
		if rest >= len(work) {
			return "", "", "", fmt.Errorf("repo: %q is missing ref after %q", raw, strings.Join(work[i:rest], "/"))
		}
		pathRef := strings.Join(work[rest:], "/")
		if urlRef != "" && urlRef != pathRef {
			return "", "", "", fmt.Errorf("repo: conflicting refs in %q (%q vs %q)", raw, pathRef, urlRef)
		}
		urlRef = pathRef
		work = work[:i]
		break
	}

	if !allowNested && len(work) != 2 {
		return "", "", "", fmt.Errorf("repo: unexpected path in %q (want /owner/repo, /tree/<ref>, /-/tree/<ref>, or /releases/tag/<tag>)", raw)
	}
	if len(work) < 2 {
		return "", "", "", fmt.Errorf("repo: %q is missing owner/repo", raw)
	}
	owner = strings.Join(work[:len(work)-1], "/")
	repo = work[len(work)-1]
	return owner, repo, urlRef, nil
}

func splitPath(p string) []string {
	var out []string
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg == "" {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func finishRepoRef(host string, parts []string, ref, raw string) (RepoRef, error) {
	owner, repo, urlRef, err := parseRepoPath(parts, raw, !isGitHubHost(host))
	if err != nil {
		return RepoRef{}, err
	}
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSuffix(strings.TrimSpace(repo), ".git")
	if !validOwnerPath(owner) || !validRepoSegment(repo) {
		return RepoRef{}, fmt.Errorf("repo: invalid owner/repo in %q", raw)
	}
	if ref != "" && urlRef != "" && ref != urlRef {
		return RepoRef{}, fmt.Errorf("repo: -ref %q conflicts with repository URL ref %q", ref, urlRef)
	}
	if ref == "" {
		ref = urlRef
	}
	if ref != "" {
		if !validRepoRef(ref) {
			return RepoRef{}, fmt.Errorf("repo: invalid ref %q", ref)
		}
	}
	if isGitHubHost(host) {
		host = ""
	}
	return RepoRef{Host: host, Owner: owner, Repo: repo, Ref: ref}, nil
}

func validHost(host string) bool {
	if host == "" || len(host) > 253 || strings.Contains(host, "..") {
		return false
	}
	return hostPattern.MatchString(host)
}

func isHostLike(seg string) bool {
	return seg == "localhost" || strings.Contains(seg, ".")
}

func validOwnerPath(owner string) bool {
	if owner == "" {
		return false
	}
	for _, seg := range strings.Split(owner, "/") {
		if !validRepoSegment(seg) {
			return false
		}
	}
	return true
}

func validRepoSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return repoSegmentPattern.MatchString(s)
}

func validRepoRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "/") || strings.Contains(ref, "//") {
		return false
	}
	for _, seg := range strings.Split(ref, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return repoRefPattern.MatchString(ref)
}

// NormalizeCloneURL turns an owner/repo or host/owner/repo shorthand into an
// HTTPS git URL; full URLs and git@ remotes are returned unchanged.
func NormalizeCloneURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") || strings.HasPrefix(s, "git@") {
		return s
	}
	first, _, _ := strings.Cut(s, "/")
	if isHostLike(first) {
		return "https://" + s
	}
	return "https://" + defaultRepoHost + "/" + s
}

// ArchiveURL returns the native archive download URL for known Git hosts:
//
//   - GitHub: public /archive/<ref>.zip, or API /zipball/<ref> with a token;
//   - GitLab: /api/v4/projects/<path>/repository/archive.zip?sha=<ref>
//     (works for both public projects and PRIVATE-TOKEN authenticated ones);
//   - Gitee: /repository/archive/<ref>.zip for public projects;
//   - Gitea / Forgejo / Codeberg: /archive/<ref>.zip.
//
// It returns "" for unknown or self-hosted hosts, and for Gitee with a token
// (where HTTP auth requires a token in the URL); DownloadRepoArchive then
// falls back to an authenticated shallow git fetch via downloadRepoGit.
func (r RepoRef) ArchiveURL(token string) string {
	ref := r.Ref
	if ref == "" {
		ref = "HEAD"
	}
	escapedRef := escapeRef(ref)
	prefix := r.pathPrefix()
	hasToken := strings.TrimSpace(token) != ""
	switch r.kind() {
	case hostGitHub:
		if hasToken {
			return fmt.Sprintf("%s/repos/%s/zipball/%s", githubAPIBase, prefix, escapedRef)
		}
		return fmt.Sprintf("%s/%s/archive/%s.zip", githubWebBase, prefix, escapedRef)
	case hostGitLab:
		return fmt.Sprintf("%s/api/v4/projects/%s/repository/archive.zip?sha=%s",
			archiveBase(r.host()), url.PathEscape(prefix), url.QueryEscape(ref))
	case hostGitee:
		if hasToken {
			return ""
		}
		return fmt.Sprintf("%s/%s/repository/archive/%s.zip", archiveBase(r.host()), prefix, escapedRef)
	case hostGitea:
		return fmt.Sprintf("%s/%s/archive/%s.zip", archiveBase(r.host()), prefix, escapedRef)
	default:
		return ""
	}
}

// escapeRef escapes each path segment of a ref while keeping its slashes.
func escapeRef(ref string) string {
	segs := strings.Split(ref, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

// DownloadRepoArchive downloads the repository archive for ref into destZip.
// Known hosts use their native HTTP archive endpoint; unknown hosts and
// authenticated Gitee repositories use a shallow git fetch and re-package the
// checked-out tree as a zip archive.
func DownloadRepoArchive(ctx context.Context, ref RepoRef, token, destZip string) error {
	archiveURL := ref.ArchiveURL(token)
	if archiveURL == "" {
		return downloadRepoGit(ctx, ref, token, destZip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return fmt.Errorf("repo %s: build request: %w", ref, err)
	}
	req.Header.Set("User-Agent", "dragz-assemble-plugin")
	if t := strings.TrimSpace(token); t != "" {
		switch ref.kind() {
		case hostGitHub:
			req.Header.Set("Authorization", "Bearer "+t)
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		case hostGitLab:
			req.Header.Set("PRIVATE-TOKEN", t)
		case hostGitea:
			req.Header.Set("Authorization", "token "+t)
		}
	}
	resp, err := repoHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("repo %s: download: %w", ref, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		hint := " (check owner/repo and ref; private repositories need -token or DZB_TOKEN)"
		if ref.isGitHub() {
			hint = " (check owner/repo and ref; private repositories need -token or GITHUB_TOKEN)"
		}
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			msg = ": " + msg
		}
		return fmt.Errorf("repo %s: HTTP %d%s%s", ref, resp.StatusCode, hint, msg)
	}

	out, err := os.OpenFile(destZip, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		return fmt.Errorf("repo %s: save archive: %w", ref, err)
	}
	return out.Close()
}

func gitAuthHeader(host, token string) string {
	if host == "gitee.com" || strings.HasSuffix(host, ".gitee.com") {
		return "Authorization: token " + token
	}
	return "Authorization: Bearer " + token
}

func downloadRepoGit(ctx context.Context, ref RepoRef, token, destZip string) error {
	tmp, err := os.MkdirTemp("", "dragz-repo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		return err
	}
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if t := strings.TrimSpace(token); t != "" {
		// Pass credentials via git config environment rather than argv/URL so
		// tokens never appear in process listings or error messages.
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0="+gitAuthHeader(ref.host(), t),
		)
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	target := ref.Ref
	if target == "" {
		target = "HEAD"
	}
	for _, args := range [][]string{
		{"-C", repoDir, "init", "-q"},
		{"-C", repoDir, "remote", "add", "origin", gitRemoteForRef(ref)},
	} {
		if err := run(args...); err != nil {
			return fmt.Errorf("repo %s: %w", ref, err)
		}
	}
	if err := run("-C", repoDir, "fetch", "--depth", "1", "--quiet", "origin", target); err != nil {
		// Some hosts reject shallow fetch of an arbitrary commit SHA; retry with
		// an explicit ref fetch and then a full fetch as a last resort.
		if err2 := run("-C", repoDir, "fetch", "--quiet", "origin", target); err2 != nil {
			return fmt.Errorf("repo %s: %w", ref, err)
		}
	}
	if err := run("-C", repoDir, "checkout", "--quiet", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("repo %s: %w", ref, err)
	}
	return zipGitTree(repoDir, destZip)
}

func zipGitTree(root, destZip string) error {
	out, err := os.OpenFile(destZip, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		zipName := "repo/" + filepath.ToSlash(rel)
		if d.IsDir() {
			zipName += "/"
		}
		w, err := zw.Create(zipName)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		zw.Close()
		out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
