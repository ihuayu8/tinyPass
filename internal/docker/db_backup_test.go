package docker

import (
	"slices"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestMongoRecoveryUsesScopedNamespaces(t *testing.T) {
	svc := &store.Service{DBEngine: "mongo", DBName: "target_db", DBUser: "fixture", DBPassword: "fixture"}
	args, err := buildMongoRestoreArgs("fixture-container", svc, "source-db", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"--nsInclude=source-db.*", "--nsFrom=source-db.*", "--nsTo=target_db.*", "--nsExclude=source-db.system.users", "--nsExclude=source-db.system.roles", "--stopOnError"} {
		if !slices.Contains(args, value) {
			t.Fatalf("missing %q in scoped restore", value)
		}
	}
	if slices.Contains(args, "--drop") {
		t.Fatal("empty-target restore should never drop collections")
	}
	args, err = buildDatabaseRestoreArgs("fixture-container", svc)
	if err != nil || !slices.Contains(args, "--nsInclude=target_db.*") || !slices.Contains(args, "--drop") {
		t.Fatalf("in-place restore is not restricted: %v", err)
	}
	args, err = buildDatabaseDumpArgs("fixture-container", svc)
	if err != nil || !slices.Contains(args, "--db") || !slices.Contains(args, "target_db") {
		t.Fatalf("dump is not restricted: %v", err)
	}
	args, err = mongoCountArgs("fixture-container", svc)
	if err != nil || !strings.Contains(args[len(args)-1], "getSiblingDB(\"target_db\")") {
		t.Fatalf("count not scoped: %v", err)
	}
	for _, bad := range []string{"", "Admin", "local", "config", "foo.*", "foo$", "foo\"", "foo\\bar", "foo.bar", "x y", "--evil.*", "--evil"} {
		if _, err = buildMongoRestoreArgs("fixture-container", svc, bad, false); err == nil {
			t.Fatalf("unsafe source accepted %q", bad)
		}
		wrong := *svc
		wrong.DBName = bad
		if _, err = buildMongoRestoreArgs("fixture-container", &wrong, "source-db", false); err == nil {
			t.Fatalf("unsafe target accepted %q", bad)
		}
		if _, err = mongoCountArgs("fixture-container", &wrong); err == nil {
			t.Fatalf("unsafe count accepted %q", bad)
		}
	}
}
