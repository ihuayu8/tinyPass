package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/store"
)

func TestCronExprParsingAndNextRun(t *testing.T) {
	base := time.Date(2026, 6, 15, 10, 12, 30, 0, time.UTC)

	next, err := NextCronRun("*/15 * * * *", base)
	if err != nil {
		t.Fatalf("NextCronRun failed: %v", err)
	}
	if next.Hour() != 10 || next.Minute() != 15 {
		t.Fatalf("expected 10:15, got %v", next)
	}

	nextDaily, err := NextCronRun("@daily", base)
	if err != nil {
		t.Fatalf("@daily failed: %v", err)
	}
	if nextDaily.Day() != 16 || nextDaily.Hour() != 0 || nextDaily.Minute() != 0 {
		t.Fatalf("expected next day 00:00, got %v", nextDaily)
	}

	nextEvery, err := NextCronRun("@every 10m", base)
	if err != nil || nextEvery.Sub(base) != 10*time.Minute {
		t.Fatalf("expected +10m, got %v err=%v", nextEvery, err)
	}

	for _, bad := range []string{"", "* * *", "60 * * * *", "@every 5s", "@bogus"} {
		if err := ValidateCronExpr(bad); err == nil {
			t.Fatalf("expected error for invalid cron %q", bad)
		}
	}
}

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "my-webhook-secret"
	body := []byte(`{"ref":"refs/heads/main"}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	reqOK := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqOK.Header.Set("X-Hub-Signature-256", sig)
	if !verifyWebhookSignature(secret, body, reqOK) {
		t.Fatal("expected valid GitHub HMAC signature to pass")
	}

	reqBad := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqBad.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	if verifyWebhookSignature(secret, body, reqBad) {
		t.Fatal("expected bad HMAC signature to fail")
	}

	reqGL := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	reqGL.Header.Set("X-Gitlab-Token", secret)
	if !verifyWebhookSignature(secret, body, reqGL) {
		t.Fatal("expected valid GitLab token to pass")
	}
}

func makeSelfSignedPEM(t *testing.T, host string) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(60 * 24 * time.Hour),
		DNSNames:     []string{host},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func TestP0P1APIs_EndToEnd(t *testing.T) {
	srv, st, _, localID, token := setupNodeVisibilityServer(t, true)
	srv.SetNotifyService(notify.NewService(st, srv.logger))
	router := srv.Router()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Notification channel CRUD + Test Send + masking
	webhookHits := 0
	mockHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer mockHook.Close()

	rec := doReq(http.MethodPost, "/api/v1/notifications/channels", map[string]any{
		"name":   "Ops WeCom",
		"type":   "wecom",
		"config": map[string]string{"webhook_url": mockHook.URL},
		"events": []string{"deploy_failed", "backup_failed", "cron_failed"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create notification channel failed: %d %s", rec.Code, rec.Body.String())
	}
	var createdCh store.NotificationChannel
	_ = json.Unmarshal(rec.Body.Bytes(), &createdCh)

	testRec := doReq(http.MethodPost, "/api/v1/notifications/channels/test", map[string]any{"id": createdCh.ID})
	if testRec.Code != http.StatusOK || !strings.Contains(testRec.Body.String(), `"ok":true`) || webhookHits != 1 {
		t.Fatalf("test notification failed: code=%d body=%s hits=%d", testRec.Code, testRec.Body.String(), webhookHits)
	}

	// 2. Granular Alert Rule create + full PATCH edit
	ruleRec := doReq(http.MethodPost, "/api/v1/alerts/rules", map[string]any{
		"name":         "High CPU",
		"scope":        "node",
		"target_id":    localID,
		"metric_type":  "cpu_pct",
		"operator":     "gte",
		"threshold":    80,
		"cooldown_sec": 120,
		"channel_id":   createdCh.ID,
	})
	if ruleRec.Code != http.StatusCreated {
		t.Fatalf("create alert rule failed: %d %s", ruleRec.Code, ruleRec.Body.String())
	}
	var createdRule store.AlertRule
	_ = json.Unmarshal(ruleRec.Body.Bytes(), &createdRule)

	editRuleRec := doReq(http.MethodPatch, "/api/v1/alerts/rules/"+createdRule.ID, map[string]any{
		"name":      "Critical CPU",
		"threshold": 92.5,
		"operator":  "gt",
	})
	if editRuleRec.Code != http.StatusOK || !strings.Contains(editRuleRec.Body.String(), "Critical CPU") {
		t.Fatalf("update alert rule failed: %d %s", editRuleRec.Code, editRuleRec.Body.String())
	}

	// 3. Multi-environment CRUD + cloning environment & services + delete guard
	ctx := context.Background()
	proj := &store.Project{Name: "p0p1-proj", Slug: "p0p1-proj"}
	prodEnv, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	prodSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: prodEnv.ID,
		NodeID:        localID,
		Name:          "web-app",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		EnvVars:       "APP_PORT=80",
	}
	if err := st.CreateService(ctx, prodSvc); err != nil {
		t.Fatal(err)
	}

	// Update shared .env on prod
	envUpd := doReq(http.MethodPatch, "/api/v1/projects/"+proj.ID+"/environments/"+prodEnv.ID, map[string]any{
		"shared_env": "GLOBAL_KEY=prod_val",
	})
	if envUpd.Code != http.StatusOK {
		t.Fatalf("update env shared_env failed: %d %s", envUpd.Code, envUpd.Body.String())
	}

	// Clone prod -> staging including services
	cloneRec := doReq(http.MethodPost, "/api/v1/projects/"+proj.ID+"/environments", map[string]any{
		"name":              "staging",
		"clone_from_env_id": prodEnv.ID,
		"clone_services":    true,
	})
	if cloneRec.Code != http.StatusCreated {
		t.Fatalf("clone env failed: %d %s", cloneRec.Code, cloneRec.Body.String())
	}
	var cloneOut struct {
		Environment    store.Environment `json:"environment"`
		ClonedServices int               `json:"cloned_services"`
	}
	_ = json.Unmarshal(cloneRec.Body.Bytes(), &cloneOut)
	if cloneOut.ClonedServices != 1 || cloneOut.Environment.SharedEnv != "GLOBAL_KEY="+store.RequiredCloneValue {
		t.Fatalf("unexpected clone output: %+v", cloneOut)
	}

	// Deleting environment with active services should be rejected (409)
	delBusy := doReq(http.MethodDelete, "/api/v1/projects/"+proj.ID+"/environments/"+cloneOut.Environment.ID, nil)
	if delBusy.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting non-empty env, got %d %s", delBusy.Code, delBusy.Body.String())
	}

	// 4. Cron Job create & validation
	badCron := doReq(http.MethodPost, "/api/v1/cron-jobs", map[string]any{
		"project_id": proj.ID,
		"service_id": prodSvc.ID,
		"name":       "bad",
		"mode":       "exec",
		"cron_expr":  "invalid cron",
		"command":    "echo hi",
	})
	if badCron.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid cron expr, got %d", badCron.Code)
	}
	goodCron := doReq(http.MethodPost, "/api/v1/cron-jobs", map[string]any{
		"project_id": proj.ID,
		"service_id": prodSvc.ID,
		"name":       "daily-cleanup",
		"mode":       "exec",
		"cron_expr":  "0 2 * * *",
		"command":    "echo ok",
	})
	if goodCron.Code != http.StatusCreated {
		t.Fatalf("create cron job failed: %d %s", goodCron.Code, goodCron.Body.String())
	}

	// 5. Domain PATCH with custom SSL cert + Basic Auth + IP ACL + Rate Limit + Redirect
	dom := &store.Domain{
		ServiceID:    prodSvc.ID,
		NodeID:       localID,
		Host:         "secure.local.test",
		PathPrefix:   "/",
		TargetPort:   80,
		HTTPSEnabled: true,
	}
	if err := st.CreateDomain(ctx, dom); err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM := makeSelfSignedPEM(t, "secure.local.test")
	domPatch := doReq(http.MethodPatch, "/api/v1/domains/"+dom.ID, map[string]any{
		"custom_cert_pem": certPEM,
		"custom_key_pem":  keyPEM,
		"basic_auth_user": "admin",
		"basic_auth_pass": "s3cr3t",
		"ip_allowlist":    "10.0.0.0/8",
		"rate_limit_rps":  20,
		"redirect_url":    "https://target.local.test",
		"redirect_code":   302,
	})
	if domPatch.Code != http.StatusOK {
		t.Fatalf("patch domain failed: %d %s", domPatch.Code, domPatch.Body.String())
	}
	var updatedDom store.Domain
	_ = json.Unmarshal(domPatch.Body.Bytes(), &updatedDom)
	if !updatedDom.HasCustomCert || !updatedDom.HasBasicAuth || updatedDom.TLSStatus != "active" || updatedDom.RateLimitRPS != 20 {
		t.Fatalf("unexpected updated domain: %+v", updatedDom)
	}
	// Verify secrets never leak in JSON
	if strings.Contains(domPatch.Body.String(), "s3cr3t") || strings.Contains(domPatch.Body.String(), "EC PRIVATE KEY") {
		t.Fatalf("domain PATCH leaked secret in JSON response: %s", domPatch.Body.String())
	}

	// 6. Deployment Cancel API
	dep := &store.Deployment{
		ID:          store.NewID(),
		ServiceID:   prodSvc.ID,
		ServiceName: prodSvc.Name,
		NodeID:      localID,
		Status:      "queued",
		TriggerType: "manual",
		StartedAt:   time.Now().Unix(),
	}
	if err := st.CreateDeployment(ctx, dep); err != nil {
		t.Fatal(err)
	}
	cancelRec := doReq(http.MethodPost, "/api/v1/deployments/"+dep.ID+"/cancel", nil)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel deployment failed: %d %s", cancelRec.Code, cancelRec.Body.String())
	}
	afterDep, _ := st.GetDeploymentByID(ctx, dep.ID)
	if afterDep.Status != "cancelled" {
		t.Fatalf("expected deployment status cancelled, got %q", afterDep.Status)
	}

	// 7. Control-Plane Data Backup Policy + Manual Run + List + Delete API
	polRec := doReq(http.MethodPut, "/api/v1/system/backups/policy", map[string]any{
		"enabled":         true,
		"interval_hours":  12,
		"retention_count": 5,
		"include_certs":   true,
	})
	if polRec.Code != http.StatusOK {
		t.Fatalf("update platform backup policy failed: %d %s", polRec.Code, polRec.Body.String())
	}
	runCpRec := doReq(http.MethodPost, "/api/v1/system/backups/run", map[string]any{
		"note": "api test snapshot",
	})
	if runCpRec.Code != http.StatusCreated {
		t.Fatalf("run platform backup failed: %d %s", runCpRec.Code, runCpRec.Body.String())
	}
	var cpSnap store.PlatformBackupRecord
	_ = json.Unmarshal(runCpRec.Body.Bytes(), &cpSnap)
	if cpSnap.Status != "success" || cpSnap.SizeBytes == 0 {
		t.Fatalf("unexpected platform backup record: %+v", cpSnap)
	}
	listCpRec := doReq(http.MethodGet, "/api/v1/system/backups", nil)
	if listCpRec.Code != http.StatusOK || !strings.Contains(listCpRec.Body.String(), cpSnap.Filename) {
		t.Fatalf("list platform backups failed: %d %s", listCpRec.Code, listCpRec.Body.String())
	}
	delCpRec := doReq(http.MethodDelete, "/api/v1/system/backups/"+cpSnap.ID, nil)
	if delCpRec.Code != http.StatusOK {
		t.Fatalf("delete platform backup failed: %d %s", delCpRec.Code, delCpRec.Body.String())
	}
}
