package docker

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBuildSecretArgumentsKeepValuesOutOfCommand(t *testing.T) {
	args, cleanup, err := buildSecretArgs([]ResolvedConfigMount{{Kind: "build_secret", TargetPath: "npm_token", Content: "private-test-value"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(args) != 2 || args[0] != "--secret" || strings.Contains(args[1], "private-test-value") {
		t.Fatal("secret leaked into argument")
	}
	_, path, ok := strings.Cut(args[1], ",src=")
	if !ok {
		t.Fatal("missing src")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "private-test-value" {
		t.Fatal("secret mount file invalid")
	}
	cleanup()
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("secret mount file not removed")
	}
	if _, _, err = buildSecretArgs([]ResolvedConfigMount{{TargetPath: "bad,id"}}); err == nil {
		t.Fatal("invalid id accepted")
	}
}
func TestComposeRollbackStorageGuard(t *testing.T) {
	var a, b composeResolved
	if err := json.Unmarshal([]byte(`{"services":{"db":{"volumes":[{"type":"volume","source":"prod","target":"/data"}]}}}`), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"services":{"db":{"volumes":[{"type":"volume","source":"test","target":"/data"}]}}}`), &b); err != nil {
		t.Fatal(err)
	}
	if verifyComposeRollbackStorage(a, b) == nil {
		t.Fatal("rollback remaps stateful data")
	}
	if verifyComposeRollbackStorage(a, a) != nil {
		t.Fatal("identical mapping rejected")
	}
}
