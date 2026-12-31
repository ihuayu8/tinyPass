package docker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tinypass/tinypass/internal/store"
)

const maxServiceFileBytes = 2 * 1024 * 1024 // 2 MB cap per read/write

type ServiceFileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	IsLink  bool   `json:"is_link,omitempty"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"mod_time"`
}

type ServiceFileRequest struct {
	Action        string `json:"action"` // list | read | write | mkdir | delete
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

type ServiceFileResponse struct {
	Path          string             `json:"path"`
	Entries       []ServiceFileEntry `json:"entries,omitempty"`
	ContentBase64 string             `json:"content_base64,omitempty"`
	Size          int64              `json:"size,omitempty"`
	IsBinary      bool               `json:"is_binary,omitempty"`
}

var protectedDeletePaths = map[string]bool{
	"/":     true,
	"/bin":  true,
	"/dev":  true,
	"/etc":  true,
	"/lib":  true,
	"/proc": true,
	"/root": true,
	"/sbin": true,
	"/sys":  true,
	"/usr":  true,
	"/var":  true,
}

func cleanContainerPath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("invalid path: null byte")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "/", nil
	}
	cleaned := path.Clean("/" + trimmed)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned, nil
}

// ParseLsLongOutput parses `ls -lnA` output (portable across Alpine BusyBox and GNU coreutils).
func ParseLsLongOutput(dirPath, raw string) []ServiceFileEntry {
	entries := make([]ServiceFileEntry, 0)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		// Standard columns: mode links uid gid size col5 col6 col7 name...
		// Example GNU/BusyBox: drwxr-xr-x 2 0 0 4096 Dec 31 08:00 app
		// Example GNU iso:     -rw-r--r-- 1 0 0 123 2025-01-01 08:00 file.txt
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		mode := fields[0]
		if len(mode) < 4 {
			continue
		}
		typeChar := mode[0]
		if typeChar != '-' && typeChar != 'd' && typeChar != 'l' && typeChar != 'c' && typeChar != 'b' && typeChar != 'p' && typeChar != 's' {
			continue
		}
		size, _ := strconv.ParseInt(fields[4], 10, 64)

		// Detect whether timestamp has 2 tokens (YYYY-MM-DD HH:MM) or 3 tokens (Mon DD HH:MM / Mon DD YYYY).
		nameStartCol := 8
		modTime := strings.Join(fields[5:8], " ")
		if strings.Count(fields[5], "-") == 2 && len(fields) >= 8 {
			nameStartCol = 7
			modTime = fields[5] + " " + fields[6]
		}
		if len(fields) <= nameStartCol {
			continue
		}

		// Extract exact filename preserving spaces by locating the start token sequentially.
		rest := line
		for i := 0; i < nameStartCol; i++ {
			rest = strings.TrimLeft(rest, " \t")
			idx := strings.IndexAny(rest, " \t")
			if idx < 0 {
				rest = ""
				break
			}
			rest = rest[idx:]
		}
		name := strings.TrimLeft(rest, " \t")
		if name == "" || name == "." || name == ".." {
			continue
		}
		isLink := typeChar == 'l'
		if isLink {
			if arrow := strings.Index(name, " -> "); arrow > 0 {
				name = name[:arrow]
			}
		}
		fullPath := path.Join(dirPath, name)
		entries = append(entries, ServiceFileEntry{
			Name:    name,
			Path:    fullPath,
			IsDir:   typeChar == 'd',
			IsLink:  isLink,
			Size:    size,
			Mode:    mode,
			ModTime: modTime,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries
}

func isBinaryBytes(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

// ManageServiceFiles lists, reads, edits, uploads, creates directories, or deletes files inside
// a service's primary running container without shell interpolation vulnerabilities.
func (e *Executor) ManageServiceFiles(ctx context.Context, svc *store.Service, req ServiceFileRequest) (*ServiceFileResponse, error) {
	if svc == nil {
		return nil, errors.New("service is required")
	}
	cleanPath, err := cleanContainerPath(req.Path)
	if err != nil {
		return nil, err
	}
	cid, err := e.ResolvePrimaryContainer(ctx, svc, "")
	if err != nil {
		return nil, fmt.Errorf("未找到运行中的服务容器（请先启动服务）: %w", err)
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "list", "":
		cmd := exec.CommandContext(ctx, "docker", "exec", cid, "ls", "-lnA", "--", cleanPath)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("读取目录 %s 失败: %s", cleanPath, msg)
		}
		return &ServiceFileResponse{
			Path:    cleanPath,
			Entries: ParseLsLongOutput(cleanPath, stdout.String()),
		}, nil

	case "read":
		// Check size first so huge binary files don't OOM control plane or agent.
		sizeCmd := exec.CommandContext(ctx, "docker", "exec", cid, "sh", "-c", `wc -c < "$1"`, "--", cleanPath)
		var sizeOut, sizeErr bytes.Buffer
		sizeCmd.Stdout = &sizeOut
		sizeCmd.Stderr = &sizeErr
		if err := sizeCmd.Run(); err != nil {
			msg := strings.TrimSpace(sizeErr.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("无法读取文件 %s: %s", cleanPath, msg)
		}
		fileSize, _ := strconv.ParseInt(strings.TrimSpace(sizeOut.String()), 10, 64)
		if fileSize > maxServiceFileBytes {
			return nil, fmt.Errorf("文件体积 (%d KB) 超过在线查看/下载上限 (2 MB)", fileSize/1024)
		}

		readCmd := exec.CommandContext(ctx, "docker", "exec", cid, "cat", "--", cleanPath)
		var outBuf, errBuf bytes.Buffer
		readCmd.Stdout = &outBuf
		readCmd.Stderr = &errBuf
		if err := readCmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("读取文件内容失败: %s", msg)
		}
		raw := outBuf.Bytes()
		return &ServiceFileResponse{
			Path:          cleanPath,
			ContentBase64: base64.StdEncoding.EncodeToString(raw),
			Size:          int64(len(raw)),
			IsBinary:      isBinaryBytes(raw),
		}, nil

	case "write":
		raw, err := base64.StdEncoding.DecodeString(req.ContentBase64)
		if err != nil {
			return nil, fmt.Errorf("invalid content_base64: %w", err)
		}
		if len(raw) > maxServiceFileBytes {
			return nil, fmt.Errorf("写入内容体积超过上限 (2 MB)")
		}
		writeCmd := exec.CommandContext(ctx, "docker", "exec", "-i", cid, "sh", "-c", `cat > "$1"`, "--", cleanPath)
		writeCmd.Stdin = bytes.NewReader(raw)
		var errBuf bytes.Buffer
		writeCmd.Stderr = &errBuf
		if err := writeCmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("写入文件 %s 失败: %s", cleanPath, msg)
		}
		return &ServiceFileResponse{
			Path: cleanPath,
			Size: int64(len(raw)),
		}, nil

	case "mkdir":
		cmd := exec.CommandContext(ctx, "docker", "exec", cid, "mkdir", "-p", "--", cleanPath)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("创建目录失败: %s", msg)
		}
		return &ServiceFileResponse{Path: cleanPath}, nil

	case "delete":
		if protectedDeletePaths[cleanPath] {
			return nil, fmt.Errorf("禁止删除系统核心目录 %s", cleanPath)
		}
		cmd := exec.CommandContext(ctx, "docker", "exec", cid, "rm", "-rf", "--", cleanPath)
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("删除路径失败: %s", msg)
		}
		return &ServiceFileResponse{Path: cleanPath}, nil

	default:
		return nil, fmt.Errorf("unsupported file action %q", req.Action)
	}
}
