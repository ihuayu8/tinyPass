package queue

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

var crossRefPattern = regexp.MustCompile(`\$\{\{\s*([a-zA-Z0-9_.-]+)\.([a-zA-Z0-9_]+)\s*\}\}`)

type envPair struct {
	key string
	val string
}

func parseEnvOrdered(raw string) []envPair {
	var out []envPair
	idxByKey := map[string]int{}
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if idx, exists := idxByKey[k]; exists {
			out[idx].val = v
		} else {
			idxByKey[k] = len(out)
			out = append(out, envPair{key: k, val: v})
		}
	}
	return out
}

func parseEnvMap(raw string) map[string]string {
	m := map[string]string{}
	for _, p := range parseEnvOrdered(raw) {
		m[p.key] = p.val
	}
	return m
}

func defaultServicePort(svc *store.Service) int {
	switch strings.ToLower(svc.DBEngine) {
	case "postgres":
		return 5432
	case "mysql", "mariadb":
		return 3306
	case "redis":
		return 6379
	case "mongo":
		return 27017
	}
	for _, p := range svc.Ports {
		if p.ContainerPort > 0 {
			return p.ContainerPort
		}
	}
	return 80
}

func buildDatabaseURL(svc *store.Service) string {
	host := docker.ContainerNameForService(svc)
	port := defaultServicePort(svc)
	user := url.QueryEscape(svc.DBUser)
	pass := url.QueryEscape(svc.DBPassword)
	switch strings.ToLower(svc.DBEngine) {
	case "postgres":
		return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", user, pass, host, port, svc.DBName)
	case "mysql", "mariadb":
		return fmt.Sprintf("mysql://%s:%s@%s:%d/%s", user, pass, host, port, svc.DBName)
	case "redis":
		if svc.DBPassword != "" {
			return fmt.Sprintf("redis://:%s@%s:%d/0", pass, host, port)
		}
		return fmt.Sprintf("redis://%s:%d/0", host, port)
	case "mongo":
		return fmt.Sprintf("mongodb://%s:%s@%s:%d/%s?authSource=admin", user, pass, host, port, svc.DBName)
	default:
		return ""
	}
}

func lookupSiblingValue(sib *store.Service, key string) (string, bool) {
	envMap := parseEnvMap(sib.EnvVars)
	switch strings.ToUpper(key) {
	case "HOST":
		return docker.ContainerNameForService(sib), true
	case "ALIAS":
		return docker.SanitizeServiceDNSName(sib.Name), true
	case "PORT":
		return strconv.Itoa(defaultServicePort(sib)), true
	case "DATABASE_URL":
		if u := buildDatabaseURL(sib); u != "" {
			return u, true
		}
		if v, ok := envMap["DATABASE_URL"]; ok {
			return v, true
		}
	case "DB_NAME":
		if sib.DBName != "" {
			return sib.DBName, true
		}
	case "DB_USER":
		if sib.DBUser != "" {
			return sib.DBUser, true
		}
	case "DB_PASSWORD":
		if sib.DBPassword != "" {
			return sib.DBPassword, true
		}
	case "DB_ENGINE":
		if sib.DBEngine != "" {
			return sib.DBEngine, true
		}
	}
	if v, ok := envMap[key]; ok {
		return v, true
	}
	return "", false
}

// ResolveEnvVars merges environment-level shared .env with service-level .env (service wins),
// then expands cross-service references like ${{postgres.DATABASE_URL}}, ${{redis.HOST}}, or ${{shared.KEY}}.
func ResolveEnvVars(sharedEnv, serviceEnv string, siblings []store.Service) (string, []string) {
	sharedMap := parseEnvMap(sharedEnv)
	merged := parseEnvOrdered(sharedEnv)
	idxByKey := make(map[string]int, len(merged))
	for i, p := range merged {
		idxByKey[p.key] = i
	}
	for _, p := range parseEnvOrdered(serviceEnv) {
		if idx, exists := idxByKey[p.key]; exists {
			merged[idx].val = p.val
		} else {
			idxByKey[p.key] = len(merged)
			merged = append(merged, p)
		}
	}

	// Build lookup index for siblings by exact lowercase name and sanitized DNS alias.
	sibByName := make(map[string]*store.Service, len(siblings)*2)
	for i := range siblings {
		s := &siblings[i]
		sibByName[strings.ToLower(strings.TrimSpace(s.Name))] = s
		sibByName[strings.ToLower(docker.SanitizeServiceDNSName(s.Name))] = s
	}

	resolvedSet := map[string]bool{}
	var resolvedRefs []string
	recordRef := func(ref string) {
		if !resolvedSet[ref] {
			resolvedSet[ref] = true
			resolvedRefs = append(resolvedRefs, ref)
		}
	}

	for i := range merged {
		merged[i].val = crossRefPattern.ReplaceAllStringFunc(merged[i].val, func(match string) string {
			sub := crossRefPattern.FindStringSubmatch(match)
			if len(sub) != 3 {
				return match
			}
			target := strings.ToLower(strings.TrimSpace(sub[1]))
			key := strings.TrimSpace(sub[2])
			if target == "shared" || target == "env" {
				if v, ok := sharedMap[key]; ok {
					recordRef(sub[1] + "." + key)
					return v
				}
				return match
			}
			if sib, ok := sibByName[target]; ok {
				if v, found := lookupSiblingValue(sib, key); found {
					recordRef(sub[1] + "." + key)
					return v
				}
			}
			return match
		})
	}

	lines := make([]string, 0, len(merged))
	for _, p := range merged {
		lines = append(lines, p.key+"="+p.val)
	}
	return strings.Join(lines, "\n"), resolvedRefs
}

func (m *Manager) prepareServiceForDeploy(ctx context.Context, svc *store.Service, logFn func(string)) *store.Service {
	if svc == nil || m.store == nil {
		return svc
	}
	var sharedEnv string
	if svc.EnvironmentID != "" {
		if env, err := m.store.GetEnvironmentByID(ctx, svc.EnvironmentID); err == nil && env != nil {
			sharedEnv = env.SharedEnv
		}
	}
	allProjSvcs, err := m.store.ListServicesByProject(ctx, svc.ProjectID)
	if err != nil {
		allProjSvcs = nil
	}
	// Prefer siblings in the same environment first, then fallback to other project services.
	var sameEnv, otherEnv []store.Service
	for _, s := range allProjSvcs {
		if s.ID == svc.ID {
			continue
		}
		if s.EnvironmentID == svc.EnvironmentID {
			sameEnv = append(sameEnv, s)
		} else {
			otherEnv = append(otherEnv, s)
		}
	}
	// Put otherEnv first so sameEnv overwrites in sibByName map.
	siblings := append(otherEnv, sameEnv...)

	mergedEnv, refs := ResolveEnvVars(sharedEnv, svc.EnvVars, siblings)
	if mergedEnv == svc.EnvVars && len(refs) == 0 {
		return svc
	}
	cp := *svc
	cp.EnvVars = mergedEnv
	if logFn != nil {
		if strings.TrimSpace(sharedEnv) != "" {
			logFn("==> Merged environment shared .env variables")
		}
		if len(refs) > 0 {
			logFn("==> Resolved cross-service references: " + strings.Join(refs, ", "))
		}
	}
	return &cp
}
