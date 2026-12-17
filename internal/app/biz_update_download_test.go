// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func updateTestResponse(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(content)), ContentLength: int64(len(content))}
}

func TestUpdateCheckFallsBackToGitHubAPI(t *testing.T) {
	var urls []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		urls = append(urls, req.URL.String())
		if req.URL.String() == allyReleasesAtom {
			return nil, context.DeadlineExceeded
		}
		return updateTestResponse(200, `{"tag_name":"v2.6.0"}`), nil
	})}
	tag, err := latestUpdateTag(t.Context(), client)
	if err != nil || tag != "v2.6.0" || !slices.Equal(urls, []string{allyReleasesAtom, allyReleaseAPI + "latest"}) {
		t.Fatalf("tag = %q, err = %v, requests = %v", tag, err, urls)
	}
}

func TestUpdateCheckFallsBackToStableRelease(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == allyReleasesAtom {
			return updateTestResponse(200, `<feed><entry><id>tag:github.com,2008:Repository/1/v2.7.0-rc.1</id></entry></feed>`), nil
		}
		return updateTestResponse(200, `{"tag_name":"v2.6.0"}`), nil
	})}
	if tag, err := latestUpdateTag(t.Context(), client); err != nil || tag != "v2.6.0" {
		t.Fatalf("prerelease hid stable update: tag = %q, err = %v", tag, err)
	}
}

func TestUpdateDownloadRoutesAndIntegrity(t *testing.T) {
	const tag = "v2.6.0"
	const name = "Ally-v2.6.0-windows-x64.zip"
	const origin = allyReleaseDownloads + "/" + tag + "/" + name
	const mirror = "https://gh-proxy.com/" + origin
	const metadata = "https://api.github.com/repos/Bronya0/ally-agent/releases/tags/" + tag
	const good = "archive"
	const bad = "changed"
	release := fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"digest":"sha256:%x"}]}`, tag, name, sha256.Sum256([]byte(good)))
	for _, tc := range []struct {
		name, metadataBody, mirrorBody, directBody string
		routes                                     []string
		cancel                                     bool
	}{
		{"verified mirror", release, good, "", []string{metadata, mirror}, false},
		{"bad mirror", release, bad, good, []string{metadata, mirror, origin}, false},
		{"bad on both routes", release, bad, bad, []string{metadata, mirror, origin}, false},
		{"API rate limited", "", "", good, []string{metadata, origin}, false},
		{"wrong asset", strings.ReplaceAll(release, name, "other.zip"), "", good, []string{metadata, origin}, false},
		{"wrong tag", strings.ReplaceAll(release, `"v2.6.0"`, `"v2.5.0"`), "", good, []string{metadata, origin}, false},
		{"cancel during mirror", release, "", "", []string{metadata, mirror}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var urls []string
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				urls = append(urls, req.URL.String())
				switch req.URL.String() {
				case metadata:
					if tc.metadataBody == "" {
						return updateTestResponse(403, ""), nil
					}
					return updateTestResponse(200, tc.metadataBody), nil
				case mirror:
					if tc.cancel {
						cancel()
						return nil, ctx.Err()
					}
					return updateTestResponse(200, tc.mirrorBody), nil
				case origin:
					return updateTestResponse(200, tc.directBody), nil
				default:
					t.Fatalf("unexpected URL %s", req.URL)
					return nil, nil
				}
			})}
			dir := t.TempDir()
			path := filepath.Join(dir, "download.zip")
			asset := UpdateAssetInfo{Tag: tag, Name: name, URL: origin}
			err := new(App).downloadAsset(ctx, client, asset, path)
			if !slices.Equal(urls, tc.routes) {
				t.Fatalf("requests = %v, want %v", urls, tc.routes)
			}
			if tc.cancel || tc.directBody == bad {
				files, readErr := os.ReadDir(dir)
				if err == nil || readErr != nil || len(files) != 0 {
					t.Fatalf("download err = %v, files = %v, read err = %v", err, files, readErr)
				}
				return
			}
			data, readErr := os.ReadFile(path)
			if err != nil || readErr != nil || string(data) != good {
				t.Fatalf("download err = %v, data = %q, read err = %v", err, data, readErr)
			}
		})
	}
}
