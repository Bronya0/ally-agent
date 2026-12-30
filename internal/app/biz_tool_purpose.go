// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"

	"ally-dev/internal/tools/schemautil"
	toolshared "ally-dev/internal/tools/shared"
	openai "github.com/sashabaranov/go-openai"
)

// 模型容易照抄示例。只给嵌套或转义容易出错的调用留示例，并随 purpose 一起注入，
// 让示例符合最终下发的必填字段。执行器仍容忍缺少用途，避免展示信息阻断实际操作。
var builtinToolExamples = map[string]string{
	"edit":            `{"purpose":"Return the error","path":"app.go","changes":[{"oldText":"if err != nil {\n\treturn nil\n}","newText":"if err != nil {\n\treturn err\n}"}]}`,
	"remote_edit":     `{"purpose":"Fix the port","alias":"dev","path":"/srv/app/config.yml","changes":[{"oldText":"port: 80\n","newText":"port: 8080\n"}]}`,
	"read":            `{"purpose":"Check startup","files":[{"path":"main.go","startLine":10,"endLine":40},{"path":"app.log","tailLines":20}]}`,
	"remote_transfer": `{"purpose":"Download log","alias":"dev","action":"download","files":[{"remotePath":"/var/log/app.log","localPath":".tmp/app.log"}]}`,
	"ask":             `{"purpose":"Choose storage","questions":[{"question":"Which database?","options":[{"label":"SQLite","description":"Local file","recommended":true},{"label":"PostgreSQL","description":"Shared server"}]}]}`,
	"micro_compact":   `{"purpose":"Keep test result","trims":[{"ids":["c1"],"reason":"go test ./api passed after fixing the timeout"}]}`,
}

// Inject once at the model boundary. Tool DTOs and nested batch items keep their
// original contracts. MCP schemas may already have a business field named purpose.
func withToolPurposes(tools []openai.Tool) []openai.Tool {
	out := make([]openai.Tool, len(tools))
	copy(out, tools)
	for i := range out {
		if out[i].Function == nil {
			continue
		}
		fn := *out[i].Function
		out[i].Function = &fn
		schema := schemautil.Map(fn.Parameters)
		field := "purpose"
		for purposeFieldExists(schema, field) {
			field = "_" + field
		}
		property := map[string]any{
			"type":        "string",
			"description": "Purpose in the user's language, under 30 characters.",
		}
		addPurposeProperty(schema, field, property)
		schema["required"] = append(schemautil.StringSlice(schema["required"]), field)
		schema[schemautil.PurposeFieldKey] = field
		if example := builtinToolExamples[fn.Name]; field == "purpose" && example != "" {
			fn.Description += " Example: " + example
		}
		fn.Parameters = schema
	}
	return out
}

// Composite branches describe the same top-level object. Each closed branch
// must allow the metadata too; nested files/changes/items remain untouched.
func purposeFieldExists(schema map[string]any, field string) bool {
	if props, _ := schema["properties"].(map[string]any); props[field] != nil {
		return true
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := schema[key].([]any)
		for _, raw := range branches {
			if branch, ok := raw.(map[string]any); ok && purposeFieldExists(branch, field) {
				return true
			}
		}
	}
	return false
}

func addPurposeProperty(schema map[string]any, field string, property map[string]any) {
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		schema["properties"] = props
	}
	props[field] = property
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := schema[key].([]any)
		for _, raw := range branches {
			if branch, ok := raw.(map[string]any); ok {
				addPurposeProperty(branch, field, property)
			}
		}
	}
}

type toolPurposeContextKey struct{}

func toolPurposeFields(ctx context.Context) map[string]string {
	fields, _ := ctx.Value(toolPurposeContextKey{}).(map[string]string)
	return fields
}

// prepareToolPurpose only strips presentation metadata; it does not validate it.
// The schema intentionally declares purpose required to encourage useful UI
// labels, while execution accepts missing, malformed or long labels so display
// metadata can never block a business operation. Do not add execution validation.
// Strip only the field owned by this injected contract. Service start also
// retains the purpose for its persistent task-center description.
func prepareToolPurpose(ctx context.Context, name string, args []byte) ([]byte, string) {
	field := toolPurposeFields(ctx)[normalizeToolName(name)]
	required := field != ""
	if !required {
		if !toolshared.IsBuiltinTool(normalizeToolName(name)) {
			return args, ""
		}
		field = "purpose"
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(args, &object) != nil || object == nil {
		return args, ""
	}
	_, present := object[field]
	if !present && !required {
		return args, ""
	}
	var purpose string
	if name == "service" {
		_ = json.Unmarshal(object[field], &purpose)
	}
	delete(object, field)
	// A fetch JSON body is wire data: re-marshalling RawMessage would
	// compact it and HTML-escape literal characters inside the payload.
	encoded, err := appendRawJSONObject(make([]byte, 0, len(args)), object)
	if err != nil {
		return args, ""
	}
	return encoded, purpose
}

func (a *App) toolEventMeta(ctx context.Context, name string) map[string]any {
	var meta map[string]any
	if field := toolPurposeFields(ctx)[normalizeToolName(name)]; field != "" {
		if meta == nil {
			meta = map[string]any{}
		}
		meta["purposeField"] = field
	}
	return meta
}
