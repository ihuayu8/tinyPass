package backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

const (
	defaultMultipartThreshold int64 = 32 * 1024 * 1024 // switch to multipart upload above 32 MB
	defaultMultipartPartSize  int64 = 16 * 1024 * 1024 // 16 MB per part (minimum S3 part size is 5 MB)
	maxS3UploadAttempts             = 3
)

// S3Client is a zero-dependency AWS Signature V4 S3-compatible client
// supporting AWS S3, Cloudflare R2, MinIO, RustFS, Aliyun OSS, Tencent COS, and Huawei OBS.
type S3Client struct {
	cfg                store.BackupStorage
	httpClient         *http.Client
	multipartThreshold int64
	multipartPartSize  int64
	retryBaseDelay     time.Duration
}

func NewS3Client(cfg store.BackupStorage) *S3Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 2 * time.Minute,
		// Avoid Go auto-adding Accept-Encoding: gzip or HTTP/2 Host header quirks on S3 gateways.
		DisableCompression: true,
		ForceAttemptHTTP2:  false,
	}
	return &S3Client{
		cfg:                cfg,
		httpClient:         &http.Client{Transport: transport, Timeout: 15 * time.Minute},
		multipartThreshold: defaultMultipartThreshold,
		multipartPartSize:  defaultMultipartPartSize,
		retryBaseDelay:     time.Second,
	}
}

func isVirtualHostedOnlyEndpoint(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if idx := strings.IndexByte(h, ':'); idx >= 0 {
		h = h[:idx]
	}
	for _, suffix := range []string{
		".aliyuncs.com",
		".myqcloud.com",
		".myhuaweicloud.com",
		".qiniucs.com",
		".ksyuncs.com",
	} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

// awsURIEncode encodes a string per AWS SigV4 RFC 3986 rules.
// When encodeSlash is false, '/' is preserved as path separator.
func awsURIEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else if c == '/' && !encodeSlash {
			b.WriteByte('/')
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// awsCanonicalQuery returns the sorted, RFC-3986 encoded query string required by AWS SigV4.
func awsCanonicalQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	type kv struct{ k, v string }
	var pairs []kv
	for _, part := range strings.Split(rawQuery, "&") {
		if part == "" {
			continue
		}
		kRaw, vRaw, hasEq := strings.Cut(part, "=")
		kUnesc, err := url.QueryUnescape(kRaw)
		if err != nil {
			kUnesc = kRaw
		}
		vUnesc := ""
		if hasEq {
			if u, err := url.QueryUnescape(vRaw); err == nil {
				vUnesc = u
			} else {
				vUnesc = vRaw
			}
		}
		pairs = append(pairs, kv{
			k: awsURIEncode(kUnesc, true),
			v: awsURIEncode(vUnesc, true),
		})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.k + "=" + p.v
	}
	return strings.Join(out, "&")
}

func normalizedHost(u *url.URL) string {
	host := u.Host
	if u.Scheme == "https" && strings.HasSuffix(host, ":443") {
		return strings.TrimSuffix(host, ":443")
	}
	if u.Scheme == "http" && strings.HasSuffix(host, ":80") {
		return strings.TrimSuffix(host, ":80")
	}
	return host
}

// buildURL builds an S3 URL and its exact SigV4 CanonicalURI for either a bucket-level
// operation (key == "") or an object-level operation (key != "").
func (c *S3Client) buildURL(key, rawQuery string) (*url.URL, string, error) {
	ep := strings.TrimRight(strings.TrimSpace(c.cfg.Endpoint), "/")
	if ep == "" {
		return nil, "", fmt.Errorf("s3 endpoint is required")
	}
	bucket := strings.Trim(strings.TrimSpace(c.cfg.Bucket), "/")
	if bucket == "" {
		return nil, "", fmt.Errorf("s3 bucket is required")
	}
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return nil, "", err
	}

	hostLower := strings.ToLower(u.Hostname())
	bucketLower := strings.ToLower(bucket)
	alreadyVirtualHosted := strings.HasPrefix(hostLower, bucketLower+".")
	useVirtualHost := alreadyVirtualHosted || isVirtualHostedOnlyEndpoint(u.Host)

	if useVirtualHost && !alreadyVirtualHosted {
		u.Host = bucket + "." + u.Host
	}

	// Preserve optional custom reverse-proxy base path unless it duplicates /<bucket>.
	basePath := strings.TrimRight(u.Path, "/")
	if !useVirtualHost && strings.EqualFold(strings.Trim(basePath, "/"), bucket) {
		basePath = ""
	}

	cleanKey := strings.TrimLeft(strings.TrimSpace(key), "/")
	var rawPath string
	if useVirtualHost {
		if cleanKey == "" {
			rawPath = basePath + "/"
		} else {
			rawPath = basePath + "/" + cleanKey
		}
	} else {
		if cleanKey == "" {
			rawPath = basePath + "/" + bucket
		} else {
			rawPath = basePath + "/" + bucket + "/" + cleanKey
		}
	}
	// Collapse accidental double slashes
	for strings.Contains(rawPath, "//") {
		rawPath = strings.ReplaceAll(rawPath, "//", "/")
	}

	canonicalURI := awsURIEncode(rawPath, false)
	u.Path = rawPath
	u.RawPath = canonicalURI
	u.RawQuery = rawQuery
	return u, canonicalURI, nil
}

