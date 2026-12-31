package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tinypass/tinypass/internal/store"
	"time"
)

// ConfirmServiceRoutes waits for owner proxy acknowledgement, not merely WebSocket send.
// DNS/TLS/client reachability is still observed separately by the normal monitors.
func (h *Hub) ConfirmServiceRoutes(ctx context.Context, sv *store.Service) error {
	domains, err := h.store.ListDomainsByService(ctx, sv.ID)
	if err != nil {
		return err
	}
	if len(domains) == 0 {
		return nil
	}
	nodeID := sv.NodeID
	if nodeID == "" {
		nodeID = h.localNodeID
	}
	p, err := h.buildNodeRoutePayload(ctx, nodeID, nil, false)
	if err != nil {
		return err
	}
	https := false
	for _, d := range domains {
		if d.HTTPSEnabled {
			https = true
		}
	}
	var result RetryTLSResult
	if nodeID == h.localNodeID {
		if h.localProxy == nil {
			return fmt.Errorf("owning node proxy unavailable")
		}
		h.localProxy.UpdateRoutes(p.Routes)
		diag, ok := h.localProxy.(localProxyDiagnostics)
		if !ok {
			return fmt.Errorf("owning proxy acknowledgement diagnostics unavailable")
		}
		result.ProxyEnabled = true
		result.HTTPListenError, result.HTTPSListenError = diag.ListenErrors()
	} else {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		r, err := h.callAgent(c, nodeID, MsgRetryTLS, p)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(r.Data, &result); err != nil {
			return fmt.Errorf("proxy acknowledgement missing: %w", err)
		}
	}
	if !result.ProxyEnabled || result.HTTPListenError != "" || (https && result.HTTPSListenError != "") {
		return fmt.Errorf("proxy listener not ready (HTTP: %s, HTTPS: %s)", result.HTTPListenError, result.HTTPSListenError)
	}
	for _, peerID := range h.sameSwarmClusterPeerNodeIDs(ctx, nodeID) {
		if err := h.syncSingleNodeRoutes(ctx, peerID, nil, false); err != nil {
			return fmt.Errorf("route sync to peer %s: %w", peerID, err)
		}
	}
	return nil
}
