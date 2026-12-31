package docker

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

var buildSecretID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

func ValidBuildSecretID(id string) bool { return buildSecretID.MatchString(id) }
func buildSecretArgs(mounts []ResolvedConfigMount) ([]string, func(), error) {
	noop := func() {}
	if len(mounts) == 0 {
		return nil, noop, nil
	}
	dir, err := os.MkdirTemp("", "tinypass-build-secrets-")
	if err != nil {
		return nil, noop, err
	}
	clean := func() { _ = os.RemoveAll(dir) }
	args := []string{}
	seen := map[string]bool{}
	for i, m := range mounts {
		if !ValidBuildSecretID(m.TargetPath) || seen[m.TargetPath] {
			clean()
			return nil, noop, fmt.Errorf("invalid or duplicate BuildKit secret ID")
		}
		seen[m.TargetPath] = true
		file := filepath.Join(dir, strconv.Itoa(i))
		if err = os.WriteFile(file, []byte(m.Content), 0600); err != nil {
			clean()
			return nil, noop, err
		}
		args = append(args, "--secret", "id="+m.TargetPath+",src="+file)
	}
	return args, clean, nil
}