func (c *S3Client) objectURL(key string) (string, string, error) {
	u, canonicalURI, err := c.buildURL(key, "")
	if err != nil {
		return "", "", err
	}
	return u.String(), canonicalURI, nil
}

func formatS3Error(op string, resp *http.Response, body []byte) error {
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		detail = http.StatusText(resp.StatusCode)
	}
	if reqID := strings.TrimSpace(resp.Header.Get("X-Amz-Request-Id")); reqID != "" {
		return fmt.Errorf("s3 %s (%d, req=%s): %s", op, resp.StatusCode, reqID, detail)
	}
	return fmt.Errorf("s3 %s (%d): %s", op, resp.StatusCode, detail)
}

func isRetryableS3Status(code int) bool {
	return code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout ||
		code == http.StatusRequestTimeout ||
		code == http.StatusTooManyRequests
}

func hashFileSHA256(f *os.File) (string, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// UploadFile streams a local file to S3 with AWS SigV4 signing, automatic retries on
// transient 5xx responses, and S3 Multipart Upload for large archives.
func (c *S3Client) UploadFile(ctx context.Context, localPath, key string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	threshold := c.multipartThreshold
	if threshold <= 0 {
		threshold = defaultMultipartThreshold
	}
	if st.Size() > threshold {
		return c.uploadMultipart(ctx, f, st.Size(), key)
	}
	return c.uploadSinglePut(ctx, f, key)
}

func (c *S3Client) uploadSinglePut(ctx context.Context, f *os.File, key string) error {
	payloadHash, size, err := hashFileSHA256(f)
	if err != nil {
		return err
	}
	u, canonicalURI, err := c.buildURL(key, "")
	if err != nil {
		return err
	}
	fullURL := u.String()

	var lastErr error
	for attempt := 0; attempt < maxS3UploadAttempts; attempt++ {
		if attempt > 0 {
			delay := c.retryBaseDelay * time.Duration(1<<(attempt-1))
			if delay <= 0 {
				delay = time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}

		reader := io.NewSectionReader(f, 0, size)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, fullURL, reader)
		if err != nil {
			return err
		}
		req.ContentLength = size
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(io.NewSectionReader(f, 0, size)), nil
		}
		req.Header.Set("Content-Type", "application/gzip")
		c.signV4(req, canonicalURI, payloadHash)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return err
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		if resp.StatusCode < 300 {
			return nil
		}
		lastErr = formatS3Error("put", resp, body)
		if !isRetryableS3Status(resp.StatusCode) {
			return lastErr
		}
	}
	return lastErr
}

type initiateMultipartResult struct {
	UploadID string `xml:"UploadId"`
}

type completeMultipartPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

type completeMultipartRequest struct {
	XMLName xml.Name                `xml:"CompleteMultipartUpload"`
	Parts   []completeMultipartPart `xml:"Part"`
}

