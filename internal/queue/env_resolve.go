package queue

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

var exprRefPattern = regexp.MustCompile(`\$\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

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

func sanitizeEnvValue(val string) string {
	if !strings.ContainsAny(val, "\r\n") {
		return val
	}
	val = strings.ReplaceAll(val, "\r\n", "\n")
	val = strings.ReplaceAll(val, "\r", "\n")
	return strings.ReplaceAll(val, "\n", `\n`)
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
		return docker.ContainerNameForService(sib), true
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
	return ResolveEnvVarsWithConfigMaps(sharedEnv, "", serviceEnv, siblings, nil)
}

// ResolveEnvVarsWithConfigMaps merges shared .env, ConfigMap envFrom pairs, and service-level .env
// (precedence: serviceEnv > envFromEnv > sharedEnv), then expands cross-service references as well as
// ConfigMap/Secret references (${{cm.<name>.<key>}} and ${{secret.<name>.<key>}}).
// configMaps should be ordered from lowest to highest scope precedence (global -> project -> environment).
func ResolveEnvVarsWithConfigMaps(sharedEnv, envFromEnv, serviceEnv string, siblings []store.Service, configMaps []store.ConfigMap) (string, []string) {
	sharedMap := parseEnvMap(sharedEnv)
	merged := parseEnvOrdered(sharedEnv)
	idxByKey := make(map[string]int, len(merged))
	for i, p := range merged {
		idxByKey[p.key] = i
	}
	overlay := func(raw string) {
		for _, p := range parseEnvOrdered(raw) {
			if idx, exists := idxByKey[p.key]; exists {
				merged[idx].val = p.val
			} else {
				idxByKey[p.key] = len(merged)
				merged = append(merged, p)
			}
		}
	}
	overlay(envFromEnv)
	overlay(serviceEnv)

	// Build lookup index for siblings by exact lowercase name and sanitized DNS alias.
	sibByName := make(map[string]*store.Service, len(siblings)*2)
	for i := range siblings {
		s := &siblings[i]
		if id := s.CustomLabels["tinypass.cross_ref"]; id != "" {
			sibByName["cross."+strings.ToLower(id)] = s
			continue
		}
		sibByName[strings.ToLower(strings.TrimSpace(s.Name))] = s
		if !strings.HasPrefix(strings.ToLower(s.Name), "cross.") {
			sibByName[strings.ToLower(docker.SanitizeServiceDNSName(s.Name))] = s
		}
	}

	// Build lookup index for ConfigMaps/Secrets (later items override earlier ones for scope precedence).
	cmByKindName := make(map[string]*store.ConfigMap, len(configMaps))
	cmByName := make(map[string]*store.ConfigMap, len(configMaps))
	nameSet := make(map[string]bool, len(configMaps))
	for i := range configMaps {
		cm := &configMaps[i]
		lname := strings.ToLower(strings.TrimSpace(cm.Name))
		if lname == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(cm.Kind))
		if kind != "secret" {
			kind = "config"
		}
		cmByKindName[kind+":"+lname] = cm
		cmByName[lname] = cm
		nameSet[lname] = true
	}
	cmNamesByLen := make([]string, 0, len(nameSet))
	for n := range nameSet {
		cmNamesByLen = append(cmNamesByLen, n)
	}
	sort.Slice(cmNamesByLen, func(i, j int) bool {
		if len(cmNamesByLen[i]) != len(cmNamesByLen[j]) {
			return len(cmNamesByLen[i]) > len(cmNamesByLen[j])
		}
		return cmNamesByLen[i] < cmNamesByLen[j]
	})

	pickCM := func(wantKind, lowerName string) *store.ConfigMap {
		if cm, ok := cmByKindName[wantKind+":"+lowerName]; ok {
			return cm
		}
		if cm, ok := cmByName[lowerName]; ok {
			return cm
		}
		return nil
	}

	lookupConfigMapExpr := func(wantKind, rest string) (string, bool) {
		if name, key, ok := strings.Cut(rest, "."); ok && name != "" && key != "" {
			if cm := pickCM(wantKind, strings.ToLower(name)); cm != nil {
				if v, exists := cm.Data[key]; exists {
					return sanitizeEnvValue(v), true
				}
			}
		}
		lowerRest := strings.ToLower(rest)
		for _, lname := range cmNamesByLen {
			prefix := lname + "."
			if strings.HasPrefix(lowerRest, prefix) && len(rest) > len(prefix) {
				key := rest[len(prefix):]
				if cm := pickCM(wantKind, lname); cm != nil {
					if v, exists := cm.Data[key]; exists {
						return sanitizeEnvValue(v), true
					}
				}
			}
		}
		return "", false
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
		merged[i].val = exprRefPattern.ReplaceAllStringFunc(merged[i].val, func(match string) string {
			sub := exprRefPattern.FindStringSubmatch(match)
			if len(sub) != 2 {
				return match
			}
			expr := strings.TrimSpace(sub[1])
			lowerExpr := strings.ToLower(expr)

			if strings.HasPrefix(lowerExpr, "cm.") {
				if v, ok := lookupConfigMapExpr("config", expr[3:]); ok {
					recordRef(expr)
					return v
				}
				return match
			}
			if strings.HasPrefix(lowerExpr, "secret.") {
				if v, ok := lookupConfigMapExpr("secret", expr[7:]); ok {
					recordRef(expr)
					return v
				}
				return match
			}

			dotIdx := strings.LastIndex(expr, ".")
			if dotIdx <= 0 || dotIdx >= len(expr)-1 {
				return match
			}
			targetRaw := strings.TrimSpace(expr[:dotIdx])
			target := strings.ToLower(targetRaw)
			key := strings.TrimSpace(expr[dotIdx+1:])
			if target == "shared" || target == "env" {
				if v, ok := sharedMap[key]; ok {
					recordRef(targetRaw + "." + key)
					return v
				}
				return match
			}
			if sib, ok := sibByName[target]; ok {
				if v, found := lookupSiblingValue(sib, key); found {
					recordRef(targetRaw + "." + key)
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

func (m *Manager) prepareServiceForDeploy(ctx context.Context, svc *store.Service, logFn func(string)) (*store.Service, []docker.ResolvedConfigMount, map[string]int, error) {
	if svc == nil || m.store == nil {
		return svc, nil, nil, nil
	}
	var sharedEnv string
	allowed := map[string]bool{}
	if svc.EnvironmentID != "" {
		env, err := m.store.GetEnvironmentByID(ctx, svc.EnvironmentID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("load environment: %w", err)
		}
		sharedEnv = env.SharedEnv
		for _, id := range env.SharedServiceIDs {
			allowed[id] = true
		}
	}
	allProjSvcs, err := m.store.ListServicesByProject(ctx, svc.ProjectID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load project services: %w", err)
	}
	// Resolve automatic sibling references strictly within the target environment.
	var siblings []store.Service
	for _, s := range allProjSvcs {
		if s.ID != svc.ID && s.EnvironmentID == svc.EnvironmentID && !strings.HasPrefix(strings.ToLower(s.Name), "cross.") {
			if s.CustomLabels["tinypass.cross_ref"] != "" {
				cp := map[string]string{}
				for k, v := range s.CustomLabels {
					if k != "tinypass.cross_ref" {
						cp[k] = v
					}
				}
				s.CustomLabels = cp
			}
			siblings = append(siblings, s)
		} else if s.EnvironmentID != svc.EnvironmentID && allowed[s.ID] && s.NodeID == svc.NodeID {
			// Expose only the explicit stable-ID alias, never a short name.
			// Preserve the normal host reference through the existing resolver.
			siblings = append(siblings, s)
			siblings[len(siblings)-1].CustomLabels = map[string]string{"tinypass.cross_ref": s.ID}
		}
	}

	availableCMs, err := m.store.ListAvailableConfigMapsForService(ctx, svc.ProjectID, svc.EnvironmentID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load available configmaps: %w", err)
	}
	if svc.CustomLabels["tinypass.isolated_clone"] == "true" && svc.CustomLabels["tinypass.allow_shared_config"] != "true" {
		filtered := availableCMs[:0]
		for _, cm := range availableCMs {
			if cm.Scope == "environment" {
				filtered = append(filtered, cm)
			}
		}
		availableCMs = filtered
	}
	cmByID := make(map[string]*store.ConfigMap, len(availableCMs))
	for i := range availableCMs {
		cmByID[availableCMs[i].ID] = &availableCMs[i]
	}

	refs, err := m.store.ListServiceConfigRefs(ctx, svc.ID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load service configmap bindings: %w", err)
	}

	var envFromLines []string
	var configMounts []docker.ResolvedConfigMount
	appliedByRefID := make(map[string]int, len(refs))

	for _, ref := range refs {
		cm := cmByID[ref.ConfigMapID]
		if cm == nil {
			return nil, nil, nil, fmt.Errorf("bound configmap %q is unavailable in this environment", ref.ConfigMapID)
		}

		data := cm.Data
		effectiveVer := cm.CurrentVersion
		if ref.PinnedVersion > 0 {
			rev, rerr := m.store.GetConfigMapRevision(ctx, cm.ID, ref.PinnedVersion)
			if rerr != nil {
				return nil, nil, nil, fmt.Errorf("configmap %q pinned version v%d not found: %w", cm.Name, ref.PinnedVersion, rerr)
			}
			data = rev.Data
			effectiveVer = rev.Version
		}
		for k, v := range data {
			if strings.Contains(v, store.RequiredCloneValue) {
				return nil, nil, nil, fmt.Errorf("configmap %q key %q requires a fresh value", cm.Name, k)
			}
		}
		appliedByRefID[ref.ID] = effectiveVer

		keys := make([]string, 0, len(data))
		for k := range data {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		if ref.MountType == "build_secret" {
			content, ok := data[ref.SubKey]
			if !ok || cm.Kind != "secret" || !docker.ValidBuildSecretID(ref.MountPath) {
				return nil, nil, nil, fmt.Errorf("invalid build secret reference %q", cm.Name)
			}
			configMounts = append(configMounts, docker.ResolvedConfigMount{Kind: "build_secret", TargetPath: ref.MountPath, Content: content, ConfigMapID: cm.ID, ConfigMapName: cm.Name, Key: ref.SubKey, Version: effectiveVer})
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ref.MountType), "env_from") {
			prefix := strings.TrimSpace(ref.EnvPrefix)
			for _, k := range keys {
				envKey := prefix + k
				if strings.TrimSpace(envKey) == "" {
					continue
				}
				envFromLines = append(envFromLines, envKey+"="+sanitizeEnvValue(data[k]))
			}
			if logFn != nil {
				logFn(fmt.Sprintf("==> Bound %s %q (v%d) as envFrom (%d keys)", cm.Kind, cm.Name, effectiveVer, len(keys)))
			}
			continue
		}

		mountPath := strings.TrimSpace(ref.MountPath)
		if mountPath == "" {
			return nil, nil, nil, fmt.Errorf("configmap %q file mount requires a non-empty mount_path", cm.Name)
		}
		subKey := strings.TrimSpace(ref.SubKey)
		if subKey != "" {
			content, ok := data[subKey]
			if !ok {
				return nil, nil, nil, fmt.Errorf("configmap %q (v%d) does not contain key %q", cm.Name, effectiveVer, subKey)
			}
			configMounts = append(configMounts, docker.ResolvedConfigMount{
				ConfigMapID:      cm.ID,
				ConfigMapName:    cm.Name,
				Kind:             cm.Kind,
				Version:          effectiveVer,
				Key:              subKey,
				TargetPath:       mountPath,
				Content:          content,
				FileMode:         ref.FileMode,
				TargetSubService: ref.TargetSubService,
			})
			if logFn != nil {
				logFn(fmt.Sprintf("==> Mounted %s %q (v%d) key %q -> %s", cm.Kind, cm.Name, effectiveVer, subKey, mountPath))
			}
		} else {
			for _, k := range keys {
				if strings.Contains(k, "/") || strings.Contains(k, "\\") || k == "." || k == ".." {
					return nil, nil, nil, fmt.Errorf("configmap %q contains unsafe file key %q", cm.Name, k)
				}
				configMounts = append(configMounts, docker.ResolvedConfigMount{
					ConfigMapID:      cm.ID,
					ConfigMapName:    cm.Name,
					Kind:             cm.Kind,
					Version:          effectiveVer,
					Key:              k,
					TargetPath:       path.Join(mountPath, k),
					Content:          data[k],
					FileMode:         ref.FileMode,
					TargetSubService: ref.TargetSubService,
				})
			}
			if logFn != nil {
				logFn(fmt.Sprintf("==> Mounted %s %q (v%d) directory (%d files) -> %s", cm.Kind, cm.Name, effectiveVer, len(keys), mountPath))
			}
		}
	}

	envFromRaw := strings.Join(envFromLines, "\n")
	mergedEnv, resolvedExprs := ResolveEnvVarsWithConfigMaps(sharedEnv, envFromRaw, svc.EnvVars, siblings, availableCMs)
	for _, pair := range parseEnvOrdered(mergedEnv) {
		if exprRefPattern.MatchString(pair.val) || strings.Contains(pair.val, store.RequiredCloneValue) {
			return nil, nil, nil, fmt.Errorf("unresolved environment reference or missing cloned value: %s", pair.key)
		}
	}
	if strings.Contains(svc.ComposeYAML, store.RequiredCloneValue) {
		return nil, nil, nil, fmt.Errorf("Compose requires fresh cloned environment values")
	}
	if strings.Contains(svc.BuildArgs, store.RequiredCloneValue) {
		return nil, nil, nil, fmt.Errorf("build args require fresh values")
	}
	for _, f := range svc.FileMounts {
		if strings.Contains(f.Content, store.RequiredCloneValue) {
			return nil, nil, nil, fmt.Errorf("file mount %q requires fresh content", f.MountPath)
		}
	}

	if mergedEnv == svc.EnvVars && len(resolvedExprs) == 0 {
		return svc, configMounts, appliedByRefID, nil
	}
	cp := *svc
	cp.EnvVars = mergedEnv
	if logFn != nil {
		if strings.TrimSpace(sharedEnv) != "" {
			logFn("==> Merged environment shared .env variables")
		}
		if len(resolvedExprs) > 0 {
			logFn("==> Resolved dynamic references: " + strings.Join(resolvedExprs, ", "))
		}
	}
	return &cp, configMounts, appliedByRefID, nil
}
