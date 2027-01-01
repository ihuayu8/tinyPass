package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"
)

// StorageRequirement binds an attestation to the exact old Swarm service spec,
// its owning node and its already-existing local storage. It contains metadata
// only, never volume contents.
type StorageRequirement struct {
	ServiceID          string
	Version            uint64
	OwnerNode          string
	ManagerNode        string
	ClusterID          string
	Volumes            []string
	Binds              []string
	RunningContainerID string
}
type StorageProof struct {
	Requirement StorageRequirement
	VerifiedAt  int64
}
type storageProofContextKey struct{}

func WithStorageProof(ctx context.Context, p *StorageProof) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, storageProofContextKey{}, p)
}
func storageProofFrom(ctx context.Context) *StorageProof {
	p, _ := ctx.Value(storageProofContextKey{}).(*StorageProof)
	return p
}

// ServiceStorageStatus summarizes live Swarm stateful storage ownership and
// recovery state observed on the Swarm manager.
type ServiceStorageStatus struct {
	ServiceExists      bool     `json:"service_exists"`
	ServiceID          string   `json:"service_id,omitempty"`
	Version            uint64   `json:"version,omitempty"`
	ManagerNode        string   `json:"manager_node,omitempty"`
	ClusterID          string   `json:"cluster_id,omitempty"`
	Stateful           bool     `json:"stateful"`
	StorageNodeID      string   `json:"storage_node_id,omitempty"`
	LabelRecorded      bool     `json:"label_recorded"`
	ConstraintPinned   bool     `json:"constraint_pinned"`
	ObservedNodeIDs    []string `json:"observed_node_ids,omitempty"`
	RunningNodeIDs     []string `json:"running_node_ids,omitempty"`
	RunningContainerID string   `json:"running_container_id,omitempty"`
	Volumes            []string `json:"volumes,omitempty"`
	Binds              []string `json:"binds,omitempty"`
	Replicas           uint64   `json:"replicas"`
	Status             string   `json:"status"` // stateless | not_deployed | pinned | inferred | ambiguous | owner_unavailable | missing_service
	Reason             string   `json:"reason,omitempty"`
}

func extractSwarmStorageMounts(spec map[string]any) (volumes []string, binds []string) {
	tt, _ := spec["TaskTemplate"].(map[string]any)
	cs, _ := tt["ContainerSpec"].(map[string]any)
	mounts, _ := cs["Mounts"].([]any)
	for _, raw := range mounts {
		mount, _ := raw.(map[string]any)
		source, _ := mount["Source"].(string)
		kind, _ := mount["Type"].(string)
		if source == "" {
			continue
		}
		if kind == "volume" {
			volumes = append(volumes, source)
		}
		if kind == "bind" {
			if ro, _ := mount["ReadOnly"].(bool); !ro {
				binds = append(binds, source)
			}
		}
	}
	sort.Strings(volumes)
	sort.Strings(binds)
	return volumes, binds
}

