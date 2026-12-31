package docker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

const VolumeBackupManifestFilename = "tinypass-volumes-manifest.json"

// VolumeBackupEntry describes a single volume or bind mount archived in a service volume backup.
type VolumeBackupEntry struct {
	Index    int    `json:"index"`
	Dir      string `json:"dir"`
	Type     string `json:"type"` // volume | bind
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// VolumeBackupManifest is embedded as tinypass-volumes-manifest.json at the root of every volume backup archive.
type VolumeBackupManifest struct {
	Version     int                 `json:"version"`
	ServiceID   string              `json:"service_id"`
	ServiceName string              `json:"service_name"`
	ServiceType string              `json:"service_type"`
	CreatedAt   int64               `json:"created_at"`
	Volumes     []VolumeBackupEntry `json:"volumes"`
}

func isSkippedSystemMount(source, target string) bool {
	s := strings.TrimSpace(source)
	t := strings.TrimSpace(target)
	if s == "" || t == "" {
		return true
	}
	if strings.ContainsAny(s, "\r\n\x00") || strings.ContainsAny(t, "\r\n\x00") {
		return true
	}
	for _, sys := range []string{"/var/run/docker.sock", "/run/docker.sock", "/etc/localtime", "/etc/timezone", "/proc", "/sys"} {
		if s == sys || t == sys {
			return true
		}
	}
	return false
}

// ResolveServiceBackupVolumes returns the deduplicated list of backupable volumes/bind mounts for a service.
// For Compose services without explicit svc.Volumes, it inspects live Compose containers to discover mounts.
func (e *Executor) ResolveServiceBackupVolumes(ctx context.Context, svc *store.Service) ([]VolumeBackupEntry, error) {
	if svc == nil {
		return nil, errors.New("service is required")
	}

	var raw []store.VolumeMount
	for _, v := range svc.Volumes {
		if isSkippedSystemMount(v.Source, v.Target) {
			continue
		}
		mType := strings.ToLower(strings.TrimSpace(v.Type))
		if mType != "bind" {
			mType = "volume"
		}
		raw = append(raw, store.VolumeMount{
			Type:     mType,
			Source:   strings.TrimSpace(v.Source),
			Target:   strings.TrimSpace(v.Target),
			ReadOnly: v.ReadOnly,
		})
	}

	// For Compose services without explicit Volumes metadata, inspect running/stopped containers in the stack.
	if len(raw) == 0 && svc.Type == "compose" && e != nil && e.client != nil {
		proj := composeProjectName(svc)
		if list, err := e.client.ListContainers(ctx, true); err == nil {
			for _, c := range list {
				if c.Labels["com.docker.compose.project"] != proj {
					continue
				}
				var detail struct {
					Mounts []struct {
						Type        string `json:"Type"`
						Name        string `json:"Name"`
						Source      string `json:"Source"`
						Destination string `json:"Destination"`
						RW          bool   `json:"RW"`
					} `json:"Mounts"`
				}
				if err := e.client.doJSON(ctx, "GET", "/containers/"+c.ID+"/json", nil, &detail); err != nil {
					continue
				}
				for _, m := range detail.Mounts {
					mType := strings.ToLower(strings.TrimSpace(m.Type))
					src := strings.TrimSpace(m.Source)
					if mType == "volume" {
						if strings.TrimSpace(m.Name) != "" {
							src = strings.TrimSpace(m.Name)
						}
					} else if mType != "bind" {
						continue
					}
					if isSkippedSystemMount(src, m.Destination) {
						continue
					}
					raw = append(raw, store.VolumeMount{
						Type:     mType,
						Source:   src,
						Target:   strings.TrimSpace(m.Destination),
						ReadOnly: !m.RW,
					})
				}
			}
		}
	}

	seen := make(map[string]bool, len(raw))
	entries := make([]VolumeBackupEntry, 0, len(raw))
	for _, v := range raw {
		src := v.Source
		if v.Type == "bind" {
			if absSrc, err := filepath.Abs(src); err == nil {
				src = absSrc
			}
		}
		key := v.Type + "|" + src + "|" + v.Target
		if seen[key] {
			continue
		}
		seen[key] = true
		idx := len(entries)
		entries = append(entries, VolumeBackupEntry{
			Index:    idx,
			Dir:      fmt.Sprintf("vol_%d", idx),
			Type:     v.Type,
			Source:   src,
			Target:   v.Target,
			ReadOnly: v.ReadOnly,
		})
	}
	return entries, nil
}

func (e *Executor) resolveBackupHelperImage(ctx context.Context, preferred string) string {
	if e != nil && e.client != nil {
		if self, err := e.client.InspectSelfContainer(ctx); err == nil && self != nil && strings.TrimSpace(self.Config.Image) != "" {
			return strings.TrimSpace(self.Config.Image)
		}
	}
	if img := strings.TrimSpace(preferred); img != "" {
		return img
	}
	return "huayu8/tinypass:latest"
}

func dockerMountFlag(mType, source, target string, readOnly bool) string {
	if mType != "bind" {
		mType = "volume"
	}
	// Docker --mount uses CSV syntax; escape commas defensively.
	parts := []string{
		"type=" + mType,
		"source=" + source,
		"target=" + target,
	}
	if readOnly {
		parts = append(parts, "readonly")
	}
	return strings.Join(parts, ",")
}

// BackupServiceVolumes archives all persistent volumes/bind mounts of a service into a gzip-compressed tar stream.
// It uses a short-lived helper container mounting each volume read-only so it works even for scratch/distroless
// images or temporarily stopped services.
func (e *Executor) BackupServiceVolumes(ctx context.Context, svc *store.Service, helperImage string, dst io.Writer) (*VolumeBackupManifest, error) {
	entries, err := e.ResolveServiceBackupVolumes(ctx, svc)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("该服务尚未配置持久化数据卷，请先在「配置」中添加数据卷后再执行备份")
	}

	manifest := &VolumeBackupManifest{
		Version:     1,
		ServiceID:   svc.ID,
		ServiceName: svc.Name,
		ServiceType: svc.Type,
		CreatedAt:   time.Now().Unix(),
		Volumes:     entries,
	}
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestB64 := base64.StdEncoding.EncodeToString(manifestRaw)

	img := e.resolveBackupHelperImage(ctx, helperImage)
	args := []string{"run", "--rm", "--entrypoint", "/bin/sh", "-e", "TP_MANIFEST_B64=" + manifestB64}
	for _, entry := range entries {
		args = append(args, "--mount", dockerMountFlag(entry.Type, entry.Source, "/backup/"+entry.Dir, true))
	}
	script := fmt.Sprintf(
		"set -eu; mkdir -p /backup; printf '%%s' \"$TP_MANIFEST_B64\" | base64 -d > /backup/%s; tar -cf - -C /backup .",
		VolumeBackupManifestFilename,
	)
	args = append(args, img, "-c", script)

	gz := gzip.NewWriter(dst)
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = gz
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	closeErr := gz.Close()
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, fmt.Errorf("volume backup failed: %s", msg)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("finalize volume backup gzip: %w", closeErr)
	}
	return manifest, nil
}

