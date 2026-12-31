package backup

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

func TestS3BuildURL_VirtualHostPathStyleAndEncoding(t *testing.T) {
	// 1. Cloudflare R2 with duplicated /bucket suffix + Chinese/space key
	r2 := NewS3Client(store.BackupStorage{
		Endpoint: "https://acct.r2.cloudflarestorage.com/my-bucket/",
		Bucket:   "my-bucket",
	})
	u, cURI, err := r2.buildURL("tinypass/svc1/测试 app.tar.gz", "")
	if err != nil {
		t.Fatal(err)
	}
	wantURI := "/my-bucket/tinypass/svc1/%E6%B5%8B%E8%AF%95%20app.tar.gz"
	if cURI != wantURI {
		t.Fatalf("r2 canonicalURI = %q, want %q", cURI, wantURI)
	}
	if u.Host != "acct.r2.cloudflarestorage.com" || !strings.HasSuffix(u.String(), wantURI) {
		t.Fatalf("unexpected r2 URL: %s", u.String())
	}

	// 2. Aliyun OSS automatically switches to virtual-hosted style
	oss := NewS3Client(store.BackupStorage{
		Endpoint: "https://oss-cn-hangzhou.aliyuncs.com",
		Bucket:   "prod-bkp",
	})
	u, cURI, err = oss.buildURL("tinypass/db.sql.gz", "")
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "prod-bkp.oss-cn-hangzhou.aliyuncs.com" || cURI != "/tinypass/db.sql.gz" {
		t.Fatalf("unexpected Aliyun OSS URL=%s canonicalURI=%q", u.String(), cURI)
	}

	// 3. Already virtual-hosted Tencent COS does not duplicate bucket in path
	cos := NewS3Client(store.BackupStorage{
		Endpoint: "https://prod-bkp.cos.ap-guangzhou.myqcloud.com",
		Bucket:   "prod-bkp",
	})
	u, cURI, err = cos.buildURL("platform/snap.tar.gz", "")
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "prod-bkp.cos.ap-guangzhou.myqcloud.com" || cURI != "/platform/snap.tar.gz" {
		t.Fatalf("unexpected Tencent COS URL=%s canonicalURI=%q", u.String(), cURI)
	}

	// 4. Canonical query sorting & encoding
	cq := awsCanonicalQuery("uploadId=abc+1&partNumber=2")
	if cq != "partNumber=2&uploadId=abc%201" {
		t.Fatalf("unexpected canonical query: %q", cq)
	}
}

