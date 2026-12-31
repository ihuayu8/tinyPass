package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
	"reflect"
	"strings"
)

type releaseSnapshot struct {
	Service      store.Service                `json:"service"`
	ConfigMounts []docker.ResolvedConfigMount `json:"config_mounts"`
	RefVersions  map[string]int               `json:"ref_versions"`
	ImageRef     string                       `json:"image_ref"`
	CommitSHA    string                       `json:"commit_sha"`
	Finalized    bool                         `json:"finalized"`
}

func (m *Manager) saveReleaseSnapshot(ctx context.Context, id string, sv *store.Service, mounts []docker.ResolvedConfigMount, versions map[string]int, image, sha string, finalized ...bool) error {
	cp := *sv
	cp.GitToken = ""
	cp.GitSSHKey = ""
	cp.WebhookToken = ""
	cp.WebhookSecret = ""
	cp.Domains = nil
	done := len(finalized) > 0 && finalized[0]
	b, err := json.Marshal(releaseSnapshot{cp, mounts, versions, image, sha, done})
	if err != nil {
		return err
	}
	return m.store.SaveDeploymentSnapshot(ctx, id, string(b))
}
func (m *Manager) loadReleaseSnapshot(ctx context.Context, id string, sv *store.Service) (releaseSnapshot, error) {
	var v releaseSnapshot
	raw, err := m.store.GetDeploymentSnapshot(ctx, id)
	if err != nil {
		return v, fmt.Errorf("historical configuration snapshot unavailable; legacy image-only rollback is not reproducible")
	}
	if err = json.Unmarshal([]byte(raw), &v); err != nil {
		return v, err
	}
	if v.Service.ID != sv.ID || v.Service.EnvironmentID != sv.EnvironmentID || v.Service.NodeID != sv.NodeID || v.Service.ProjectID != sv.ProjectID {
		return v, fmt.Errorf("historical release belongs to a different service, environment, or node")
	}
	return v, nil
}
func (m *Manager) PreviewRollback(ctx context.Context, sv *store.Service, target string) (map[string]any, error) {
	v, err := m.loadReleaseSnapshot(ctx, target, sv)
	if err != nil {
		return nil, err
	}
	cur, _, _, err := m.prepareServiceForDeploy(ctx, sv, nil)
	if err != nil {
		cur = sv
	}
	var fields []string
	for _, pair := range []struct {
		name string
		a, b any
	}{{"image", v.ImageRef, cur.Image}, {"environment variables", v.Service.EnvVars, cur.EnvVars}, {"volumes", v.Service.Volumes, cur.Volumes}, {"ports", v.Service.Ports, cur.Ports}, {"command", v.Service.Command, cur.Command}, {"replicas", v.Service.Replicas, cur.Replicas}, {"swarm scheduling", v.Service.SwarmConfig, cur.SwarmConfig}, {"resources", []any{v.Service.CPULimit, v.Service.MemLimitMB}, []any{cur.CPULimit, cur.MemLimitMB}}, {"file mounts", v.Service.FileMounts, cur.FileMounts}} {
		if !reflect.DeepEqual(pair.a, pair.b) {
			fields = append(fields, pair.name)
		}
	}
	return map[string]any{"deployment_id": target, "image_ref": v.ImageRef, "commit_sha": v.CommitSHA, "config_versions": v.RefVersions, "changed_fields": fields, "immutable_digest": strings.Contains(v.ImageRef, "@sha256:"), "data_not_rolled_back": true}, nil
}
func (m *Manager) EnqueueReleaseRollback(ctx context.Context, sv *store.Service, target, actor string) (*store.Deployment, error) {
	v, err := m.loadReleaseSnapshot(ctx, target, sv)
	if err != nil {
		return nil, err
	}
	if v.ImageRef == "" {
		return nil, fmt.Errorf("historical image unavailable")
	}
	return m.enqueueInternal(ctx, sv, "rollback", actor, v.ImageRef, target)
}
func (m *Manager) EnqueuePromotion(ctx context.Context, sv *store.Service, source, actor string) (*store.Deployment, error) {
	d, err := m.store.GetDeploymentByID(ctx, source)
	if err != nil || d.Status != "success" {
		return nil, fmt.Errorf("successful source release required")
	}
	src, err := m.store.GetServiceByID(ctx, d.ServiceID)
	if err != nil || src.ProjectID != sv.ProjectID || src.EnvironmentID == sv.EnvironmentID || src.Type != "app" || sv.Type != "app" {
		return nil, fmt.Errorf("promotion requires app releases in different environments of the same project")
	}
	v, err := m.loadReleaseSnapshot(ctx, source, src)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(v.ImageRef, "@sha256:") {
		return nil, fmt.Errorf("promotion requires a registry image digest; push the build first")
	}
	return m.enqueueInternal(ctx, sv, "promotion", actor, v.ImageRef, "", v.CommitSHA)
}
