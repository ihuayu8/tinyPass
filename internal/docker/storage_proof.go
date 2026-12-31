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
	tt, _ := current.Spec["TaskTemplate"].(map[string]any)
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
			req.Volumes = append(req.Volumes, source)
		}
		if kind == "bind" {
			if ro, _ := mount["ReadOnly"].(bool); !ro {
				req.Binds = append(req.Binds, source)
			}
		}
	}
	sort.Strings(req.Volumes)
	sort.Strings(req.Binds)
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

// VerifyStorageRequirement is executed only on the actual owning daemon.
// A volume inspection must succeed for every declared prior named volume.
// A running container's bind mount metadata proves that the host path is
// attached to the old workload; otherwise only a direct-host stat is accepted.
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
			if !detectRunningInContainer() {
				if _, err := os.Stat(src); err == nil {
					continue
				}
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
