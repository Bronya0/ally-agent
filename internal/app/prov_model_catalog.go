package app

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
)

//go:embed model_token_catalog.json
var modelTokenCatalogData []byte

var (
	modelTokenCatalogOnce sync.Once
	modelTokenCatalog     map[string]string
)

// catalogChatTokenField selects a provider endpoint, not a model/version.
// An implicit V2 default remains distinct from an explicitly documented field.
func catalogChatTokenField(base string) (field string, known bool) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	modelTokenCatalogOnce.Do(func() {
		var index map[string]string
		if json.Unmarshal(modelTokenCatalogData, &index) == nil {
			modelTokenCatalog = index
		}
	})
	field, known = modelTokenCatalog[base]
	if !known {
		u, err := url.Parse(base)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", false
		}
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		field, known = modelTokenCatalog[u.String()]
	}
	if field == "default" {
		field = ""
	}
	return field, known
}
