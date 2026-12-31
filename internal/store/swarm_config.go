package store

import (
	"fmt"
	"strings"
)

// ParseSwarmConstraint parses a Docker Swarm placement constraint expression
// of the form "<field> == <value>" or "<field> != <value>".
func ParseSwarmConstraint(raw string) (field, op, value string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", fmt.Errorf("empty placement constraint")
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", "", "", fmt.Errorf("placement constraint %q contains invalid control characters", raw)
	}
	eqIdx := strings.Index(s, "==")
	neIdx := strings.Index(s, "!=")
	var idx int
	switch {
	case eqIdx >= 0 && (neIdx < 0 || eqIdx < neIdx):
		op = "=="
		idx = eqIdx
	case neIdx >= 0:
		op = "!="
		idx = neIdx
	default:
		return "", "", "", fmt.Errorf("invalid placement constraint %q: must use '==' or '!='", raw)
	}
	field = strings.TrimSpace(s[:idx])
	value = strings.TrimSpace(s[idx+2:])
	if field == "" || value == "" {
		return "", "", "", fmt.Errorf("invalid placement constraint %q: field and value are required", raw)
	}
	if strings.ContainsAny(field, " \t") {
		return "", "", "", fmt.Errorf("invalid placement constraint field %q", field)
	}
	if !isValidSwarmConstraintField(field) {
		return "", "", "", fmt.Errorf("unsupported placement constraint field %q (allowed: node.id, node.hostname, node.role, node.platform.os, node.platform.arch, node.labels.<key>, engine.labels.<key>)", field)
	}
	if field == "node.role" {
		lv := strings.ToLower(value)
		if lv != "manager" && lv != "worker" {
			return "", "", "", fmt.Errorf("invalid node.role constraint value %q (must be 'manager' or 'worker')", value)
		}
		value = lv
	}
	return field, op, value, nil
}

func isValidSwarmConstraintField(field string) bool {
	switch field {
	case "node.id", "node.hostname", "node.role", "node.platform.os", "node.platform.arch":
		return true
	}
	if key, ok := strings.CutPrefix(field, "node.labels."); ok {
		return key != ""
	}
	if key, ok := strings.CutPrefix(field, "engine.labels."); ok {
		return key != ""
	}
	return false
}

