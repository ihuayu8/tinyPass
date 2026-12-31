package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type DockerImageItem struct {
	ID       string   `json:"id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
	Created  int64    `json:"created"`
	InUse    bool     `json:"in_use"`
}

type DockerVolumeItem struct {
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Mountpoint string `json:"mountpoint"`
	CreatedAt  string `json:"created_at"`
	InUse      bool   `json:"in_use"`
}

type DockerNetworkItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Scope      string `json:"scope"`
	Internal   bool   `json:"internal"`
	Containers int    `json:"containers"`
	Protected  bool   `json:"protected"`
}

type DockerResourcesSnapshot struct {
	Images   []DockerImageItem   `json:"images"`
	Volumes  []DockerVolumeItem  `json:"volumes"`
	Networks []DockerNetworkItem `json:"networks"`
}

var protectedDockerNetworks = map[string]bool{
	"bridge":          true,
	"host":            true,
	"none":            true,
	"ingress":         true,
	"docker_gwbridge": true,
}

// ListDockerResources queries images, volumes, and networks from Docker Engine along with in-use status.
func (c *Client) ListDockerResources(ctx context.Context) (*DockerResourcesSnapshot, error) {
	// 1. Inspect containers to determine which images & volumes are currently referenced.
	usedImages := map[string]bool{}
	usedVolumes := map[string]bool{}
	var rawContainers []struct {
		ImageID string `json:"ImageID"`
		Mounts  []struct {
			Type string `json:"Type"`
			Name string `json:"Name"`
		} `json:"Mounts"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/containers/json?all=1", nil, &rawContainers); err == nil {
		for _, ct := range rawContainers {
			if ct.ImageID != "" {
				usedImages[ct.ImageID] = true
			}
			for _, m := range ct.Mounts {
				if m.Type == "volume" && m.Name != "" {
					usedVolumes[m.Name] = true
				}
			}
		}
	}

	// 2. Images
	var rawImages []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/images/json", nil, &rawImages); err != nil {
		return nil, fmt.Errorf("list docker images: %w", err)
	}
	images := make([]DockerImageItem, 0, len(rawImages))
	for _, img := range rawImages {
		tags := img.RepoTags
		if len(tags) == 0 {
			tags = []string{"<none>:<none>"}
		}
		images = append(images, DockerImageItem{
			ID:       img.ID,
			RepoTags: tags,
			Size:     img.Size,
			Created:  img.Created,
			InUse:    usedImages[img.ID],
		})
	}
	sort.Slice(images, func(i, j int) bool {
		if images[i].Size != images[j].Size {
			return images[i].Size > images[j].Size
		}
		return images[i].Created > images[j].Created
	})

	// 3. Volumes
	var rawVolResp struct {
		Volumes []struct {
			Name       string `json:"Name"`
			Driver     string `json:"Driver"`
			Mountpoint string `json:"Mountpoint"`
			CreatedAt  string `json:"CreatedAt"`
		} `json:"Volumes"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/volumes", nil, &rawVolResp); err != nil {
		return nil, fmt.Errorf("list docker volumes: %w", err)
	}
	volumes := make([]DockerVolumeItem, 0, len(rawVolResp.Volumes))
	for _, v := range rawVolResp.Volumes {
		volumes = append(volumes, DockerVolumeItem{
			Name:       v.Name,
			Driver:     v.Driver,
			Mountpoint: v.Mountpoint,
			CreatedAt:  v.CreatedAt,
			InUse:      usedVolumes[v.Name],
		})
	}
	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].InUse != volumes[j].InUse {
			return !volumes[i].InUse
		}
		return volumes[i].Name < volumes[j].Name
	})

	// 4. Networks
	var rawNets []struct {
		ID         string         `json:"Id"`
		Name       string         `json:"Name"`
		Driver     string         `json:"Driver"`
		Scope      string         `json:"Scope"`
		Internal   bool           `json:"Internal"`
		Containers map[string]any `json:"Containers"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/networks", nil, &rawNets); err != nil {
		return nil, fmt.Errorf("list docker networks: %w", err)
	}
	networks := make([]DockerNetworkItem, 0, len(rawNets))
	for _, n := range rawNets {
		networks = append(networks, DockerNetworkItem{
			ID:         n.ID,
			Name:       n.Name,
			Driver:     n.Driver,
			Scope:      n.Scope,
			Internal:   n.Internal,
			Containers: len(n.Containers),
			Protected:  protectedDockerNetworks[strings.ToLower(n.Name)],
		})
	}
	sort.Slice(networks, func(i, j int) bool {
		if networks[i].Protected != networks[j].Protected {
			return !networks[i].Protected
		}
		return networks[i].Name < networks[j].Name
	})

	return &DockerResourcesSnapshot{
		Images:   images,
		Volumes:  volumes,
		Networks: networks,
	}, nil
}

// RemoveDockerResource deletes a single image, volume, or network by ID/name.
func (c *Client) RemoveDockerResource(ctx context.Context, kind, id string, force bool) error {
	kind = strings.ToLower(strings.TrimSpace(kind))
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("resource id is required")
	}
	switch kind {
	case "image", "images":
		path := "/images/" + url.PathEscape(id)
		if force {
			path += "?force=1"
		}
		return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	case "volume", "volumes":
		path := "/volumes/" + url.PathEscape(id)
		if force {
			path += "?force=1"
		}
		return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	case "network", "networks":
		if protectedDockerNetworks[strings.ToLower(id)] {
			return fmt.Errorf("系统默认网络 %q 禁止删除", id)
		}
		return c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(id), nil, nil)
	default:
		return fmt.Errorf("unsupported docker resource kind %q", kind)
	}
}
