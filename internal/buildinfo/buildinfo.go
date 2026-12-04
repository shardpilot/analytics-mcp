package buildinfo

import "strings"

const ServiceName = "analytics-mcp"

var (
	Version = "dev"
	Commit  = "unknown"
	BuiltAt = "unknown"
)

type Info struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	BuiltAt string `json:"built_at,omitempty"`
}

func Current() Info {
	return Info{
		Service: ServiceName,
		Version: strings.TrimSpace(Version),
		Commit:  strings.TrimSpace(Commit),
		BuiltAt: strings.TrimSpace(BuiltAt),
	}
}

func (i Info) VersionString() string {
	if version := strings.TrimSpace(i.Version); version != "" {
		return version
	}
	if commit := ShortCommit(i.Commit); commit != "" {
		return commit
	}
	return "dev"
}

func ShortCommit(commit string) string {
	commit = strings.TrimSpace(commit)
	if commit == "" || commit == "unknown" {
		return ""
	}
	if len(commit) <= 12 {
		return commit
	}
	return commit[:12]
}
