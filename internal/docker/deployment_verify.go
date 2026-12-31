package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

// VerifyDeploymentReadiness performs observation/probes only; it never redeploys
// or changes service settings. A missing or unverifiable revision is not success.
func (e *Executor) VerifyDeploymentReadiness(ctx context.Context, svc *store.Service, deploymentID string) error {
	if svc == nil || strings.TrimSpace(deploymentID) == "" {
		return fmt.Errorf("service and exact deployment ID required")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if svc.Type == "compose" {
		return e.verifyAppliedCompose(ctx, svc, deploymentID)
	}
	name := ContainerNameForService(svc)
	current, err := e.client.InspectSwarmService(ctx, name)
	if err != nil {
		return err
	}
	tt, _ := current.Spec["TaskTemplate"].(map[string]any)
	cs, _ := tt["ContainerSpec"].(map[string]any)
	ls, _ := cs["Labels"].(map[string]any)
	if ls["tinypass.deployment_id"] != deploymentID {
		return fmt.Errorf("swarm service spec does not match deployment %q", deploymentID)
	}
	mode, _ := current.Spec["Mode"].(map[string]any)
	isGlobal := svc.SwarmConfig.EffectiveMode() == "global"
	cp := *svc
	expected := svc.Replicas
	if isGlobal {
		if _, ok := mode["Global"]; !ok {
			return fmt.Errorf("swarm service mode changed from global")
		}
	} else {
		rep, _ := mode["Replicated"].(map[string]any)
		count, ok := rep["Replicas"].(float64)
		if expected <= 0 {
			expected = 1
		}
		if !ok || count != float64(expected) {
			return fmt.Errorf("swarm desired replica count has changed")
		}
		cp.Replicas = expected
	}
	if _, err = e.waitForSwarmTaskReadyWithPolicy(ctx, &cp, name, e.networkName, deploymentID, func(string) {}, true); err != nil {
		return err
	}
	// Before declaring success check the control-plane spec again, so an update
	// that switched revisions while tasks were being inspected cannot pass.
	current, err = e.client.InspectSwarmService(ctx, name)
	if err != nil {
		return err
	}
	tt, _ = current.Spec["TaskTemplate"].(map[string]any)
	cs, _ = tt["ContainerSpec"].(map[string]any)
	ls, _ = cs["Labels"].(map[string]any)
	if ls["tinypass.deployment_id"] != deploymentID {
		return fmt.Errorf("swarm revision changed during verification")
	}
	mode, _ = current.Spec["Mode"].(map[string]any)
	state := strings.ToLower(current.UpdateStatus.State)
	if isGlobal {
		if _, ok := mode["Global"]; !ok || state == "paused" || state == "updating" || strings.HasPrefix(state, "rollback") {
			return fmt.Errorf("swarm deployment state changed during verification: %s", state)
		}
	} else {
		rep, _ := mode["Replicated"].(map[string]any)
		count, ok := rep["Replicas"].(float64)
		if !ok || count != float64(expected) || state == "paused" || state == "updating" || strings.HasPrefix(state, "rollback") {
			return fmt.Errorf("swarm deployment state changed during verification: %s", state)
		}
	}
	return nil
}

type composeVerifyModel struct {
	Services map[string]struct {
		Deploy   struct{ Replicas *int } `json:"deploy"`
		Scale    *int                    `json:"scale"`
		Profiles []string                `json:"profiles"`
	} `json:"services"`
}

func (e *Executor) verifyAppliedCompose(ctx context.Context, svc *store.Service, depID string) error {
	root := filepath.Join(e.dataDir, "stacks", svc.ID)
	if _, err := os.Stat(filepath.Join(root, ".tinypass-attempted.json")); err == nil {
		return fmt.Errorf("a newer Compose release is incomplete")
	} else if !os.IsNotExist(err) {
		return err
	}
	var applied, history composeDeploymentManifest
	for path, m := range map[string]*composeDeploymentManifest{
		filepath.Join(root, ".tinypass-deployed.json"):                                            &applied,
		filepath.Join(e.dataDir, "compose-history", svc.ID, sanitizeName(depID), "manifest.json"): &history,
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("Compose deployment manifest unavailable: %w", err)
		}
		if err = json.Unmarshal(raw, m); err != nil {
			return err
		}
	}
	if applied.ModelHash == "" || len(applied.Images) == 0 || !reflect.DeepEqual(applied, history) {
		return fmt.Errorf("applied Compose revision does not match requested deployment")
	}
	file, override, err := deployedComposeFiles(root, svc)
	if err != nil {
		return err
	}
	project := composeProjectName(svc)
	args := []string{"compose", "-p", project, "-f", file}
	if override != "" {
		args = append(args, "-f", override)
	}
	hash, err := composeModelHash(ctx, filepath.Dir(file), nil, args)
	if err != nil || hash != applied.ModelHash {
		return fmt.Errorf("resolved Compose model changed or unavailable")
	}
	cmd := exec.CommandContext(ctx, "docker", append(append([]string{}, args...), "config", "--format", "json")...)
	cmd.Dir = filepath.Dir(file)
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("cannot resolve Compose service counts")
	}
	model := composeVerifyModel{}
	if err = json.Unmarshal(raw, &model); err != nil {
		return fmt.Errorf("cannot parse Compose service counts")
	}
	desired := map[string]int{}
	for name, service := range model.Services {
		count := 1
		if service.Deploy.Replicas != nil {
			count = *service.Deploy.Replicas
		}
		if service.Scale != nil {
			count = *service.Scale
		}
		if len(service.Profiles) > 0 && applied.Images[name] == "" {
			continue
		}
		if count > 0 {
			if applied.Images[name] == "" {
				return fmt.Errorf("Compose sub-service %s has no recorded release image", name)
			}
			desired[name] = count
		}
	}
	containers, err := e.client.ListContainers(ctx, true)
	if err != nil {
		return err
	}
	slots := map[string]map[int]bool{}
	for _, c := range containers {
		if c.Labels["com.docker.compose.project"] != project || strings.EqualFold(c.Labels["com.docker.compose.oneoff"], "true") {
			continue
		}
		name := c.Labels["com.docker.compose.service"]
		count := desired[name]
		if count == 0 {
			return fmt.Errorf("unexpected Compose sub-service %s", name)
		}
		ins, err := e.client.InspectContainer(ctx, c.ID)
		if err != nil {
			return err
		}
		if !ins.State.Running || ins.State.Health != nil && ins.State.Health.Status != "healthy" {
			return fmt.Errorf("Compose sub-service %s not running/healthy", name)
		}
		if ins.Image != applied.Images[name] {
			return fmt.Errorf("Compose sub-service %s image differs from recorded release", name)
		}
		slot, err := strconv.Atoi(c.Labels["com.docker.compose.container-number"])
		if err != nil || slot <= 0 || slot > count {
			return fmt.Errorf("invalid Compose replica identity for %s", name)
		}
		if slots[name] == nil {
			slots[name] = map[int]bool{}
		}
		if slots[name][slot] {
			return fmt.Errorf("duplicate Compose replica %s/%d", name, slot)
		}
		slots[name][slot] = true
	}
	for name, want := range desired {
		if len(slots[name]) != want {
			return fmt.Errorf("Compose sub-service %s ready %d/%d", name, len(slots[name]), want)
		}
	}
	if len(desired) == 0 {
		return fmt.Errorf("no expected running Compose services")
	}
	return nil
}
