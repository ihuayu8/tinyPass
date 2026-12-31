package proxy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mholt/acmez/v3/acme"
)

// ACMEProviderConfig holds ACME contact email and DNS-01 credentials across supported providers.
type ACMEProviderConfig struct {
	Email                 string
	Provider              string // none | cloudflare | aliyun | tencent
	CFToken               string
	AliyunAccessKeyID     string
	AliyunAccessKeySecret string
	TencentSecretID       string
	TencentSecretKey      string
}

// ---- Aliyun DNS (Alidns 2015-01-09 RPC API) ----

// AliyunDNS01Solver implements acmez.Solver using Aliyun DNS RPC API with zero SDK dependencies.
type AliyunDNS01Solver struct {
	accessKeyID     string
	accessKeySecret string
	endpoint        string
	httpClient      *http.Client

	mu      sync.Mutex
	records map[string]string // challenge token -> RecordId
}

func NewAliyunDNS01Solver(accessKeyID, accessKeySecret string) *AliyunDNS01Solver {
	return &AliyunDNS01Solver{
		accessKeyID:     strings.TrimSpace(accessKeyID),
		accessKeySecret: strings.TrimSpace(accessKeySecret),
		endpoint:        "https://alidns.aliyuncs.com/",
		httpClient:      &http.Client{Timeout: 15 * time.Second},
		records:         make(map[string]string),
	}
}

func aliyunPercentEncode(s string) string {
	esc := url.QueryEscape(s)
	esc = strings.ReplaceAll(esc, "+", "%20")
	esc = strings.ReplaceAll(esc, "*", "%2A")
	esc = strings.ReplaceAll(esc, "%7E", "~")
	return esc
}

// SignAliyunRPC computes the Aliyun POP API v1 HMAC-SHA1 signature for GET query parameters.
func SignAliyunRPC(method string, params map[string]string, accessKeySecret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "Signature" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, aliyunPercentEncode(k)+"="+aliyunPercentEncode(params[k]))
	}
	canonicalQuery := strings.Join(parts, "&")
	stringToSign := strings.ToUpper(method) + "&" + aliyunPercentEncode("/") + "&" + aliyunPercentEncode(canonicalQuery)
	mac := hmac.New(sha1.New, []byte(accessKeySecret+"&"))
	mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (s *AliyunDNS01Solver) callRPC(ctx context.Context, action string, extra map[string]string, out any) error {
	var nonceBytes [12]byte
	_, _ = rand.Read(nonceBytes[:])
	params := map[string]string{
		"Format":           "JSON",
		"Version":          "2015-01-09",
		"AccessKeyId":      s.accessKeyID,
		"SignatureMethod":  "HMAC-SHA1",
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"SignatureVersion": "1.0",
		"SignatureNonce":   hex.EncodeToString(nonceBytes[:]),
		"Action":           action,
	}
	for k, v := range extra {
		params[k] = v
	}
	params["Signature"] = SignAliyunRPC(http.MethodGet, params, s.accessKeySecret)

	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	qs := make([]string, 0, len(keys))
	for _, k := range keys {
		qs = append(qs, aliyunPercentEncode(k)+"="+aliyunPercentEncode(params[k]))
	}
	reqURL := s.endpoint + "?" + strings.Join(qs, "&")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("aliyun dns %s HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return err
		}
	}
	return nil
}

func (s *AliyunDNS01Solver) findDomainAndRR(ctx context.Context, fqdn string) (domainName, rr string, err error) {
	clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(fqdn)), ".")
	parts := strings.Split(clean, ".")
	for i := 1; i <= len(parts)-2; i++ {
		cand := strings.Join(parts[i:], ".")
		var resp struct {
			Domains struct {
				Domain []struct {
					DomainName string `json:"DomainName"`
				} `json:"Domain"`
			} `json:"Domains"`
		}
		if err := s.callRPC(ctx, "DescribeDomains", map[string]string{"KeyWord": cand, "PageSize": "50"}, &resp); err != nil {
			continue
		}
		for _, d := range resp.Domains.Domain {
			if strings.EqualFold(d.DomainName, cand) {
				rrPart := strings.TrimSuffix(clean, "."+cand)
				if rrPart == "" || rrPart == clean {
					rrPart = "@"
				}
				return d.DomainName, rrPart, nil
			}
		}
	}
	return "", "", fmt.Errorf("aliyun dns: no matching managed domain found for %s", fqdn)
}

func (s *AliyunDNS01Solver) Present(ctx context.Context, ch acme.Challenge) error {
	fqdn := strings.TrimSuffix(ch.DNS01TXTRecordName(), ".")
	val := ch.DNS01KeyAuthorization()

	domainName, rr, err := s.findDomainAndRR(ctx, fqdn)
	if err != nil {
		return err
	}
	var resp struct {
		RecordID string `json:"RecordId"`
		Message  string `json:"Message"`
	}
	err = s.callRPC(ctx, "AddDomainRecord", map[string]string{
		"DomainName": domainName,
		"RR":         rr,
		"Type":       "TXT",
		"Value":      val,
		"TTL":        "600",
	}, &resp)
	if err != nil {
		return err
	}
	if resp.RecordID == "" {
		return fmt.Errorf("aliyun dns AddDomainRecord returned empty RecordId (%s)", resp.Message)
	}
	s.mu.Lock()
	s.records[ch.Token] = resp.RecordID
	s.mu.Unlock()
	return nil
}

func (s *AliyunDNS01Solver) CleanUp(ctx context.Context, ch acme.Challenge) error {
	s.mu.Lock()
	recordID, ok := s.records[ch.Token]
	delete(s.records, ch.Token)
	s.mu.Unlock()
	if !ok || recordID == "" {
		return nil
	}
	return s.callRPC(ctx, "DeleteDomainRecord", map[string]string{"RecordId": recordID}, nil)
}

