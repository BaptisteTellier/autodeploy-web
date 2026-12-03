package server

import (
	"io/fs"
	"regexp"
	"testing"
)

// TestNoStaticStyleWithBoundStyle: Alpine's :style with a string value replaces
// the whole style attribute, so a static style="" on the same tag is lost (the
// review panel lost its layout that way). Put the static part in :style.
func TestNoStaticStyleWithBoundStyle(t *testing.T) {
	tag := regexp.MustCompile(`(?s)<[a-zA-Z][^<>]*>`)
	static := regexp.MustCompile(`(^|[\s"])style="`)
	bound := regexp.MustCompile(`[\s]:style="`)
	err := fs.WalkDir(viewsFS, "views", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := viewsFS.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range tag.FindAllString(string(body), -1) {
			if static.MatchString(m) && bound.MatchString(m) {
				t.Errorf("%s: tag has both style and :style: %.120s", p, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