func (c *S3Client) uploadMultipart(ctx context.Context, f *os.File, totalSize int64, key string) error {
	partSize := c.multipartPartSize
	if partSize < 5*1024*1024 {
		partSize = defaultMultipartPartSize
	}

	// 1. InitiateMultipartUpload: POST /<key>?uploads=
	initURL, canonicalURI, err := c.buildURL(key, "uploads=")
	if err != nil {
		return err
	}
	initReq, err := http.NewRequestWithContext(ctx, http.MethodPost, initURL.String(), nil)
	if err != nil {
		return err
	}
	initReq.Header.Set("Content-Type", "application/gzip")
	c.signV4(initReq, canonicalURI, sha256Hex(nil))

	initResp, err := c.httpClient.Do(initReq)
	if err != nil {
		return err
	}
	initBody, _ := io.ReadAll(io.LimitReader(initResp.Body, 64*1024))
	_ = initResp.Body.Close()
	if initResp.StatusCode >= 300 {
		// Fall back to single PUT if a minimal S3 gateway does not support multipart uploads.
		if initResp.StatusCode == http.StatusNotImplemented || initResp.StatusCode == http.StatusMethodNotAllowed {
			return c.uploadSinglePut(ctx, f, key)
		}
		return formatS3Error("multipart init", initResp, initBody)
	}
	var initOut initiateMultipartResult
	if err := xml.Unmarshal(initBody, &initOut); err != nil || strings.TrimSpace(initOut.UploadID) == "" {
		return fmt.Errorf("s3 multipart init: invalid response (%s)", strings.TrimSpace(string(initBody)))
	}
	uploadID := strings.TrimSpace(initOut.UploadID)

	abort := func() {
		aCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		abortURL, cURI, aerr := c.buildURL(key, "uploadId="+url.QueryEscape(uploadID))
		if aerr != nil {
			return
		}
		req, aerr := http.NewRequestWithContext(aCtx, http.MethodDelete, abortURL.String(), nil)
		if aerr != nil {
			return
		}
		c.signV4(req, cURI, sha256Hex(nil))
		if resp, derr := c.httpClient.Do(req); derr == nil {
			_ = resp.Body.Close()
		}
	}

	// 2. UploadPart loop with per-part retry
	var completed []completeMultipartPart
	partNum := 1
	for offset := int64(0); offset < totalSize; offset += partSize {
		n := partSize
		if offset+n > totalSize {
			n = totalSize - offset
		}
		partHashH := sha256.New()
		if _, err := io.Copy(partHashH, io.NewSectionReader(f, offset, n)); err != nil {
			abort()
			return err
		}
		partHash := hex.EncodeToString(partHashH.Sum(nil))
		partQuery := fmt.Sprintf("partNumber=%d&uploadId=%s", partNum, url.QueryEscape(uploadID))
		partURL, pURI, err := c.buildURL(key, partQuery)
		if err != nil {
			abort()
			return err
		}

		var etag string
		var lastErr error
		for attempt := 0; attempt < maxS3UploadAttempts; attempt++ {
			if attempt > 0 {
				delay := c.retryBaseDelay * time.Duration(1<<(attempt-1))
				if delay <= 0 {
					delay = time.Second
				}
				select {
				case <-ctx.Done():
					abort()
					return ctx.Err()
				case <-time.After(delay):
				}
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, partURL.String(), io.NewSectionReader(f, offset, n))
			if err != nil {
				abort()
				return err
			}
			req.ContentLength = n
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(io.NewSectionReader(f, offset, n)), nil
			}
			c.signV4(req, pURI, partHash)

			resp, err := c.httpClient.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			_ = resp.Body.Close()
			if resp.StatusCode < 300 {
				etag = strings.TrimSpace(resp.Header.Get("ETag"))
				lastErr = nil
				break
			}
			lastErr = formatS3Error("upload part "+strconv.Itoa(partNum), resp, body)
			if !isRetryableS3Status(resp.StatusCode) {
				break
			}
		}
		if lastErr != nil {
			abort()
			return lastErr
		}
		completed = append(completed, completeMultipartPart{PartNumber: partNum, ETag: etag})
		partNum++
	}

	// 3. CompleteMultipartUpload
	xmlPayload, err := xml.Marshal(completeMultipartRequest{Parts: completed})
	if err != nil {
		abort()
		return err
	}
	compURL, compURI, err := c.buildURL(key, "uploadId="+url.QueryEscape(uploadID))
	if err != nil {
		abort()
		return err
	}
	compReq, err := http.NewRequestWithContext(ctx, http.MethodPost, compURL.String(), bytes.NewReader(xmlPayload))
	if err != nil {
		abort()
		return err
	}
	compReq.ContentLength = int64(len(xmlPayload))
	compReq.Header.Set("Content-Type", "application/xml")
	c.signV4(compReq, compURI, sha256Hex(xmlPayload))

	compResp, err := c.httpClient.Do(compReq)
	if err != nil {
		abort()
		return err
	}
	compBody, _ := io.ReadAll(io.LimitReader(compResp.Body, 4096))
	_ = compResp.Body.Close()
	if compResp.StatusCode >= 300 {
		abort()
		return formatS3Error("multipart complete", compResp, compBody)
	}
	return nil
}

