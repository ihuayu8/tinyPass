package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// ContainerEvent represents a high-signal real-time Docker lifecycle anomaly (OOM, crash exit, unhealthy).
type ContainerEvent struct {
	Action        string `json:"action"` // oom | die | health_status
	ContainerID   string `json:"container_id"`
	ContainerName string `json:"container_name"`
	ServiceID     string `json:"service_id"`
	ExitCode      string `json:"exit_code,omitempty"`
	HealthStatus  string `json:"health_status,omitempty"`
	Timestamp     int64  `json:"ts_sec"`
}

// WatchContainerEvents streams Docker Engine container events until ctx is cancelled.
func (c *Client) WatchContainerEvents(ctx context.Context, onEvent func(ContainerEvent)) error {
	filters := `{"type":["container"],"event":["oom","die","health_status"]}`
	reqURL := "http://docker/" + apiVersion + "/events?filters=" + url.QueryEscape(filters)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		var raw struct {
			Action string `json:"Action"`
			Time   int64  `json:"time"`
			Actor  struct {
				ID         string            `json:"ID"`
				Attributes map[string]string `json:"Attributes"`
			} `json:"Actor"`
		}
		if err := json.Unmarshal(sc.Bytes(), &raw); err != nil {
			continue
		}
		act := raw.Action
		health := ""
		if strings.HasPrefix(act, "health_status:") {
			health = strings.TrimSpace(strings.TrimPrefix(act, "health_status:"))
			act = "health_status"
		}
		// Only report abnormal deaths (non-zero exit code) or unhealthy / oom events
		exitCode := raw.Actor.Attributes["exitCode"]
		if act == "die" && (exitCode == "" || exitCode == "0" || exitCode == "143") {
			continue
		}
		if act == "health_status" && health != "unhealthy" {
			continue
		}

		if onEvent != nil {
			onEvent(ContainerEvent{
				Action:        act,
				ContainerID:   raw.Actor.ID,
				ContainerName: raw.Actor.Attributes["name"],
				ServiceID:     raw.Actor.Attributes["tinypass.service_id"],
				ExitCode:      exitCode,
				HealthStatus:  health,
				Timestamp:     raw.Time,
			})
		}
	}
	return sc.Err()
}
