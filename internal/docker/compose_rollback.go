package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/tinypass/tinypass/internal/store"
	"go.yaml.in/yaml/v3"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func composeModelHash(ctx context.Context, dir string, env, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", append(append([]string{}, args...), "config", "--format", "json")...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	raw, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("cannot resolve compose release")
	}
	var model any
	if err = json.Unmarshal(raw, &model); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(model)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(canonical)
	return hex.EncodeToString(h[:]), nil
}
func (e *Executor) composeImageIDs(ctx context.Context, project string) (map[string]string, error) {
	cs, err := e.client.ListContainers(ctx, true)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range cs {
		if c.Labels["com.docker.compose.project"] != project || c.Labels["com.docker.compose.oneoff"] == "True" {
			continue
		}
		name := c.Labels["com.docker.compose.service"]
		if name == "" {
			continue
		}
		ins, err := e.client.InspectContainer(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		id := ins.Image
		if !strings.HasPrefix(id, "sha256:") || len(id) != 71 {
			return nil, fmt.Errorf("cannot identify exact image for %s", name)
		}
		if prior := out[name]; prior != "" && prior != id {
			return nil, fmt.Errorf("compose service %s has mixed image revisions", name)
		}
		out[name] = id
	}
	return out, nil
}
func (e *Executor) rollbackCompose(ctx context.Context, svc *store.Service, depID string, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	stackRoot := filepath.Join(e.dataDir, "stacks", svc.ID)
	history := filepath.Join(e.dataDir, "compose-history", svc.ID, sanitizeName(opts.ComposeRollbackID))
	raw, err := os.ReadFile(filepath.Join(history, "manifest.json"))
	if err != nil {
		return "", "", "", fmt.Errorf("historical stack manifest unavailable: %w", err)
	}
	var m composeDeploymentManifest
	if err = json.Unmarshal(raw, &m); err != nil {
		return "", "", "", err
	}
	if m.ModelHash == "" || len(m.Images) == 0 {
		return "", "", "", fmt.Errorf("historical stack has no immutable local image identities")
	}
	file, err := composePathWithinStack(stackRoot, m.Path)
	if err != nil {
		return "", "", "", err
	}
	want, err := os.ReadFile(filepath.Join(history, "compose.yml"))
	if err != nil {
		return "", "", "", err
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != string(want) {
		return "", "", "", fmt.Errorf("historical compose source changed")
	}
	proj := composeProjectName(svc)
	args := []string{"compose", "-p", proj, "-f", file}
	var override map[string]any = map[string]any{}
	if m.Override {
		path := m.OverridePath
		if path == "" {
			path = filepath.Join(filepath.Dir(m.Path), "docker-compose.tinypass.yml")
		}
		ov, err := composePathWithinStack(stackRoot, path)
		if err != nil {
			return "", "", "", err
		}
		got, err := os.ReadFile(ov)
		if err != nil {
			return "", "", "", err
		}
		want, err := os.ReadFile(filepath.Join(history, "override.yml"))
		if err != nil || string(got) != string(want) {
			return "", "", "", fmt.Errorf("historical compose override changed")
		}
		if err = yaml.Unmarshal(got, &override); err != nil {
			return "", "", "", err
		}
		args = append(args, "-f", ov)
	}
	dir := filepath.Dir(file)
	hash, err := composeModelHash(ctx, dir, nil, args)
	if err != nil || hash != m.ModelHash {
		return "", "", "", fmt.Errorf("historical Compose inputs changed; refuse non-reproducible rollback")
	}
	cand, err := composeResolvedConfig(ctx, dir, nil, args)
	if err != nil {
		return "", "", "", err
	}
	prev, prevOv, err := deployedComposeFiles(stackRoot, svc)
	if err != nil {
		return "", "", "", err
	}
	pa := []string{"compose", "-p", proj, "-f", prev}
	if prevOv != "" {
		pa = append(pa, "-f", prevOv)
	}
	old, err := composeResolvedConfig(ctx, filepath.Dir(prev), nil, pa)
	if err != nil {
		return "", "", "", err
	}
	if err = verifyComposeWritableBinds(old, cand); err != nil {
		return "", "", "", err
	}
	if err = verifyComposeWritableBinds(cand, old); err != nil {
		return "", "", "", err
	}
	if err = verifyComposeRollbackStorage(old, cand); err != nil {
		return "", "", "", err
	}
	// Refuse if an active revision has any service with no captured image; no builds or floating pulls.
	for name := range cand.Services {
		if m.Images[name] == "" {
			return "", "", "", fmt.Errorf("no captured image for compose service %s", name)
		}
	}
	defs, ok := override["services"].(map[string]any)
	if !ok {
		defs = map[string]any{}
		override["services"] = defs
	}
	for name, id := range m.Images {
		if !strings.HasPrefix(id, "sha256:") || len(id) != 71 {
			return "", "", "", fmt.Errorf("invalid captured image identity")
		}
		var img struct {
			ID string `json:"Id"`
		}
		if err = e.client.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(id)+"/json", nil, &img); err != nil || img.ID != id {
			return "", "", "", fmt.Errorf("historical image for %q is missing locally", name)
		}
		alias := "tinypass/compose-rollback-" + sanitizeName(svc.ID) + ":" + strings.TrimPrefix(id, "sha256:")[:12]
		if err = e.client.doJSON(ctx, http.MethodPost, "/images/"+url.PathEscape(id)+"/tag?repo="+url.QueryEscape(strings.Split(alias, ":")[0])+"&tag="+url.QueryEscape(strings.Split(alias, ":")[1]), nil, nil); err != nil {
			return "", "", "", fmt.Errorf("pin historical image for %s: %w", name, err)
		}
		def, _ := defs[name].(map[string]any)
		if def == nil {
			def = map[string]any{}
			defs[name] = def
		}
		def["image"] = alias
		def["pull_policy"] = "never"
	}
	data, err := yaml.Marshal(override)
	if err != nil {
		return "", "", "", err
	}
	ovPath := filepath.Join(dir, "docker-compose.tinypass-rollback-"+sanitizeName(depID)+".yml")
	if err = os.WriteFile(ovPath, data, 0600); err != nil {
		return "", "", "", err
	}
	args = []string{"compose", "-p", proj, "-f", file, "-f", ovPath}
	m.Override = true
	m.OverridePath, _ = filepath.Rel(stackRoot, ovPath)
	m.ModelHash, err = composeModelHash(ctx, dir, nil, args)
	if err != nil {
		return "", "", "", err
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return "", "", "", err
	}
	if err = os.WriteFile(filepath.Join(stackRoot, ".tinypass-attempted.json"), encoded, 0600); err != nil {
		return "", "", "", err
	}
	opts.emitPhase("deploy")
	upArgs := append(append([]string{}, args...), "up", "-d", "--remove-orphans", "--no-build", "--pull", "never")
	if err = runStreamedCommand(ctx, dir, nil, logFn, "docker", upArgs...); err != nil {
		return proj, "compose:" + proj, m.CommitSHA, err
	}
	opts.emitPhase("healthcheck")
	waitArgs := append(append([]string{}, args...), "up", "-d", "--no-recreate", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120")
	if err = runStreamedCommand(ctx, dir, nil, logFn, "docker", waitArgs...); err != nil {
		return proj, "compose:" + proj, m.CommitSHA, err
	}
	actual, err := e.composeImageIDs(ctx, proj)
	if err != nil {
		return proj, "compose:" + proj, m.CommitSHA, err
	}
	for name, id := range m.Images {
		if actual[name] != id {
			return proj, "compose:" + proj, m.CommitSHA, fmt.Errorf("rollback image mismatch for %s", name)
		}
	}
	next := filepath.Join(e.dataDir, "compose-history", svc.ID, sanitizeName(depID))
	if err = os.MkdirAll(next, 0700); err != nil {
		return proj, "compose:" + proj, m.CommitSHA, err
	}
	for name, content := range map[string][]byte{"compose.yml": got, "override.yml": data, "manifest.json": encoded} {
		if err = os.WriteFile(filepath.Join(next, name), content, 0600); err != nil {
			return proj, "compose:" + proj, m.CommitSHA, err
		}
	}
	if err = os.WriteFile(filepath.Join(stackRoot, ".tinypass-deployed.json"), encoded, 0600); err != nil {
		return proj, "compose:" + proj, m.CommitSHA, err
	}
	_ = os.Remove(filepath.Join(stackRoot, ".tinypass-attempted.json"))
	return proj, "compose:" + proj, m.CommitSHA, nil
}

func verifyComposeRollbackStorage(old, next composeResolved) error {
	collect := func(c composeResolved) map[string]string {
		m := map[string]string{}
		for name, svc := range c.Services {
			for _, v := range svc.Volumes {
				if !v.ReadOnly && (v.Type == "bind" || v.Type == "volume") {
					m[name+":"+v.Target] = v.Type + ":" + v.Source
				}
			}
		}
		return m
	}
	a, b := collect(old), collect(next)
	if len(a) != len(b) {
		return fmt.Errorf("writable storage mapping differs; recover or migrate data separately")
	}
	for key, val := range a {
		if b[key] != val {
			return fmt.Errorf("writable storage mapping for %s differs; recover or migrate data separately", key)
		}
	}
	return nil
}