// ---- Tencent Cloud DNSPod (API v3 TC3-HMAC-SHA256) ----

// TencentDNSPodSolver implements acmez.Solver using Tencent Cloud DNSPod API v3 with zero SDK dependencies.
type TencentDNSPodSolver struct {
	secretID   string
	secretKey  string
	endpoint   string
	httpClient *http.Client

	mu      sync.Mutex
	records map[string]tencentRecordRef
}

type tencentRecordRef struct {
	domain   string
	recordID uint64
}

func NewTencentDNSPodSolver(secretID, secretKey string) *TencentDNSPodSolver {
	return &TencentDNSPodSolver{
		secretID:   strings.TrimSpace(secretID),
		secretKey:  strings.TrimSpace(secretKey),
		endpoint:   "https://dnspod.tencentcloudapi.com/",
		httpClient: &http.Client{Timeout: 15 * time.Second},
		records:    make(map[string]tencentRecordRef),
	}
}

func hmacSHA256Bytes(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

// SignTencentTC3 computes the Tencent Cloud API v3 Authorization header value.
func SignTencentTC3(secretID, secretKey, service, host string, payload []byte, ts int64) string {
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	payloadHash := sha256.Sum256(payload)
	canonicalHeaders := fmt.Sprintf("content-type:application/json; charset=utf-8\nhost:%s\n", host)
	signedHeaders := "content-type;host"
	canonicalRequest := strings.Join([]string{
		"POST",
		"/",
		"",
		canonicalHeaders,
		signedHeaders,
		hex.EncodeToString(payloadHash[:]),
	}, "\n")

	crHash := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/tc3_request", date, service)
	stringToSign := strings.Join([]string{
		"TC3-HMAC-SHA256",
		strconv.FormatInt(ts, 10),
		credentialScope,
		hex.EncodeToString(crHash[:]),
	}, "\n")

	secretDate := hmacSHA256Bytes([]byte("TC3"+secretKey), date)
	secretService := hmacSHA256Bytes(secretDate, service)
	secretSigning := hmacSHA256Bytes(secretService, "tc3_request")
	sig := hex.EncodeToString(hmacSHA256Bytes(secretSigning, stringToSign))

	return fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		secretID, credentialScope, signedHeaders, sig)
}

func (s *TencentDNSPodSolver) callAPI(ctx context.Context, action string, bodyObj any, out any) error {
	payload, err := json.Marshal(bodyObj)
	if err != nil {
		return err
	}
	ts := time.Now().Unix()
	host := "dnspod.tencentcloudapi.com"
	if parsed, perr := url.Parse(s.endpoint); perr == nil && parsed.Host != "" {
		host = parsed.Host
	}
	authHeader := SignTencentTC3(s.secretID, s.secretKey, "dnspod", host, payload, ts)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Host", host)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", "2021-03-23")
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("Authorization", authHeader)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("tencent dnspod %s HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var envelope struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if envelope.Response.Error != nil {
		return fmt.Errorf("tencent dnspod %s error (%s): %s", action, envelope.Response.Error.Code, envelope.Response.Error.Message)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return err
		}
	}
	return nil
}

func (s *TencentDNSPodSolver) findDomainAndSub(ctx context.Context, fqdn string) (domainName, subDomain string, err error) {
	clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(fqdn)), ".")
	parts := strings.Split(clean, ".")
	for i := 1; i <= len(parts)-2; i++ {
		cand := strings.Join(parts[i:], ".")
		var resp struct {
			Response struct {
				DomainList []struct {
					Name string `json:"Name"`
				} `json:"DomainList"`
			} `json:"Response"`
		}
		if err := s.callAPI(ctx, "DescribeDomainList", map[string]any{"Keyword": cand, "Limit": 50}, &resp); err != nil {
			continue
		}
		for _, d := range resp.Response.DomainList {
			if strings.EqualFold(d.Name, cand) {
				sub := strings.TrimSuffix(clean, "."+cand)
				if sub == "" || sub == clean {
					sub = "@"
				}
				return d.Name, sub, nil
			}
		}
	}
	return "", "", fmt.Errorf("tencent dnspod: no matching managed domain found for %s", fqdn)
}

func (s *TencentDNSPodSolver) Present(ctx context.Context, ch acme.Challenge) error {
	fqdn := strings.TrimSuffix(ch.DNS01TXTRecordName(), ".")
	val := ch.DNS01KeyAuthorization()

	domainName, subDomain, err := s.findDomainAndSub(ctx, fqdn)
	if err != nil {
		return err
	}
	var resp struct {
		Response struct {
			RecordId uint64 `json:"RecordId"`
		} `json:"Response"`
	}
	err = s.callAPI(ctx, "CreateRecord", map[string]any{
		"Domain":     domainName,
		"SubDomain":  subDomain,
		"RecordType": "TXT",
		"RecordLine": "默认",
		"Value":      val,
		"TTL":        600,
	}, &resp)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.records[ch.Token] = tencentRecordRef{domain: domainName, recordID: resp.Response.RecordId}
	s.mu.Unlock()
	return nil
}

func (s *TencentDNSPodSolver) CleanUp(ctx context.Context, ch acme.Challenge) error {
	s.mu.Lock()
	ref, ok := s.records[ch.Token]
	delete(s.records, ch.Token)
	s.mu.Unlock()
	if !ok || ref.recordID == 0 {
		return nil
	}
	return s.callAPI(ctx, "DeleteRecord", map[string]any{
		"Domain":   ref.domain,
		"RecordId": ref.recordID,
	}, nil)
}