// DownloadFile retrieves an S3 object to dstPath.
func (c *S3Client) DownloadFile(ctx context.Context, key, dstPath string) error {
	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := c.DownloadToWriter(ctx, key, f); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}

// DownloadToWriter streams an S3 object directly to w (used for proxied downloads when local copy is absent).
func (c *S3Client) DownloadToWriter(ctx context.Context, key string, w io.Writer) error {
	u, canonicalURI, err := c.buildURL(key, "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	c.signV4(req, canonicalURI, sha256Hex(nil))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return formatS3Error("get", resp, msg)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// DeleteObject removes a single object from S3 (best-effort when deleting a backup record).
func (c *S3Client) DeleteObject(ctx context.Context, key string) error {
	u, canonicalURI, err := c.buildURL(key, "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	c.signV4(req, canonicalURI, sha256Hex(nil))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return formatS3Error("delete", resp, msg)
	}
	return nil
}

// TestConnection validates S3 endpoint reachability, credentials, bucket access, AND PutObject/DeleteObject write capability.
func (c *S3Client) TestConnection(ctx context.Context) error {
	tCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// 1. Verify bucket reachability (GET ?list-type=2&max-keys=1, fallback HEAD if list permission is restricted).
	u, canonicalURI, err := c.buildURL("", "list-type=2&max-keys=1")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(tCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	c.signV4(req, canonicalURI, sha256Hex(nil))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusForbidden {
		return formatS3Error("test", resp, body)
	}

	// 2. Verify actual PutObject + DeleteObject compatibility (catches PUT-only 500/403 issues upfront).
	prefix := strings.Trim(c.cfg.Prefix, "/")
	probeKey := fmt.Sprintf(".tinypass-probe-%d", time.Now().UnixNano())
	if prefix != "" {
		probeKey = prefix + "/" + probeKey
	}
	probeBody := []byte("tinypass-s3-probe")
	pu, pURI, err := c.buildURL(probeKey, "")
	if err != nil {
		return err
	}
	pReq, err := http.NewRequestWithContext(tCtx, http.MethodPut, pu.String(), bytes.NewReader(probeBody))
	if err != nil {
		return err
	}
	pReq.ContentLength = int64(len(probeBody))
	pReq.Header.Set("Content-Type", "text/plain")
	c.signV4(pReq, pURI, sha256Hex(probeBody))
	pResp, err := c.httpClient.Do(pReq)
	if err != nil {
		return fmt.Errorf("s3 write probe failed: %w", err)
	}
	pMsg, _ := io.ReadAll(io.LimitReader(pResp.Body, 1024))
	_ = pResp.Body.Close()
	if pResp.StatusCode >= 300 {
		return formatS3Error("put probe", pResp, pMsg)
	}
	_ = c.DeleteObject(tCtx, probeKey)
	return nil
}

func (c *S3Client) signV4(req *http.Request, canonicalURI, payloadHash string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := strings.TrimSpace(c.cfg.Region)
	if region == "" {
		region = "auto"
	}

	host := normalizedHost(req.URL)
	// Always use req.Host (NOT req.Header.Set("Host", ...)) to prevent duplicate Host/:authority issues.
	req.Host = host
	req.Header.Del("Host")
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalQuery := awsCanonicalQuery(req.URL.RawQuery)
	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+strings.TrimSpace(c.cfg.SecretKey)), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		strings.TrimSpace(c.cfg.AccessKey), scope, signedHeaders, sig)
	req.Header.Set("Authorization", authHeader)
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
