// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestFetchModelListDeduplicatesProviderIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"model-b"},{"id":"model-a"},{"id":" model-b "},{"id":""},{"id":"model-a"},{"id":"Model-A"}]}`)
	}))
	t.Cleanup(server.Close)
	app := newIsolatedTestApp(t)
	app.initialized = true
	models, err := app.FetchModelList(server.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"model-b", "model-a", "Model-A"}; !slices.Equal(models, want) {
		t.Fatalf("model IDs must be unique in provider order, preserving case: got %q; want %q", models, want)
	}
}
