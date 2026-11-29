package helper

import "testing"

func TestReleaseTags(t *testing.T) {
	for _, ok := range []string{"v0.1.0", "v1.20.3", "v0.2.0-rc.1"} {
		if !tagRe.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"0.1.0", "v0.1", "latest", "v0.1.0/../../x", "v0.1.0 ", "v0.1.0;rm"} {
		if tagRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
