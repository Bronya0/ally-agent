package app

import (
	"context"
	"strings"
	"testing"
)

func TestParseRemoteServerTargets(t *testing.T) {
	for _, tc := range []struct{ input, host, port string }{
		{"dev", "dev", ""},
		{"deploy@example.com", "deploy@example.com", ""},
		{"deploy@example.com:2222", "deploy@example.com", "2222"},
		{"ssh://deploy@example.com:2222", "deploy@example.com", "2222"},
		{"ssh://deploy@[2001:db8::1]:2222", "deploy@2001:db8::1", "2222"},
	} {
		rt, err := parseRemoteTarget(tc.input)
		if err != nil || rt.Host != tc.host || rt.Port != tc.port {
			t.Fatalf("target %q: %+v %v", tc.input, rt, err)
		}
	}
	for _, input := range []string{"dev:/srv/app", "dev:/", "ssh://host/srv/app", "", "dev/relative", "ssh://", "ssh://host:0", "host:65536", "host:", "ssh://host:abc", "http://host", "ssh://user:secret@host", "ssh://host?query", "ssh://host#fragment"} {
		if rt, err := parseRemoteTarget(input); err == nil {
			t.Fatalf("invalid target %q accepted: %+v", input, rt)
		}
	}
}

func TestRemoteMutationIdentityIncludesServerAndAbsolutePath(t *testing.T) {
	want := remoteMutationKey("dev", "/srv/app/main.go")
	for _, input := range []struct{ target, path string }{
		{"DEV", "/srv/app/main.go"},
		{"ssh://dev:22", "/srv/app/./main.go"},
	} {
		if got := remoteMutationKey(input.target, input.path); got != want {
			t.Fatalf("same file has different identities: %q vs %q", got, want)
		}
	}
	for _, input := range []struct{ target, path string }{
		{"other", "/srv/app/main.go"}, {"dev:2222", "/srv/app/main.go"}, {"dev", "/etc/main.go"},
	} {
		if got := remoteMutationKey(input.target, input.path); got == want {
			t.Fatalf("distinct file shared identity %q", got)
		}
	}
}

func TestRemoteServerOnlyFileValidationPrecedesConnection(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	_, err := a.remoteCreateFile(context.Background(), RemoteCreateFileRequest{Alias: "example.invalid", Path: "relative.txt", Content: "data"})
	if err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative path reached transport: %v", err)
	}
}
