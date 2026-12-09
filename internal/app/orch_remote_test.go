// SPDX-License-Identifier: GPL-3.0-only
package app

import "testing"

func TestValidateRemotePath(t *testing.T) {
	for _, tc := range []struct {
		p, want string
		root    bool
	}{{"/srv/app/main.go", "/srv/app/main.go", false}, {"/etc/nginx/nginx.conf", "/etc/nginx/nginx.conf", false}, {"/srv/app/../other/file", "/srv/other/file", false}, {"/", "/", true}} {
		got, err := validateRemotePath(tc.p, tc.root)
		if err != nil || got != tc.want {
			t.Fatalf("%s: %s, %v", tc.p, got, err)
		}
	}
	for _, p := range []string{"", ".", "relative/file", "../other/file", "/", "/tmp/bad\x00"} {
		if got, err := validateRemotePath(p, false); err == nil {
			t.Fatalf("accepted %q as %q", p, got)
		}
	}
}
