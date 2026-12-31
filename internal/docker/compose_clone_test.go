package docker

import (
	"github.com/tinypass/tinypass/internal/store"
	"go.yaml.in/yaml/v3"
	"strings"
	"testing"
)

func TestCloneComposeYAMLIndependentResources(t *testing.T) {
	raw := `name: production
services:
  db:
    image: postgres:16
    container_name: prod-db
    environment:
      POSTGRES_PASSWORD: prod-secret
      POSTGRES_DB: app
    volumes:
      - data:/var/lib/postgresql/data
    ports:
      - "5432:5432"
    networks:
      - prod_net
volumes:
  data:
    external: true
    name: prod-data
networks:
  prod_net:
    external: true
    name: production-net
`
	clone, err := CloneComposeYAML(raw, "old", "new", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"prod-secret", "prod-data", "production-net", "container_name", "5432:5432", "external: true"} {
		if strings.Contains(clone, bad) {
			t.Fatalf("clone retains %q", bad)
		}
	}
	if !strings.Contains(clone, store.RequiredCloneValue) {
		t.Fatal("credential not marked")
	}
	var parsed map[string]any
	if err = yaml.Unmarshal([]byte(clone), &parsed); err != nil {
		t.Fatal(err)
	}
	vols := parsed["volumes"].(map[string]any)
	name := vols["data"].(map[string]any)["name"].(string)
	if name != cloneComposeResourceName("new", "volume", "data") {
		t.Fatalf("bad clone name %s", name)
	}
	another, err := CloneComposeYAML(raw, "old", "other", false)
	if err != nil || strings.Contains(another, name) {
		t.Fatal("clone IDs use same named volume")
	}
}
func TestCloneComposeYAMLHostBinding(t *testing.T) {
	y := `services:
  db:
    image: postgres
    volumes:
      - type: bind
        source: /srv/prod
        target: /data
`
	if _, err := CloneComposeYAML(y, "old", "new", false); err == nil {
		t.Fatal("accepted unconfirmed bind")
	}
	if out, err := CloneComposeYAML(y, "old", "new", true); err != nil || !strings.Contains(out, "/srv/prod") {
		t.Fatalf("confirmed bind: %v", err)
	}
}
func TestCloneComposeUnsafeSources(t *testing.T) {
	for _, s := range []string{
		"services:\n  app:\n    image: nginx\n    env_file: .env\n",
		"services:\n  app:\n    image: nginx\n    network_mode: host\n",
		"services:\n  app:\n    image: nginx\n    volumes: [data:/data]\nvolumes:\n  data:\n    driver_opts: {type: nfs}\n",
		"include: other.yaml\nservices:\n  app:\n    image: nginx\n",
	} {
		if _, err := CloneComposeYAML(s, "old", "new", false); err == nil {
			t.Fatalf("accepted unsafe definition: %s", s)
		}
	}
}
