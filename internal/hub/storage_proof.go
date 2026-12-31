package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// serviceStorageProof queries the manager's actual persisted task spec, then
// obtains fresh storage existence evidence from the exact authenticated owner
// agent. A member agent may be represented by its registered node ID or its
// cluster member RPC key; both paths verify the real Docker Swarm node ID.
func (h *Hub) serviceStorageProof(ctx context.Context, svc *store.Service) (*docker.StorageProof, error) {
	if svc == nil || svc.Type == "compose" {
		return nil, nil
	}
	// A fresh stateless service cannot have an original storage placement.
	if svc.Type != "database" && len(svc.Volumes) == 0 && svc.ContainerID == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	manager := svc.NodeID
	if manager == "" {
		manager = h.localNodeID
	}
	var req *docker.StorageRequirement
	var err error
	if manager == h.localNodeID {
		if h.localExec == nil {
			return nil, fmt.Errorf("local Docker executor unavailable")
		}
		req, err = h.localExec.Client().StorageRequirementForService(ctx, docker.ContainerNameForService(svc))
	} else {
		if !h.hasNodeCapability(manager, MsgStorageRequirements) {
			return nil, fmt.Errorf("manager Agent must be upgraded before verifying existing local storage")
		}
		var res CommandResultPayload
		res, err = h.callAgent(ctx, manager, MsgStorageRequirements, ServiceActionPayload{Service: *svc})
		if err == nil {
			err = json.Unmarshal(res.Data, &req)
		}
	}
	if err != nil {
		return nil, err
	}
	if req == nil || req.OwnerNode == req.ManagerNode {
		return nil, nil
	} // same daemon rechecks directly just before mutation
	if req.OwnerNode == "" || req.ClusterID == "" {
		return nil, fmt.Errorf("remote storage ownership or cluster ID unavailable")
	}
	ownerKey := SwarmMemberKey(manager, req.OwnerNode)
	var verified bool
	if h.IsNodeOnline(ownerKey) && h.hasNodeCapability(ownerKey, MsgVerifyStorage) {
		if _, err = h.callAgent(ctx, ownerKey, MsgVerifyStorage, *req); err != nil {
			return nil, err
		}
		verified = true
	}
	if !verified {
		nodes, err := h.store.ListNodes(ctx)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if n.SystemInfo.SwarmNodeID != req.OwnerNode || n.SystemInfo.SwarmClusterID != req.ClusterID || !h.IsNodeOnline(n.ID) {
				continue
			}
			if n.ID == h.localNodeID {
				if h.localExec == nil {
					continue
				}
				if err = h.localExec.Client().VerifyStorageRequirement(ctx, *req); err != nil {
					return nil, err
				}
			} else {
				if !h.hasNodeCapability(n.ID, MsgVerifyStorage) {
					continue
				}
				if _, err = h.callAgent(ctx, n.ID, MsgVerifyStorage, *req); err != nil {
					return nil, err
				}
			}
			verified = true
			break
		}
	}
	if !verified {
		return nil, fmt.Errorf("original storage node %s has no online, storage-verification-capable Agent; migrate/restore or reconnect before deploying", req.OwnerNode)
	}
	return &docker.StorageProof{Requirement: *req, VerifiedAt: time.Now().Unix()}, nil
}
