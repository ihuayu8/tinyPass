package docker

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
)

const dockerHubIndexServer = "https://index.docker.io/v1/"

// HasCredentials reports whether auth contains usable registry credentials.
func (a *RegistryAuth) HasCredentials() bool {
	if a == nil {
		return false
	}
	return strings.TrimSpace(a.Username) != "" || strings.Trim(a.Password, "\r\n") != ""
}

// Normalized returns a sanitized copy of RegistryAuth with a clean serveraddress suitable
// for Docker Engine X-Registry-Auth headers and Swarm worker credential distribution.
func (a *RegistryAuth) Normalized(imageRef string) *RegistryAuth {
	if !a.HasCredentials() {
		return nil
	}
	server := NormalizeRegistryServerAddress(a.ServerAddress)
	if server == "" && strings.TrimSpace(imageRef) != "" {
		host, _ := ParseImageRegistry(imageRef)
		server = NormalizeRegistryServerAddress(host)
	}
	return &RegistryAuth{
		Username:      strings.TrimSpace(a.Username),
		Password:      strings.Trim(a.Password, "\r\n"),
		ServerAddress: server,
	}
}

// EncodeRegistryAuthHeader encodes normalized credentials into Docker Engine's base64url X-Registry-Auth header.
func EncodeRegistryAuthHeader(auth *RegistryAuth, imageRef string) string {
	norm := auth.Normalized(imageRef)
	if norm == nil {
		return ""
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	return base64.URLEncoding.EncodeToString(raw)
}

func canonicalRegistryHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "", "docker.io", "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com", "hub.docker.com":
		if h == "" {
			return ""
		}
		return "docker.io"
	case "cnb.cool":
		// CNB's OCI registry endpoint is always docker.cnb.cool even when users paste cnb.cool.
		return "docker.cnb.cool"
	default:
		return h
	}
}

// NormalizeRegistryServerAddress converts user-supplied registry URLs (such as
// "https://docker.cnb.cool/", "docker.cnb.cool/my-org", or "docker.io") into the
// canonical serveraddress expected by Docker Engine and Swarm workers.
func NormalizeRegistryServerAddress(raw string) string {
	host, _ := ParseRegistryTarget(raw)
	if host == "" {
		return ""
	}
	if host == "docker.io" {
		return dockerHubIndexServer
	}
	return host
}

// ParseRegistryTarget extracts a canonical lowercase registry host and optional path prefix
// from a configured registry ServerURL (e.g. "https://docker.cnb.cool/my-org/" -> "docker.cnb.cool", "my-org").
func ParseRegistryTarget(raw string) (host string, pathPrefix string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") {
		s = s[len("https://"):]
	} else if strings.HasPrefix(lower, "http://") {
		s = s[len("http://"):]
	}
	s = strings.TrimLeft(s, "/")
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "", ""
	}

	rawHost := s
	if slash := strings.Index(s, "/"); slash >= 0 {
		rawHost = s[:slash]
		pathPrefix = strings.Trim(strings.ToLower(s[slash+1:]), "/")
	}
	host = canonicalRegistryHost(rawHost)
	// Ignore registry API version suffixes like https://index.docker.io/v1/ or /v2/.
	if pathPrefix == "v1" || pathPrefix == "v2" {
		pathPrefix = ""
	}
	return host, pathPrefix
}

// ParseImageRegistry extracts the canonical registry host and repository path from a Docker image reference.
func ParseImageRegistry(imageRef string) (host string, repoPath string) {
	ref := strings.TrimSpace(imageRef)
	if ref == "" {
		return "", ""
	}
	// Strip digest (@sha256:...)
	if at := strings.Index(ref, "@"); at >= 0 {
		ref = ref[:at]
	}
	// Strip tag (:tag) only when ":" appears after the last "/" so host:port is preserved.
	lastSlash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > lastSlash {
		ref = ref[:colon]
	}
	ref = strings.Trim(ref, "/")
	if ref == "" {
		return "", ""
	}

	parts := strings.SplitN(ref, "/", 2)
	if len(parts) == 2 && isExplicitRegistryHost(parts[0]) {
		return canonicalRegistryHost(parts[0]), strings.ToLower(strings.Trim(parts[1], "/"))
	}
	return "docker.io", strings.ToLower(ref)
}

func isExplicitRegistryHost(segment string) bool {
	s := strings.ToLower(strings.TrimSpace(segment))
	return s == "localhost" || strings.Contains(s, ".") || strings.Contains(s, ":")
}

// MatchRegistryForImage selects the best matching configured private registry for imageRef.
// Exact host + longest matching repository path prefix wins; falls back to host-level match.
func MatchRegistryForImage(imageRef string, registries []store.Registry) *store.Registry {
	imgHost, imgPath := ParseImageRegistry(imageRef)
	if imgHost == "" || len(registries) == 0 {
		return nil
	}
	var best *store.Registry
	bestScore := -1
	for i := range registries {
		r := &registries[i]
		if strings.TrimSpace(r.Username) == "" && strings.Trim(r.Password, "\r\n") == "" {
			continue
		}
		regHost, regPrefix := ParseRegistryTarget(r.ServerURL)
		if regHost == "" || regHost != imgHost {
			continue
		}
		score := 0
		if regPrefix != "" {
			if imgPath == regPrefix || strings.HasPrefix(imgPath, regPrefix+"/") {
				score = len(regPrefix) + 1
			} else {
				continue
			}
		}
		if score > bestScore {
			bestScore = score
			best = r
		}
	}
	return best
}

// BuildDockerConfigJSON builds a Docker CLI config.json payload containing auth entries
// for all supplied registries, used as an ephemeral DOCKER_CONFIG during docker compose pulls.
func BuildDockerConfigJSON(auths []RegistryAuth) ([]byte, error) {
	entries := make(map[string]map[string]string)
	for i := range auths {
		norm := auths[i].Normalized("")
		if norm == nil || norm.ServerAddress == "" {
			continue
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(norm.Username + ":" + norm.Password))
		entries[norm.ServerAddress] = map[string]string{"auth": encoded}
		// Docker CLI checks both docker.io and https://index.docker.io/v1/ in different versions.
		if norm.ServerAddress == dockerHubIndexServer {
			entries["docker.io"] = map[string]string{"auth": encoded}
		}
	}
	if len(entries) == 0 {
		return nil, nil
	}
	return json.Marshal(map[string]any{"auths": entries})
}
