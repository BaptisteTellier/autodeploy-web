package config

import (
	"errors"
	"regexp"
	"sort"
)

func sortStrings(s []string) { sort.Strings(s) }

var (
	keyClassStartRe = regexp.MustCompile(`\$script:KeyClass\s*=\s*\[ordered\]@\{`)
	keyClassLineRe  = regexp.MustCompile(`(?m)^[ \t]*([A-Za-z][A-Za-z0-9_]*)[ \t]*=[ \t]*'([A-Za-z]+)'`)
)

// ParseKeyClass reads the $script:KeyClass block of autodeploy.ps1 and returns
// key -> class. It errors when the block is missing or holds no entry.
func ParseKeyClass(src []byte) (map[string]string, error) {
	loc := keyClassStartRe.FindIndex(src)
	if loc == nil {
		return nil, errors.New("KeyClass block not found")
	}
	body := src[loc[1]:]
	// The block ends at the first closing brace at the start of a line.
	for i := 0; i < len(body); i++ {
		if body[i] == '}' && (i == 0 || body[i-1] == '\n') {
			body = body[:i]
			break
		}
	}
	out := map[string]string{}
	for _, m := range keyClassLineRe.FindAllSubmatch(body, -1) {
		out[string(m[1])] = string(m[2])
	}
	if len(out) == 0 {
		return nil, errors.New("KeyClass block is empty")
	}
	return out, nil
}
