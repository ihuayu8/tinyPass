package backup

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

// S3Client is a zero-dependency AWS Signature V4 S3-compatible client
// supporting AWS S3, Cloudflare R2, MinIO, and Aliyun OSS.
type S3Client struct {
	cfg        store.BackupStorage
	httpClient *http.Client
}

func NewS3Client(cfg store.BackupStorage) *S3Client {
	return &S3Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 10 * time.Minute},
	}
}

func (c *S3Client) objectURL(key string) (string, string, error) {
	ep := strings.TrimRight(strings.TrimSpace(c.cfg.Endpoint), "/")
	if ep == "" {
		return "", "", fmt.Errorf("s3 endpoint is required")
	}
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return "", "", err
	}
	cleanKey := strings.TrimLeft(key, "/")
	path := "/" + c.cfg.Bucket + "/" + cleanKey
	u.Path = path
	return u.String(), path, nil
}

// UploadFile streams a local file to S3 using path-style AWS Signature V4.
func (c *S3Client) UploadFile(ctx context.Context, localPath, key string) error {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	fullURL, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, fullURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/gzip")
	c.signV4(req, canonicalURI, sha256Hex(data))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("s3 put (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// DownloadFile retrieves an S3 object to dstPath.
func (c *S3Client) DownloadFile(ctx context.Context, key, dstPath string) error {
	fullURL, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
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
		return fmt.Errorf("s3 get (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, resp.Body)
	return err
}

// DownloadToWriter streams an S3 object directly to w (used for proxied downloads when local copy is absent).
func (c *S3Client) DownloadToWriter(ctx context.Context, key string, w io.Writer) error {
	fullURL, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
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
		return fmt.Errorf("s3 get (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// DeleteObject removes a single object from S3 (best-effort when deleting a backup record).
func (c *S3Client) DeleteObject(ctx context.Context, key string) error {
	fullURL, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, fullURL, nil)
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
		return fmt.Errorf("s3 delete (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// TestConnection validates S3 endpoint reachability, credentials, and bucket access.
func (c *S3Client) TestConnection(ctx context.Context) error {
	ep := strings.TrimRight(strings.TrimSpace(c.cfg.Endpoint), "/")
	if ep == "" || strings.TrimSpace(c.cfg.Bucket) == "" {
		return fmt.Errorf("endpoint and bucket are required")
	}
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return err
	}
	canonicalURI := "/" + strings.Trim(c.cfg.Bucket, "/")
	u.Path = canonicalURI
	u.RawQuery = "max-keys=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	c.signV4(req, canonicalURI, sha256Hex(nil))
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("s3 test failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *S3Client) signV4(req *http.Request, canonicalURI, payloadHash string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := c.cfg.Region
	if region == "" {
		region = "auto"
	}

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", req.URL.Host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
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

	kDate := hmacSHA256([]byte("AWS4"+c.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.cfg.AccessKey, scope, signedHeaders, sig)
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