// NormalizeAndValidate canonicalizes and validates a SwarmConfig.
func (c *SwarmConfig) NormalizeAndValidate(isStateful, hasPorts bool) error {
	if c == nil {
		return nil
	}
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	switch c.Mode {
	case "", "replicated":
		// normalized below: keep "" when default unless explicitly global
		if c.Mode == "replicated" {
			c.Mode = "replicated"
		}
	case "global":
		if isStateful {
			return fmt.Errorf("stateful services with volumes or databases cannot use Swarm global mode")
		}
	default:
		return fmt.Errorf("invalid Swarm scheduling mode %q (must be 'replicated' or 'global')", c.Mode)
	}

	if len(c.Constraints) > 0 {
		seen := make(map[string]bool, len(c.Constraints))
		clean := make([]string, 0, len(c.Constraints))
		for _, raw := range c.Constraints {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			field, op, val, err := ParseSwarmConstraint(trimmed)
			if err != nil {
				return err
			}
			canonical := field + " " + op + " " + val
			key := field + op + val
			if seen[key] {
				continue
			}
			seen[key] = true
			clean = append(clean, canonical)
		}
		c.Constraints = clean
	} else {
		c.Constraints = nil
	}

	if len(c.Preferences) > 0 {
		seen := make(map[string]bool, len(c.Preferences))
		clean := make([]SwarmPlacementPreference, 0, len(c.Preferences))
		for _, pref := range c.Preferences {
			spread := strings.TrimSpace(pref.Spread)
			if spread == "" {
				continue
			}
			if strings.ContainsAny(spread, " \t\r\n\x00") {
				return fmt.Errorf("invalid placement spread preference %q", spread)
			}
			validSpread := false
			if k, ok := strings.CutPrefix(spread, "node.labels."); ok && k != "" {
				validSpread = true
			} else if k, ok := strings.CutPrefix(spread, "engine.labels."); ok && k != "" {
				validSpread = true
			}
			if !validSpread {
				return fmt.Errorf("invalid placement spread descriptor %q (must start with 'node.labels.' or 'engine.labels.')", spread)
			}
			if seen[spread] {
				continue
			}
			seen[spread] = true
			clean = append(clean, SwarmPlacementPreference{Spread: spread})
		}
		c.Preferences = clean
	} else {
		c.Preferences = nil
	}

	if c.MaxReplicasPerNode < 0 {
		return fmt.Errorf("max_replicas_per_node must be >= 0")
	}
	if c.Mode == "global" {
		c.MaxReplicasPerNode = 0
	}

	if c.UpdateParallelism != nil && *c.UpdateParallelism < 0 {
		return fmt.Errorf("update_parallelism must be >= 0")
	}
	if c.UpdateDelaySec != nil && *c.UpdateDelaySec < 0 {
		return fmt.Errorf("update_delay_sec must be >= 0")
	}
	c.UpdateFailureAction = strings.ToLower(strings.TrimSpace(c.UpdateFailureAction))
	switch c.UpdateFailureAction {
	case "", "rollback", "pause", "continue":
	default:
		return fmt.Errorf("invalid update_failure_action %q (must be rollback, pause, or continue)", c.UpdateFailureAction)
	}
	if c.UpdateMonitorSec < 0 {
		return fmt.Errorf("update_monitor_sec must be >= 0")
	}
	if c.UpdateMaxFailureRatio < 0 || c.UpdateMaxFailureRatio > 1 {
		return fmt.Errorf("update_max_failure_ratio must be between 0 and 1")
	}

	if c.RollbackParallelism != nil && *c.RollbackParallelism < 0 {
		return fmt.Errorf("rollback_parallelism must be >= 0")
	}
	if c.RollbackDelaySec != nil && *c.RollbackDelaySec < 0 {
		return fmt.Errorf("rollback_delay_sec must be >= 0")
	}
	c.RollbackFailureAction = strings.ToLower(strings.TrimSpace(c.RollbackFailureAction))
	switch c.RollbackFailureAction {
	case "", "pause", "continue":
	default:
		return fmt.Errorf("invalid rollback_failure_action %q (must be pause or continue)", c.RollbackFailureAction)
	}
	if c.RollbackMonitorSec < 0 {
		return fmt.Errorf("rollback_monitor_sec must be >= 0")
	}
	if c.RollbackMaxFailureRatio < 0 || c.RollbackMaxFailureRatio > 1 {
		return fmt.Errorf("rollback_max_failure_ratio must be between 0 and 1")
	}
	c.RollbackOrder = strings.ToLower(strings.TrimSpace(c.RollbackOrder))
	switch c.RollbackOrder {
	case "", "stop-first", "start-first":
	default:
		return fmt.Errorf("invalid rollback_order %q (must be stop-first or start-first)", c.RollbackOrder)
	}

	if c.RestartDelaySec < 0 {
		return fmt.Errorf("restart_delay_sec must be >= 0")
	}
	if c.RestartMaxAttempts < 0 {
		return fmt.Errorf("restart_max_attempts must be >= 0")
	}
	if c.RestartWindowSec < 0 {
		return fmt.Errorf("restart_window_sec must be >= 0")
	}
	if c.StopGracePeriodSec < 0 {
		return fmt.Errorf("stop_grace_period_sec must be >= 0")
	}

	c.EndpointMode = strings.ToLower(strings.TrimSpace(c.EndpointMode))
	switch c.EndpointMode {
	case "", "vip":
	case "dnsrr":
		if hasPorts {
			return fmt.Errorf("endpoint_mode 'dnsrr' cannot be used when published ports are configured")
		}
	default:
		return fmt.Errorf("invalid endpoint_mode %q (must be vip or dnsrr)", c.EndpointMode)
	}

	c.Hostname = strings.TrimSpace(c.Hostname)
	if len(c.Hostname) > 255 || strings.ContainsAny(c.Hostname, "\r\n\x00 \t") {
		return fmt.Errorf("invalid Swarm container hostname template %q", c.Hostname)
	}
	return nil
}
