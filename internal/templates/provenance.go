package templates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
)

func Revision(t Template) string {
	raw, _ := json.Marshal(t)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
func SafeSource(origin string, t Template) string {
	for _, builtin := range BuiltinCatalog() {
		if builtin.ID == t.ID && Revision(builtin) == Revision(t) {
			return "builtin"
		}
	}
	u, err := url.Parse(origin)
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return u.Scheme + "://" + u.Hostname()
	}
	return "custom"
}
func ChangedEnvKeys(t Template, values map[string]string) []string {
	out := []string{}
	for _, f := range t.EnvFields {
		if v, ok := values[f.Key]; ok && v != "" && v != f.Default {
			out = append(out, f.Key)
		}
	}
	sort.Strings(out)
	return out
}
