package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// MinSeedScriptVersion is the first autodeploy.ps1 version whose seed
// (configuration disk) method matches this app: 2.10 added the method, 2.11
// moved Timezone and HostsEntries to the Common class.
const MinSeedScriptVersion = "2.11"

// versionAtLeast compares dot-separated integer versions ("2.9" < "2.10").
// An empty or unparsable version counts as below.
func versionAtLeast(v, min string) bool {
	a, ok1 := parseVersion(v)
	b, ok2 := parseVersion(min)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func parseVersion(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// seedGate is the result of the start-up checks of design decision D14 on the
// autodeploy.ps1 in use. Legacy builds are never affected by it.
type seedGate struct {
	Version    string // version of the script in use ("" if unknown)
	TooOld     bool   // version below MinSeedScriptVersion
	Unverified bool   // KeyClass block could not be parsed
	Mismatch   bool   // a compiled key is missing from the script or has another class
	Detail     string // comma-separated keys behind Mismatch
	Note       string // keys only the script has (informational)
}

// Refused reports whether seed builds must be refused.
func (g seedGate) Refused() bool { return g.TooOld || g.Unverified || g.Mismatch }

// Message is the refusal text in lang, "" when seed builds are allowed.
func (g seedGate) Message(lang string) string {
	switch {
	case g.TooOld:
		return fmt.Sprintf(translate(lang, "seed.banner_old"), versionOrUnknown(lang, g.Version), MinSeedScriptVersion)
	case g.Unverified:
		return translate(lang, "seed.banner_unverified")
	case g.Mismatch:
		return fmt.Sprintf(translate(lang, "seed.banner_mismatch"), g.Detail)
	}
	return ""
}

func versionOrUnknown(lang, v string) string {
	if v == "" {
		return translate(lang, "seed.version_unknown")
	}
	return v
}

// checkSeedScript runs the version gate and the key-list check on the script
// at path. It reads nothing but that file.
func checkSeedScript(path string) seedGate {
	g := seedGate{Version: extractPS1Version(path)}
	if !versionAtLeast(g.Version, MinSeedScriptVersion) {
		g.TooOld = true
		return g
	}
	src, err := os.ReadFile(path)
	if err != nil {
		g.Unverified = true
		return g
	}
	classes, err := config.ParseKeyClass(src)
	if err != nil {
		g.Unverified = true
		return g
	}
	missing, wrong, extra := config.KeyListDiff(classes)
	if len(missing)+len(wrong) > 0 {
		g.Mismatch = true
		var parts []string
		for _, k := range missing {
			parts = append(parts, k+" (missing)")
		}
		for _, k := range wrong {
			parts = append(parts, k+" (other class)")
		}
		g.Detail = strings.Join(parts, ", ")
	}
	g.Note = strings.Join(extra, ", ")
	return g
}

// seedGateCache memoises checkSeedScript per script file, keyed on path, size
// and modification time. Update, Upload and Reset change one of the three, so
// the check re-runs after each of them without any explicit hook.
type seedGateCache struct {
	mu  sync.Mutex
	key string
	val seedGate
}

// scriptInUse returns the autodeploy.ps1 the runner would use: the override in
// DATA_DIR/autodeploy when it exists, else the baked-in script.
func (s *Server) scriptInUse() string {
	override := filepath.Join(s.deps.DataDir, "autodeploy", "autodeploy.ps1")
	if _, err := os.Stat(override); err == nil {
		return override
	}
	return filepath.Join(s.deps.AutodeployDir, "autodeploy.ps1")
}

// seedGate returns the (cached) check of the script in use.
func (s *Server) seedGate() seedGate {
	path := s.scriptInUse()
	key := path + "|missing"
	if info, err := os.Stat(path); err == nil {
		key = fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano())
	}
	c := &s.seedCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == key {
		return c.val
	}
	c.val = checkSeedScript(path)
	c.key = key
	return c.val
}

// logSeedGate runs the check once at start-up and logs a refusal.
func (s *Server) logSeedGate() {
	g := s.seedGate()
	if g.Refused() {
		log.Printf("seed builds disabled: %s", g.Message(defaultLang))
	}
}

// addSeedGate puts the banner data of the script check into the template data
// of every page (layout.html shows the banner).
func (s *Server) addSeedGate(m map[string]any, lang string) {
	g := s.seedGate()
	m["SeedScriptTooOld"] = g.TooOld
	m["SeedScriptVersion"] = versionOrUnknown(lang, g.Version)
	m["SeedScriptMin"] = MinSeedScriptVersion
	m["SeedKeysUnverified"] = !g.TooOld && g.Unverified
	m["SeedKeysMismatch"] = !g.TooOld && g.Mismatch
	m["SeedKeysDetail"] = g.Detail
	m["SeedKeysNote"] = ""
	if !g.TooOld && !g.Unverified {
		m["SeedKeysNote"] = g.Note
	}
}
