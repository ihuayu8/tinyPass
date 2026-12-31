package ai

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/tinypass/tinypass/internal/store"
)

const (
	MaxAttachmentsPerMessage = 5
	MaxImageAttachmentBytes  = 4 * 1024 * 1024 // 4 MB decoded binary image
	MaxTextAttachmentRunes   = 120000          // ~120K chars per text file
	MaxTotalTextRunes        = 240000          // total text across all attachments in one message
)

var allowedImageMIMEs = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

// ValidateAttachments sanitizes and enforces size/type limits on user-supplied attachments.
func ValidateAttachments(in []store.AIAttachment) ([]store.AIAttachment, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxAttachmentsPerMessage {
		return nil, fmt.Errorf("单条消息最多支持 %d 个附件", MaxAttachmentsPerMessage)
	}

	out := make([]store.AIAttachment, 0, len(in))
	totalTextRunes := 0
	for i, att := range in {
		name := strings.TrimSpace(att.Name)
		name = strings.ReplaceAll(name, "\\", "/")
		name = path.Base(name)
		if name == "" || name == "." || name == "/" {
			name = fmt.Sprintf("attachment-%d", i+1)
		}
		if len([]rune(name)) > 160 {
			name = string([]rune(name)[:160])
		}

		kind := strings.ToLower(strings.TrimSpace(att.Kind))
		mimeType := strings.ToLower(strings.TrimSpace(att.MimeType))
		if semi := strings.Index(mimeType, ";"); semi > 0 {
			mimeType = strings.TrimSpace(mimeType[:semi])
		}
		if mimeType == "image/jpg" {
			mimeType = "image/jpeg"
		}
		if kind == "" {
			if strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(att.DataURL, "data:image/") {
				kind = "image"
			} else {
				kind = "text"
			}
		}

		id := strings.TrimSpace(att.ID)
		if id == "" {
			id = store.NewID()
		}

		switch kind {
		case "image":
			parsedMIME, b64Data, err := parseImageDataURL(att.DataURL)
			if err != nil {
				return nil, fmt.Errorf("图片附件 %q 格式无效: %w", name, err)
			}
			if !allowedImageMIMEs[parsedMIME] {
				return nil, fmt.Errorf("图片附件 %q 不支持的类型 %s（支持 PNG/JPEG/WebP/GIF）", name, parsedMIME)
			}
			rawBytes, err := base64.StdEncoding.DecodeString(b64Data)
			if err != nil {
				return nil, fmt.Errorf("图片附件 %q Base64 解码失败", name)
			}
			if len(rawBytes) == 0 {
				return nil, fmt.Errorf("图片附件 %q 内容为空", name)
			}
			if len(rawBytes) > MaxImageAttachmentBytes {
				return nil, fmt.Errorf("图片附件 %q 超过 4 MB 大小限制", name)
			}
			out = append(out, store.AIAttachment{
				ID:       id,
				Name:     name,
				MimeType: parsedMIME,
				Kind:     "image",
				Size:     int64(len(rawBytes)),
				DataURL:  "data:" + parsedMIME + ";base64," + b64Data,
			})

		case "text":
			if strings.ContainsRune(att.Text, '\x00') || !utf8.ValidString(att.Text) {
				return nil, fmt.Errorf("文件附件 %q 包含非文本二进制内容，请上传图片或纯文本/配置/日志文件", name)
			}
			if mimeType == "" {
				mimeType = "text/plain"
			}
			text := att.Text
			origSize := att.Size
			if origSize <= 0 {
				origSize = int64(len(text))
			}
			truncated := att.Truncated
			runes := []rune(text)
			maxAllowed := MaxTextAttachmentRunes
			if rem := MaxTotalTextRunes - totalTextRunes; rem < maxAllowed {
				maxAllowed = rem
			}
			if maxAllowed <= 0 {
				return nil, errors.New("附件文本总大小超过限制，请精简附件数量或内容")
			}
			if len(runes) > maxAllowed {
				text = string(runes[:maxAllowed])
				truncated = true
			}
			totalTextRunes += len([]rune(text))
			out = append(out, store.AIAttachment{
				ID:        id,
				Name:      name,
				MimeType:  mimeType,
				Kind:      "text",
				Size:      origSize,
				Text:      text,
				Truncated: truncated,
			})

		default:
			return nil, fmt.Errorf("附件 %q 类型不支持: %s", name, kind)
		}
	}
	return out, nil
}

