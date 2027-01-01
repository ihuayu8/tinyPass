package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

var ErrStorageRecoveryUnsupported = errors.New("manager Agent does not support storage recovery commands; upgrade the Agent first")

func (h *Hub) verifyStorageRequirementOnNode(ctx context.Context, manager string, req *docker.StorageRequirement) error {
	if req == nil {
		return nil
	}
	if req.OwnerNode == "" {
		return fmt.Errorf("storage owner node ID unavailable")
	}
	if req.OwnerNode == req.ManagerNode {
		if manager == h.localNodeID {
			if h.localExec == nil {
				return fmt.Errorf("local Docker executor unavailable")
			}
			return h.localExec.Client().VerifyStorageRequirement(ctx, *req)
		}
		if !h.hasNodeCapability(manager, MsgVerifyStorage) {
			return fmt.Errorf("manager Agent must be upgraded before verifying existing local storage")
		}
		_, err := h.callAgent(ctx, manager, MsgVerifyStorage, *req)
		return err
	}
	if req.ClusterID == "" {
		return fmt.Errorf("remote storage ownership or cluster ID unavailable")
	}
	ownerKey := SwarmMemberKey(manager, req.OwnerNode)
	if h.IsNodeOnline(ownerKey) && h.hasNodeCapability(ownerKey, MsgVerifyStorage) {
		_, err := h.callAgent(ctx, ownerKey, MsgVerifyStorage, *req)
		return err
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.SystemInfo.SwarmNodeID != req.OwnerNode || n.SystemInfo.SwarmClusterID != req.ClusterID || !h.IsNodeOnline(n.ID) {
			continue
		}
		if n.ID == h.localNodeID {
			if h.localExec == nil {
				continue
			}
			return h.localExec.Client().VerifyStorageRequirement(ctx, *req)
		}
		if !h.hasNodeCapability(n.ID, MsgVerifyStorage) {
			continue
		}
		_, err = h.callAgent(ctx, n.ID, MsgVerifyStorage, *req)
		return err
	}
	return fmt.Errorf("original storage node %s has no online, storage-verification-capable Agent; migrate/restore or reconnect before deploying", req.OwnerNode)
}

