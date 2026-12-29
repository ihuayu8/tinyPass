package auth

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestTOTPGenerateAndVerify(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("generate secret: %v", err)
	}
	uri := BuildOTPAuthURI("tinyPass", "admin@example.com", secret)
	if !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("unexpected otpauth uri: %s", uri)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("decode base32: %v", err)
	}
	validCode := hotp(key, uint64(time.Now().Unix()/30))
	if !VerifyTOTP(secret, validCode) {
		t.Fatalf("expected valid TOTP code %s to pass", validCode)
	}
	if VerifyTOTP(secret, "000000") && validCode != "000000" {
		t.Fatalf("expected invalid TOTP code to fail")
	}
}
