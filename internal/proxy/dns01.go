package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/certmagic"
	"github.com/mholt/acmez/v3/acme"
)

// CloudflareDNS01Solver implements acmez.Solver using the Cloudflare v4 REST API
// with zero external DNS provider SDK dependencies, enabling wildcard (*.example.com) TLS.
type CloudflareDNS01Solver struct {
	apiToken   string
	httpClient *http.Client

	mu      sync.Mutex
	records map[string]cfRecordRef // challenge token -> (zoneID, recordID)
}

type cfRecordRef struct {
	zoneID   string
	recordID string
}

func NewCloudflareDNS01Solver(apiToken string) *CloudflareDNS01Solver {
	return &CloudflareDNS01Solver{
		apiToken:   strings.TrimSpace(apiToken),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		records:    make(map[string]cfRecordRef),
	}
}

func (s *CloudflareDNS01Solver) Present(ctx context.Context, ch acme.Challenge) error {
	fqdn := strings.TrimSuffix(ch.DNS01TXTRecordName(), ".")
	val := ch.DNS01KeyAuthorization()

	zoneID, err := s.findZoneID(ctx, fqdn)
	if err != nil {
		return fmt.Errorf("cloudflare find zone for %s: %w", fqdn, err)
	}

	payload, _ := json.Marshal(map[string]any{
		"type":    "TXT",
		"name":    fqdn,
		"content": val,
		"ttl":     120,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records", zoneID),
		bytes.NewReader(payload),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.apiToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var res struct {
		Success bool `json:"success"`
		Result  struct {
			ID string `json:"id"`
		} `json:"result"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&res); err != nil {
		return err
	}
	if !res.Success {
		msg := "unknown error"
		if len(res.Errors) > 0 {
			msg = res.Errors[0].Message
		}
		return fmt.Errorf("cloudflare create TXT record failed: %s", msg)
	}

	s.mu.Lock()
	s.records[ch.Token] = cfRecordRef{zoneID: zoneID, recordID: res.Result.ID}
	s.mu.Unlock()
	return nil
}

func (s *CloudflareDNS01Solver) CleanUp(ctx context.Context, ch acme.Challenge) error {
	s.mu.Lock()
	ref, ok := s.records[ch.Token]
	delete(s.records, ch.Token)
	s.mu.Unlock()
	if !ok || ref.recordID == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records/%s", ref.zoneID, ref.recordID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.apiToken)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func (s *CloudflareDNS01Solver) findZoneID(ctx context.Context, fqdn string) (string, error) {
	parts := strings.Split(strings.TrimSuffix(fqdn, "."), ".")
	for i := 0; i <= len(parts)-2; i++ {
		candidate := strings.Join(parts[i:], ".")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			"https://api.cloudflare.com/client/v4/zones?name="+candidate, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+s.apiToken)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		var out struct {
			Success bool `json:"success"`
			Result  []struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out)
		_ = resp.Body.Close()
		if out.Success && len(out.Result) > 0 {
			return out.Result[0].ID, nil
		}
	}
	return "", fmt.Errorf("no matching cloudflare zone found")
}

// ConfigureACME dynamically updates the ACME contact email and optional Cloudflare DNS-01 solver.
func (e *Engine) ConfigureACME(email, dnsProvider, cfToken string) bool {
	return e.ConfigureACMEWithConfig(ACMEProviderConfig{
		Email:    email,
		Provider: dnsProvider,
		CFToken:  cfToken,
	})
}

// ConfigureACMEWithConfig dynamically updates the ACME email and DNS-01 solver (Cloudflare / Aliyun / Tencent DNSPod).
// Returns true if the effective ACME configuration actually changed.
func (e *Engine) ConfigureACMEWithConfig(cfg ACMEProviderConfig) bool {
	email := strings.TrimSpace(cfg.Email)
	dnsProvider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	cfToken := strings.TrimSpace(cfg.CFToken)
	aliID := strings.TrimSpace(cfg.AliyunAccessKeyID)
	aliSecret := strings.TrimSpace(cfg.AliyunAccessKeySecret)
	txID := strings.TrimSpace(cfg.TencentSecretID)
	txKey := strings.TrimSpace(cfg.TencentSecretKey)
	sig := strings.Join([]string{email, dnsProvider, cfToken, aliID, aliSecret, txID, txKey}, "|")

	e.issuerMu.Lock()
	defer e.issuerMu.Unlock()
	if e.acmeSig != "" && e.acmeSig == sig {
		return false
	}
	e.acmeSig = sig

	if email != "" {
		e.acmeEmail = email
		certmagic.DefaultACME.Email = email
	}

	// Build from the current default template so CA/email set from env are preserved.
	template := certmagic.DefaultACME
	template.Agreed = true
	if template.CertObtainTimeout == 0 {
		template.CertObtainTimeout = 45 * time.Second
	}
	if e.acmeStaging {
		template.CA = certmagic.LetsEncryptStagingCA
	}
	if e.acmeEmail != "" {
		template.Email = e.acmeEmail
	}

	switch dnsProvider {
	case "cloudflare":
		if cfToken != "" {
			template.DNS01Solver = NewCloudflareDNS01Solver(cfToken)
			e.logger.Info("ACME DNS-01 wildcard certificate solver enabled", "provider", "cloudflare")
		} else {
			template.DNS01Solver = nil
			e.logger.Warn("ACME DNS-01 provider cloudflare selected but API token is empty; DNS-01 disabled")
		}
	case "aliyun":
		if aliID != "" && aliSecret != "" {
			template.DNS01Solver = NewAliyunDNS01Solver(aliID, aliSecret)
			e.logger.Info("ACME DNS-01 wildcard certificate solver enabled", "provider", "aliyun")
		} else {
			template.DNS01Solver = nil
			e.logger.Warn("ACME DNS-01 provider aliyun selected but AccessKey is incomplete; DNS-01 disabled")
		}
	case "tencent", "dnspod":
		if txID != "" && txKey != "" {
			template.DNS01Solver = NewTencentDNSPodSolver(txID, txKey)
			e.logger.Info("ACME DNS-01 wildcard certificate solver enabled", "provider", "tencent_dnspod")
		} else {
			template.DNS01Solver = nil
			e.logger.Warn("ACME DNS-01 provider tencent selected but SecretId/SecretKey is incomplete; DNS-01 disabled")
		}
	default:
		template.DNS01Solver = nil
	}

	// certmagic only consults cfg.Issuers; swap in a fresh issuer so the new
	// email/DNS-01 solver actually applies to subsequent ACME orders.
	newIssuer := certmagic.NewACMEIssuer(e.magic, template)
	e.magic.Issuers = []certmagic.Issuer{newIssuer}
	e.issuer = newIssuer
	return true
}