// InspectStatefulStorageStatus inspects the Swarm manager for authoritative
// storage ownership metadata and classifies whether manual recovery is required.
func (c *Client) InspectStatefulStorageStatus(ctx context.Context, name string, expectStateful, previouslyDeployed bool) (*ServiceStorageStatus, error) {
	out := &ServiceStorageStatus{
		Stateful: expectStateful,
		Status:   "stateless",
	}
	if info, err := c.Info(ctx); err == nil && info != nil {
		out.ManagerNode = info.Swarm.NodeID
		if info.Swarm.Cluster != nil {
			out.ClusterID = info.Swarm.Cluster.ID
		}
	}

	current, err := c.InspectSwarmService(ctx, name)
	if dockerNotFound(err) {
		if !expectStateful {
			out.Status = "stateless"
		} else if previouslyDeployed {
			out.Status = "missing_service"
			out.Reason = "previously deployed stateful service missing; confirm data migration/restore before recreating"
		} else {
			out.Status = "not_deployed"
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}

	out.ServiceExists = true
	out.ServiceID = current.ID
	out.Version = current.Version.Index
	out.Replicas = swarmSpecReplicas(current.Spec)
	out.Volumes, out.Binds = extractSwarmStorageMounts(current.Spec)
	out.Stateful = expectStateful || statefulSwarmSpec(current.Spec)
	if !out.Stateful {
		out.Status = "stateless"
		return out, nil
	}

	tasks, err := c.ListSwarmServiceTasks(ctx, name)
	if err != nil {
		return nil, err
	}
	observedSet := map[string]bool{}
	runningSet := map[string]bool{}
	for _, t := range tasks {
		if t.NodeID != "" && t.ContainerID != "" {
			observedSet[t.NodeID] = true
		}
		if t.DesiredState == "running" && t.State == "running" && t.NodeID != "" {
			runningSet[t.NodeID] = true
		}
	}
	for nid := range observedSet {
		out.ObservedNodeIDs = append(out.ObservedNodeIDs, nid)
	}
	sort.Strings(out.ObservedNodeIDs)
	for nid := range runningSet {
		out.RunningNodeIDs = append(out.RunningNodeIDs, nid)
	}
	sort.Strings(out.RunningNodeIDs)

	labelOwner := storageNodeLabel(current.Spec)
	owner := labelOwner
	if labelOwner != "" {
		out.LabelRecorded = true
	} else {
		inferred, ierr := c.inferUnlabelledStatefulNode(ctx, current.Spec, tasks)
		if ierr != nil {
			out.Status = "ambiguous"
			out.Reason = ierr.Error()
			return out, nil
		}
		owner = inferred
	}

	out.StorageNodeID = owner
	out.ConstraintPinned = specHasNodePin(current.Spec, owner)
	for _, t := range tasks {
		if t.NodeID == owner && t.State == "running" && t.DesiredState == "running" && t.ContainerID != "" {
			out.RunningContainerID = t.ContainerID
			break
		}
	}
	if _, err := c.checkStorageNodeInfo(ctx, owner); err != nil {
		out.Status = "owner_unavailable"
		out.Reason = err.Error()
		return out, nil
	}
	if out.LabelRecorded {
		out.Status = "pinned"
	} else {
		out.Status = "inferred"
	}
	return out, nil
}

// StorageRequirementForService observes the manager only. Existing unpinned
// workloads use unambiguous historic task placement, and otherwise fail closed.
func (c *Client) StorageRequirementForService(ctx context.Context, name string) (*StorageRequirement, error) {
	current, err := c.InspectSwarmService(ctx, name)
	if dockerNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !statefulSwarmSpec(current.Spec) {
		return nil, nil
	}
	owner, err := c.resolveStatefulNode(ctx, name, true)
	if err != nil {
		return nil, err
	}
	info, err := c.Info(ctx)
	if err != nil {
		return nil, err
	}
	req := StorageRequirement{ServiceID: current.ID, Version: current.Version.Index, OwnerNode: owner, ManagerNode: info.Swarm.NodeID}
	if info.Swarm.Cluster != nil {
		req.ClusterID = info.Swarm.Cluster.ID
	}
	req.Volumes, req.Binds = extractSwarmStorageMounts(current.Spec)
	if len(req.Binds) > 0 {
		tasks, err := c.ListSwarmServiceTasks(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			if t.NodeID == owner && t.State == "running" && t.DesiredState == "running" && t.ContainerID != "" {
				req.RunningContainerID = t.ContainerID
				break
			}
		}
	}
	return &req, nil
}

var isRunningInContainer = detectRunningInContainer

// verifyHostBindViaDocker validates that a host bind source path exists on the
// target Docker daemon without mounting host "/" into a containerized Agent.
// Docker's HostConfig.Mounts (type=bind) rejects nonexistent source paths on
// container creation without creating directories; the probe container is never
// started and is immediately deleted.
func (c *Client) verifyHostBindViaDocker(ctx context.Context, src string) bool {
	src = strings.TrimSpace(src)
	if src == "" {
		return false
	}
	probeImage := ""
	if self, err := c.InspectSelfContainer(ctx); err == nil && self != nil {
		if img := strings.TrimSpace(self.Image); img != "" {
			probeImage = img
		} else if img := strings.TrimSpace(self.Config.Image); img != "" {
			probeImage = img
		}
	}
	if probeImage == "" {
		var imgs []struct {
			ID string `json:"Id"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/images/json", nil, &imgs); err == nil {
			for _, img := range imgs {
				if id := strings.TrimSpace(img.ID); id != "" {
					probeImage = id
					break
				}
			}
		}
	}
	if probeImage == "" {
		return false
	}

	payload := map[string]any{
		"Image": probeImage,
		"Cmd":   []string{"true"},
		"Labels": map[string]string{
			"tinypass.ephemeral_probe": "true",
		},
		"HostConfig": map[string]any{
			"Mounts": []map[string]any{
				{
					"Type":     "bind",
					"Source":   src,
					"Target":   "/.tinypass-bind-probe",
					"ReadOnly": true,
				},
			},
		},
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/containers/create", payload, &created); err != nil {
		return false
	}
	if strings.TrimSpace(created.ID) != "" {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = c.doJSON(cleanCtx, http.MethodDelete, "/containers/"+url.PathEscape(created.ID)+"?force=1", nil, nil)
	}
	return strings.TrimSpace(created.ID) != ""
}

// VerifyStorageRequirement is executed only on the actual owning daemon.
// A volume inspection must succeed for every declared prior named volume.
// A running container's bind mount metadata proves that the host path is
// attached to the old workload; when stopped, a direct-host stat or read-only
// Docker daemon bind-create probe verifies host path existence.
// This is existence/attachment evidence, not a data integrity/restore test.
func (c *Client) VerifyStorageRequirement(ctx context.Context, req StorageRequirement) error {
	info, err := c.Info(ctx)
	if err != nil {
		return err
	}
	if info.Swarm.NodeID == "" || info.Swarm.NodeID != req.OwnerNode {
		return fmt.Errorf("storage attestation queried the wrong Docker node")
	}
	if info.Swarm.Cluster != nil && req.ClusterID != "" && info.Swarm.Cluster.ID != req.ClusterID {
		return fmt.Errorf("storage attestation cluster mismatch")
	}
	for _, source := range req.Volumes {
		var vol struct{ Name string }
		if err := c.doJSON(ctx, http.MethodGet, "/volumes/"+url.PathEscape(source), nil, &vol); err != nil || vol.Name != source {
			return fmt.Errorf("original named volume %q is not verified on node %s; restore/migrate before deployment", source, req.OwnerNode)
		}
	}
	if len(req.Binds) > 0 {
		attached := map[string]bool{}
		if req.RunningContainerID != "" {
			ins, err := c.InspectContainerFull(ctx, req.RunningContainerID)
			if err == nil && ins != nil && ins.State.Running && ins.Config.Labels["com.docker.swarm.service.id"] == req.ServiceID {
				for _, m := range ins.Mounts {
					if m.Type == "bind" && m.RW {
						attached[m.Source] = true
					}
				}
			}
		}
		for _, src := range req.Binds {
			if attached[src] {
				continue
			}
			if !isRunningInContainer() {
				if _, err := os.Stat(src); err == nil {
					continue
				}
			} else if c.verifyHostBindViaDocker(ctx, src) {
				continue
			}
			return fmt.Errorf("original host bind %q is not verified on owner node %s", src, req.OwnerNode)
		}
	}
	return nil
}

// validateStorageProof rechecks manager-side service identity and source list,
// preventing stale attestations from a prior deployment, node or mount set.
func validateStorageProof(req *StorageRequirement, proof *StorageProof, now time.Time) error {
	if req == nil || proof == nil || !reflect.DeepEqual(*req, proof.Requirement) {
		return fmt.Errorf("storage proof does not match current service/node/version/mounts")
	}
	delta := now.Sub(time.Unix(proof.VerifiedAt, 0))
	if delta < -5*time.Second || delta > 10*time.Minute {
		return fmt.Errorf("storage proof expired; verify original storage again")
	}
	if strings.TrimSpace(req.OwnerNode) == "" {
		return fmt.Errorf("missing storage owner")
	}
	return nil
}
