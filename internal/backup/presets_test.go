package backup

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestApplyDatabasePresetsAndS3Signing(t *testing.T) {
	for _, engine := range []string{"postgres", "mysql", "mariadb", "redis", "mongo"} {
		svc := &store.Service{Name: "db-" + engine, DBEngine: engine}
		if err := ApplyDatabasePreset(svc, 0); err != nil {
			t.Fatalf("preset %s failed: %v", engine, err)
		}
		if svc.Type != "database" || svc.Image == "" || svc.DBPassword == "" || len(svc.Volumes) != 1 {
			t.Fatalf("preset %s incomplete: %+v", engine, svc)
		}
	}

	s3 := NewS3Client(store.BackupStorage{
		Endpoint:  "https://s3.example.com",
		Region:    "auto",
		Bucket:    "backups",
		AccessKey: "AKIAEXAMPLE",
		SecretKey: "SECRETEXAMPLE",
	})
	req, _ := http.NewRequest(http.MethodPut, "https://s3.example.com/backups/test.sql.gz", nil)
	s3.signV4(req, "/backups/test.sql.gz", sha256Hex(nil))
	authHdr := req.Header.Get("Authorization")
	if !strings.HasPrefix(authHdr, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/") || !strings.Contains(authHdr, "Signature=") {
		t.Fatalf("unexpected SigV4 authorization header: %s", authHdr)
	}
}
