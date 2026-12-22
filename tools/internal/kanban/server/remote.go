package server

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	remoteHost    = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
	remoteSegment = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	scpRemote     = regexp.MustCompile(`^(?:[^@/\s]+@)?([^:/\s]+):(.+)$`)
)

// sshWebHosts are the SSH-over-443 hosts whose web pages live on the main domain.
var sshWebHosts = map[string]string{
	"ssh.github.com":       "github.com",
	"altssh.gitlab.com":    "gitlab.com",
	"altssh.bitbucket.org": "bitbucket.org",
}

// originCommitURL is the board view's commit_url: a link template with a {sha} placeholder for
// the project's origin remote, or "" when there is none or its host is not recognized.
func originCommitURL(root string) string {
	out, err := runGit(root, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return commitTemplate(strings.TrimSpace(out))
}

// commitTemplate turns a remote URL (https, ssh, or scp-like git@host:path) into a commit link
// template for GitHub, GitLab, or Bitbucket Cloud. Credentials and SSH ports never reach the
// result: it is rebuilt from the host and the repository path alone.
func commitTemplate(remote string) string {
	scheme, host, path := "https", "", ""
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http":
			scheme, host = strings.ToLower(u.Scheme), u.Host // u.Host never holds the userinfo
		case "ssh", "git", "git+ssh", "ssh+git":
			host = u.Hostname() // an SSH port is not the web port
		default:
			return ""
		}
		path = u.Path
	} else {
		m := scpRemote.FindStringSubmatch(remote)
		if m == nil || !strings.Contains(m[1], ".") {
			return "" // a local path such as C:\repo or ../repo
		}
		host, path = m[1], m[2]
	}
	host = strings.ToLower(host)
	if web, ok := sshWebHosts[host]; ok {
		host = web
	}
	if !remoteHost.MatchString(host) {
		return ""
	}
	path = strings.Trim(path, "/")
	path = strings.Trim(strings.TrimSuffix(path, ".git"), "/")
	segs := strings.Split(path, "/")
	if len(segs) < 2 {
		return ""
	}
	for _, s := range segs {
		if !remoteSegment.MatchString(s) || s == "." || s == ".." {
			return ""
		}
	}
	base := scheme + "://" + host + "/" + path
	name := host
	if i := strings.IndexByte(name, ':'); i >= 0 {
		name = name[:i]
	}
	switch {
	case name == "bitbucket.org":
		return base + "/commits/{sha}"
	case strings.Contains(name, "gitlab"):
		return base + "/-/commit/{sha}"
	case strings.Contains(name, "github"):
		return base + "/commit/{sha}"
	}
	return ""
}