// InspectServiceStorageStatus returns authoritative stateful storage ownership
// metadata from the service's Swarm manager.
func (h *Hub) InspectServiceStorageStatus(ctx context.Context, svc *store.Service) (*docker.ServiceStorageStatus, error) {
	if svc == nil || svc.Type == "compose" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	manager := svc.NodeID
	if manager == "" {
		manager = h.localNodeID
	}
	expectStateful := svc.Type == "database" || len(svc.Volumes) > 0
	if manager == h.localNodeID {
		if h.localExec == nil {
			return nil, fmt.Errorf("local Docker executor unavailable")
		}
		return h.localExec.Client().InspectStatefulStorageStatus(ctx, docker.ContainerNameForService(svc), expectStateful, svc.ContainerID != "")
	}
	if !h.hasNodeCapability(manager, MsgStorageStatus) {
		return nil, ErrStorageRecoveryUnsupported
	}
	res, err := h.callAgent(ctx, manager, MsgStorageStatus, ServiceActionPayload{Service: *svc})
	if err != nil {
		return nil, err
	}
	var st docker.ServiceStorageStatus
	if err := json.Unmarshal(res.Data, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// PinServiceStorageNode verifies (unless allowUnverified is set) and explicitly
// pins a stateful Swarm service's tinypass.storage_node label and node.id== constraint.
func (h *Hub) PinServiceStorageNode(ctx context.Context, svc *store.Service, targetNodeID string, allowUnverified, confirmMigration bool) (*PinStorageNodeResult, error) {
	if svc == nil || svc.Type == "compose" {
		return nil, fmt.Errorf("storage node pinning only applies to Docker Swarm services")
	}
	targetNodeID = strings.TrimSpace(targetNodeID)
	if targetNodeID == "" {
		return nil, fmt.Errorf("storage_node_id is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	manager := svc.NodeID
	if manager == "" {
		manager = h.localNodeID
	}
	if manager != h.localNodeID && (!h.hasNodeCapability(manager, MsgStorageStatus) || !h.hasNodeCapability(manager, MsgPinStorageNode)) {
		return nil, ErrStorageRecoveryUnsupported
	}

	status, err := h.InspectServiceStorageStatus(ctx, svc)
	if err != nil {
		return nil, err
	}
	if status == nil {
		return nil, fmt.Errorf("unable to inspect stateful storage status")
	}
	if !status.ServiceExists {
		if !confirmMigration {
			return nil, fmt.Errorf("previously deployed stateful service does not exist in Swarm; confirm data migration/restore before resetting placement")
		}
		return &PinStorageNodeResult{
			StorageNodeID:  targetNodeID,
			ServiceMissing: true,
			StorageStatus:  status,
		}, nil
	}

	if status.LabelRecorded && status.StorageNodeID != "" && status.StorageNodeID != targetNodeID && !confirmMigration {
		return nil, fmt.Errorf("storage is already pinned to Swarm node %s; confirm migration/restore before re-pinning to %s", status.StorageNodeID, targetNodeID)
	}
	if status.Replicas > 0 {
		runningElsewhere := false
		for _, rn := range status.RunningNodeIDs {
			if rn != targetNodeID {
				runningElsewhere = true
				break
			}
		}
		if runningElsewhere || (status.LabelRecorded && status.StorageNodeID != "" && status.StorageNodeID != targetNodeID) {
			return nil, fmt.Errorf("stop the stateful service before changing its storage node")
		}
	}

	verified := false
	if !allowUnverified && (len(status.Volumes) > 0 || len(status.Binds) > 0) {
		req := &docker.StorageRequirement{
			ServiceID:   status.ServiceID,
			Version:     status.Version,
			OwnerNode:   targetNodeID,
			ManagerNode: status.ManagerNode,
			ClusterID:   status.ClusterID,
			Volumes:     status.Volumes,
			Binds:       status.Binds,
		}
		if status.RunningContainerID != "" {
			for _, rn := range status.RunningNodeIDs {
				if rn == targetNodeID {
					req.RunningContainerID = status.RunningContainerID
					break
				}
			}
		}
		if err := h.verifyStorageRequirementOnNode(ctx, manager, req); err != nil {
			return nil, err
		}
		verified = true
	}

	var ownerInfo *docker.SwarmNodeInfo
	if manager == h.localNodeID {
		if h.localExec == nil {
			return nil, fmt.Errorf("local Docker executor unavailable")
		}
		ownerInfo, err = h.localExec.Client().PinSwarmServiceStorageNode(ctx, docker.ContainerNameForService(svc), targetNodeID, false)
	} else {
		var res CommandResultPayload
		res, err = h.callAgent(ctx, manager, MsgPinStorageNode, PinStorageNodePayload{
			Service:       *svc,
			StorageNodeID: targetNodeID,
		})
		if err == nil && len(res.Data) > 0 {
			var info docker.SwarmNodeInfo
			if uerr := json.Unmarshal(res.Data, &info); uerr == nil {
				ownerInfo = &info
			}
		}
	}
	if err != nil {
		return nil, err
	}

	updatedStatus, _ := h.InspectServiceStorageStatus(ctx, svc)
	return &PinStorageNodeResult{
		StorageNodeID:         targetNodeID,
		PreviousStorageNodeID: status.StorageNodeID,
		OwnerNode:             ownerInfo,
		Verified:              verified,
		StorageStatus:         updatedStatus,
	}, nil
}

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
	if err := h.verifyStorageRequirementOnNode(ctx, manager, req); err != nil {
		return nil, err
	}
	return &docker.StorageProof{Requirement: *req, VerifiedAt: time.Now().Unix()}, nil
}