func parseImageDataURL(dataURL string) (string, string, error) {
	dataURL = strings.TrimSpace(dataURL)
	if !strings.HasPrefix(dataURL, "data:") {
		return "", "", errors.New("missing data: prefix")
	}
	comma := strings.Index(dataURL, ",")
	if comma < 0 {
		return "", "", errors.New("missing base64 separator")
	}
	header := dataURL[5:comma]
	if !strings.HasSuffix(strings.ToLower(header), ";base64") {
		return "", "", errors.New("image data must be base64 encoded")
	}
	mimeType := strings.ToLower(strings.TrimSpace(header[:len(header)-len(";base64")]))
	if mimeType == "image/jpg" {
		mimeType = "image/jpeg"
	}
	b64 := strings.TrimSpace(dataURL[comma+1:])
	if b64 == "" {
		return "", "", errors.New("empty base64 payload")
	}
	return mimeType, b64, nil
}

func codeFenceLang(filename string) string {
	ext := strings.ToLower(path.Ext(filename))
	switch ext {
	case ".yml", ".yaml":
		return "yaml"
	case ".json":
		return "json"
	case ".go":
		return "go"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx":
		return "javascript"
	case ".sh", ".bash":
		return "bash"
	case ".py":
		return "python"
	case ".sql":
		return "sql"
	case ".toml":
		return "toml"
	case ".xml", ".html":
		return "xml"
	case ".md":
		return "markdown"
	case ".conf", ".ini", ".env":
		return "ini"
	default:
		if strings.EqualFold(path.Base(filename), "Dockerfile") {
			return "dockerfile"
		}
		return ""
	}
}

func formatAttachmentTextBlock(text string, atts []store.AIAttachment, includeImages bool) string {
	var b strings.Builder
	trimmed := strings.TrimSpace(text)
	if trimmed != "" {
		b.WriteString(trimmed)
	}
	for _, att := range atts {
		if att.Kind == "text" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			truncNote := ""
			if att.Truncated {
				truncNote = ", truncated"
			}
			fmt.Fprintf(&b, "[Attached file: %s (%s, %d bytes%s)]\n```%s\n%s\n```",
				att.Name, att.MimeType, att.Size, truncNote, codeFenceLang(att.Name), att.Text)
		} else if att.Kind == "image" && !includeImages {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			fmt.Fprintf(&b, "[Image attachment previously sent: %s (%s)]", att.Name, att.MimeType)
		}
	}
	if b.Len() == 0 && len(atts) > 0 {
		b.WriteString("Please analyze the attached file(s).")
	}
	return b.String()
}

// buildOpenAIUserContent returns a plain string when there are no active image attachments
// (maximizing compatibility with DeepSeek/Ollama/text-only OpenAI endpoints), or an OpenAI
// multimodal content part array when image attachments are present.
func buildOpenAIUserContent(text string, atts []store.AIAttachment, includeImages bool) any {
	combined := formatAttachmentTextBlock(text, atts, includeImages)
	if !includeImages {
		return combined
	}
	var images []store.AIAttachment
	for _, att := range atts {
		if att.Kind == "image" && att.DataURL != "" {
			images = append(images, att)
		}
	}
	if len(images) == 0 {
		return combined
	}
	parts := make([]map[string]any, 0, len(images)+1)
	if combined != "" {
		parts = append(parts, map[string]any{"type": "text", "text": combined})
	}
	for _, img := range images {
		parts = append(parts, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": img.DataURL,
			},
		})
	}
	return parts
}

// buildAnthropicUserContent builds either a plain string or Anthropic native image + text blocks.
func buildAnthropicUserContent(text string, atts []store.AIAttachment, includeImages bool) any {
	combined := formatAttachmentTextBlock(text, atts, includeImages)
	if !includeImages {
		return combined
	}
	var images []store.AIAttachment
	for _, att := range atts {
		if att.Kind == "image" && att.DataURL != "" {
			images = append(images, att)
		}
	}
	if len(images) == 0 {
		return combined
	}
	blocks := make([]map[string]any, 0, len(images)+1)
	for _, img := range images {
		mimeType, b64Data, err := parseImageDataURL(img.DataURL)
		if err != nil {
			continue
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mimeType,
				"data":       b64Data,
			},
		})
	}
	if combined != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": combined})
	}
	if len(blocks) == 0 {
		return combined
	}
	return blocks
}

// recentImageTurnIndexes returns the indices of the most recent N history messages containing images,
// preventing multi-turn conversations from re-uploading huge historical screenshots forever.
func recentImageTurnIndexes(history []ChatMessage, keep int) map[int]bool {
	allowed := map[int]bool{}
	found := 0
	for i := len(history) - 1; i >= 0 && found < keep; i-- {
		if history[i].Role != "user" {
			continue
		}
		for _, att := range history[i].Attachments {
			if att.Kind == "image" && att.DataURL != "" {
				allowed[i] = true
				found++
				break
			}
		}
	}
	return allowed
}