// ReadVolumeBackupManifest extracts and parses tinypass-volumes-manifest.json from a volume backup .tar.gz archive.
func ReadVolumeBackupManifest(archivePath string) (*VolumeBackupManifest, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar header: %w", err)
		}
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(hdr.Name)), "./")
		if clean == VolumeBackupManifestFilename {
			data, rerr := io.ReadAll(io.LimitReader(tr, 2*1024*1024))
			if rerr != nil {
				return nil, rerr
			}
			var m VolumeBackupManifest
			if uerr := json.Unmarshal(data, &m); uerr != nil {
				return nil, fmt.Errorf("parse volume backup manifest: %w", uerr)
			}
			return &m, nil
		}
	}
	return nil, errors.New("备份归档缺少数据卷清单文件 (tinypass-volumes-manifest.json)")
}

// RestoreServiceVolumes extracts a volume backup .tar.gz archive and restores each writable volume's contents.
func (e *Executor) RestoreServiceVolumes(ctx context.Context, svc *store.Service, helperImage string, archivePath string) error {
	manifest, err := ReadVolumeBackupManifest(archivePath)
	if err != nil {
		return err
	}
	if len(manifest.Volumes) == 0 {
		return errors.New("备份归档中没有可恢复的数据卷条目")
	}

	// Prefer matching current service volumes by target/source so renamed/moved mounts stay consistent,
	// falling back to the manifest's recorded source when still valid.
	currentVols, _ := e.ResolveServiceBackupVolumes(ctx, svc)
	curByTarget := make(map[string]VolumeBackupEntry, len(currentVols))
	for _, cv := range currentVols {
		curByTarget[cv.Target] = cv
	}

	type restoreTarget struct {
		dir    string
		mType  string
		source string
	}
	var targets []restoreTarget
	for _, entry := range manifest.Volumes {
		if entry.ReadOnly || isSkippedSystemMount(entry.Source, entry.Target) {
			continue
		}
		mType := entry.Type
		source := entry.Source
		if cv, ok := curByTarget[entry.Target]; ok {
			if cv.ReadOnly {
				continue
			}
			mType = cv.Type
			source = cv.Source
		}
		if strings.TrimSpace(entry.Dir) == "" || strings.ContainsAny(entry.Dir, "/\\..") {
			continue
		}
		targets = append(targets, restoreTarget{
			dir:    entry.Dir,
			mType:  mType,
			source: source,
		})
	}
	if len(targets) == 0 {
		return errors.New("没有可写入的目标数据卷可供恢复（只读挂载无法覆盖恢复）")
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open backup archive: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open gzip reader: %w", err)
	}
	defer gz.Close()

	img := e.resolveBackupHelperImage(ctx, helperImage)
	args := []string{"run", "--rm", "-i", "--entrypoint", "/bin/sh"}
	for _, t := range targets {
		args = append(args, "--mount", dockerMountFlag(t.mType, t.source, "/restore/"+t.dir, false))
	}
	script := `set -eu
mkdir -p /tmp/tp-restore
tar -xf - -C /tmp/tp-restore
for d in /tmp/tp-restore/vol_*; do
  [ -d "$d" ] || continue
  name="$(basename "$d")"
  dst="/restore/$name"
  if [ -d "$dst" ]; then
    find "$dst" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
    cp -a "$d/." "$dst/"
  fi
done`
	args = append(args, img, "-c", script)

	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = gz
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("volume restore failed: %s", msg)
	}
	return nil
}
