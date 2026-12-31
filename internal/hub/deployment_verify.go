package hub

import (
	"context"
	"fmt"
	"github.com/tinypass/tinypass/internal/store"
	"time"
)

// VerifyDeploymentReadiness uses a capability-negotiated read-only Agent RPC;
// old agents cannot silently supply success for this new check.
func (h *Hub) VerifyDeploymentReadiness(ctx context.Context, svc *store.Service, deploymentID string) error {
	if svc == nil {
		return fmt.Errorf("service required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		return h.localExec.VerifyDeploymentReadiness(ctx, svc, deploymentID)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	_, err := h.callAgent(ctx, svc.NodeID, MsgVerifyDeployment, VerifyDeploymentPayload{Service: *svc, DeploymentID: deploymentID})
	return err
}