func TestS3UploadRetryOn500AndWriteProbe(t *testing.T) {
	var mu sync.Mutex
	putAttempts := 0
	var gotBody []byte
	var probePut, probeDel bool

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "max-keys=1"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListBucketResult/>`))
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, ".tinypass-probe-"):
			probePut = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, ".tinypass-probe-"):
			probeDel = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			putAttempts++
			if putAttempts < 3 {
				w.Header().Set("X-Amz-Request-Id", "req-500-test")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("Internal Server Error"))
				return
			}
			b, _ := io.ReadAll(r.Body)
			gotBody = b
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client := NewS3Client(store.BackupStorage{
		Endpoint:  ts.URL,
		Bucket:    "backups",
		Region:    "auto",
		Prefix:    "tinypass",
		AccessKey: "AK",
		SecretKey: "SK",
	})
	client.retryBaseDelay = 10 * time.Millisecond

	if err := client.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if !probePut || !probeDel {
		t.Fatalf("expected TestConnection to run PUT+DELETE write probe, got put=%v del=%v", probePut, probeDel)
	}

	tmp := filepath.Join(t.TempDir(), "vol.tar.gz")
	payload := []byte("gzip-volume-backup-payload")
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.UploadFile(context.Background(), tmp, "tinypass/svc1/vol.tar.gz"); err != nil {
		t.Fatalf("UploadFile should succeed after 500 retries: %v", err)
	}
	if putAttempts != 3 || !bytes.Equal(gotBody, payload) {
		t.Fatalf("expected 3 attempts and intact body, got attempts=%d len=%d", putAttempts, len(gotBody))
	}
}

func TestS3MultipartUpload(t *testing.T) {
	var mu sync.Mutex
	parts := map[string]int{}
	completed := false

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><UploadId>up-123</UploadId></InitiateMultipartUploadResult>`))
		case r.Method == http.MethodPut && q.Get("uploadId") == "up-123":
			body, _ := io.ReadAll(r.Body)
			parts[q.Get("partNumber")] = len(body)
			w.Header().Set("ETag", `"etag-`+q.Get("partNumber")+`"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && q.Get("uploadId") == "up-123":
			var req completeMultipartRequest
			_ = xml.NewDecoder(r.Body).Decode(&req)
			if len(req.Parts) == 2 {
				completed = true
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult/>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	client := NewS3Client(store.BackupStorage{
		Endpoint:  ts.URL,
		Bucket:    "backups",
		Region:    "us-east-1",
		AccessKey: "AK",
		SecretKey: "SK",
	})
	client.multipartThreshold = 5 * 1024 * 1024
	client.multipartPartSize = 5 * 1024 * 1024
	client.retryBaseDelay = 10 * time.Millisecond

	// Create 5.2 MB file -> 2 multipart parts (5 MB + 0.2 MB)
	tmp := filepath.Join(t.TempDir(), "large.tar.gz")
	data := bytes.Repeat([]byte("A"), 5*1024*1024+200*1024)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.UploadFile(context.Background(), tmp, "tinypass/svc1/large.tar.gz"); err != nil {
		t.Fatalf("multipart upload failed: %v", err)
	}
	if !completed || parts["1"] != 5*1024*1024 || parts["2"] != 200*1024 {
		t.Fatalf("unexpected multipart state: completed=%v parts=%#v", completed, parts)
	}
}

func TestPlatformBackupS3AndSafeRestore(t *testing.T) {
	dataDir := t.TempDir()
	secretKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := os.WriteFile(filepath.Join(dataDir, ".secret_key"), []byte(secretKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "stacks", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "stacks", "demo", "docker-compose.yml"), []byte("services:\n  web:\n    image: nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "certs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "certs", "site.crt"), []byte("CERTDATA"), 0o600); err != nil {
		t.Fatal(err)
	}

	cipher, err := crypto.NewCipher(secretKey)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dataDir, cipher)
	if err != nil {
		t.Fatal(err)
	}

	// Mock in-memory S3 server
	var mu sync.Mutex
	s3Objs := map[string][]byte{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			s3Objs[r.URL.Path] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := s3Objs[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(s3Objs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer ts.Close()

	ctx := context.Background()
	s3Cfg := &store.BackupStorage{
		Name:      "MockR2",
		Type:      "s3",
		Endpoint:  ts.URL,
		Region:    "auto",
		Bucket:    "tp-bkp",
		Prefix:    "ctrl",
		AccessKey: "AK",
		SecretKey: "SK",
	}
	if err := st.CreateBackupStorage(ctx, s3Cfg); err != nil {
		t.Fatal(err)
	}

	svc := NewService(st, nil, dataDir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec, err := svc.RunPlatformBackup(ctx, "0.6.0", "", "manual", s3Cfg.ID, "before migration", true, 5)
	if err != nil {
		t.Fatalf("RunPlatformBackup failed: %v", err)
	}
	if rec.Status != "success" || rec.SizeBytes == 0 || rec.RemoteKey == "" {
		t.Fatalf("unexpected platform backup record: %+v", rec)
	}

	// Remove local archive and verify S3 fallback download works
	_ = os.Remove(rec.LocalPath)
	var dlBuf bytes.Buffer
	if _, err := svc.DownloadPlatformBackup(ctx, rec.ID, &dlBuf); err != nil {
		t.Fatalf("DownloadPlatformBackup S3 fallback failed: %v", err)
	}
	if dlBuf.Len() == 0 {
		t.Fatal("downloaded S3 control-plane archive is empty")
	}

	// Restore from S3 record -> verify pre-restore backup + pending_restore files staged
	res, err := svc.RestorePlatformBackup(ctx, "0.6.0", "", rec.ID)
	if err != nil {
		t.Fatalf("RestorePlatformBackup failed: %v", err)
	}
	if !res.RestoredDB || !res.RestoredSecretKey || !res.RequiresRestart || res.RestoredStacks < 1 || res.RestoredCerts < 1 || res.PreBackupID == "" {
		t.Fatalf("unexpected restore result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "tinypass.db.pending_restore")); err != nil {
		t.Fatalf("expected tinypass.db.pending_restore to be staged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, ".secret_key.pending_restore")); err != nil {
		t.Fatalf("expected .secret_key.pending_restore to be staged: %v", err)
	}

	// Close store and reopen -> verify store.Open atomically applies pending_restore DB!
	_ = st.Close()
	reopened, err := store.Open("", dataDir, cipher)
	if err != nil {
		t.Fatalf("reopen after pending_restore failed: %v", err)
	}
	defer reopened.Close()
	if _, err := os.Stat(filepath.Join(dataDir, "tinypass.db.pending_restore")); !os.IsNotExist(err) {
		t.Fatal("expected pending_restore file to be consumed on store.Open")
	}
}
