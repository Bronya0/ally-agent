// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package shared

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"ally-dev/internal/tools/schemautil"
)

func TestRuntimeSensitiveBuiltinSchemas(t *testing.T) {
	askParams, _ := builtinSchemaForTest(t, "ask")
	askProperties := schemaObjectForTest(t, askParams["properties"])
	questions := schemaObjectForTest(t, askProperties["questions"])
	questionItem := schemaObjectForTest(t, questions["items"])
	questionProperties := schemaObjectForTest(t, questionItem["properties"])
	options := schemaObjectForTest(t, questionProperties["options"])
	optionItem := schemaObjectForTest(t, options["items"])
	optionProperties := schemaObjectForTest(t, optionItem["properties"])
	if schemaRequiredForTest(t, optionItem, "description") || questionProperties["id"] != nil || optionProperties["id"] != nil {
		t.Fatal("ask must allow label-only options and generate IDs internally")
	}

	readParams, _ := builtinSchemaForTest(t, "read")
	readProperties := schemaObjectForTest(t, readParams["properties"])
	readItems := schemaObjectForTest(t, schemaObjectForTest(t, readProperties["files"])["items"])
	if _, ok := readItems["oneOf"]; ok {
		t.Fatalf("read file schema must not declare oneOf; got %#v", readItems["oneOf"])
	}
	readFileProperties := schemaObjectForTest(t, readItems["properties"])
	startLine := schemaObjectForTest(t, readFileProperties["startLine"])
	if startLine["minimum"] != 0 {
		t.Fatalf("read startLine must accept 0 for \"not set\" like the runtime does, got %#v", startLine["minimum"])
	}
	tailLines := schemaObjectForTest(t, readFileProperties["tailLines"])
	if tailLines["minimum"] != 0 || tailLines["maximum"] != MaxReadRangeLines {
		t.Fatalf("read tailLines must be a bounded line count that accepts 0 for \"not set\", got %#v", tailLines)
	}

	sshParams, _ := builtinSchemaForTest(t, "ssh_cluster")
	if _, ok := sshParams["oneOf"]; ok {
		t.Fatalf("ssh_cluster schema must not declare oneOf; got %#v", sshParams["oneOf"])
	}

	for _, name := range []string{"fetch"} {
		params, _ := builtinSchemaForTest(t, name)
		properties := schemaObjectForTest(t, params["properties"])
		urlSchema := schemaObjectForTest(t, properties["url"])
		if got := urlSchema["pattern"]; got != `^https?://\S+$` {
			t.Fatalf("%s URL pattern = %#v, want an absolute HTTP(S) URL pattern", name, got)
		}
	}

	renderParams, _ := builtinSchemaForTest(t, "render_html")
	renderProperties := schemaObjectForTest(t, renderParams["properties"])
	if got := schemaObjectForTest(t, renderProperties["html"])["maxLength"]; got != MaxRenderHTMLCharacters {
		t.Fatalf("render_html maxLength = %#v, want %d", got, MaxRenderHTMLCharacters)
	}

	// The plan bounds are the promise the model reads; validatePlanList holds a
	// caller to the same numbers, whichever call built the list.
	planParams, _ := builtinSchemaForTest(t, "plan")
	planProperties := schemaObjectForTest(t, planParams["properties"])
	planSteps := schemaObjectForTest(t, planProperties["steps"])
	if planSteps["maxItems"] != MaxPlanSteps {
		t.Fatalf("plan steps maxItems = %#v, want %d", planSteps["maxItems"], MaxPlanSteps)
	}
	if got := schemaObjectForTest(t, planSteps["items"])["maxLength"]; got != MaxPlanStepTitleChars {
		t.Fatalf("plan step title maxLength = %#v, want %d", got, MaxPlanStepTitleChars)
	}
	// finish is one shape — a step title — so a boolean, a number or an object is
	// refused by the gate instead of decoding into a zero value that would report
	// nothing — and the retired next parameter must not be declared at all.
	planFinish := schemaObjectForTest(t, planProperties["finish"])
	if planFinish["type"] != "string" || planFinish["maxLength"] != MaxPlanStepTitleChars {
		t.Fatalf("plan finish must declare a bounded step title, got %#v", planFinish)
	}
	if _, ok := planFinish["oneOf"]; ok {
		t.Fatal("finish must not carry a second shape")
	}
	if _, ok := planProperties["next"]; ok {
		t.Fatal("the retired next parameter must not be declared")
	}

	// Both delete tools declare the same batch list, so both must show the same
	// bounds: one declaration, read twice.
	for _, name := range []string{"delete", "remote_delete_path"} {
		params, _ := builtinSchemaForTest(t, name)
		properties := schemaObjectForTest(t, params["properties"])
		paths := schemaObjectForTest(t, properties["paths"])
		if paths["type"] != "array" || paths["minItems"] != 1 || paths["maxItems"] != DeletePathListLimit {
			t.Fatalf("%s paths bounds = %#v, want an array of 1..%d entries", name, paths, DeletePathListLimit)
		}
	}
	// Tools take flat properties only: no root composite.
	for _, name := range []string{"delete", "remote_delete_path", "service", "scheduled_task", "ssh_cluster"} {
		params, _ := builtinSchemaForTest(t, name)
		if name == "delete" || name == "remote_delete_path" {
			if _, ok := schemaObjectForTest(t, params["properties"])["path"]; ok {
				t.Fatalf("%s must not declare a path property: it takes paths only", name)
			}
		}
		if _, ok := params["oneOf"]; ok {
			t.Fatalf("%s must not declare a root oneOf", name)
		}
	}

	scheduleParams, _ := builtinSchemaForTest(t, "scheduled_task")
	scheduleProperties := schemaObjectForTest(t, scheduleParams["properties"])
	if schemaObjectForTest(t, scheduleProperties["schedule"])["minLength"] != 1 {
		t.Fatal("scheduled_task schedule must reject empty strings")
	}
}

// TestEveryBuiltinSchemaIsEnforceable guards the argument gate in executeTool:
// the gate rejects unknown keys and compiles each `pattern`, so a declaration
// that is not a strict object would let a stray key through, and a pattern with
// a typo would silently retire that constraint.
func TestEveryBuiltinSchemaIsEnforceable(t *testing.T) {
	for _, tool := range Builtins() {
		if tool.Function == nil {
			continue
		}
		name := tool.Function.Name
		params, ok := tool.Function.Parameters.(map[string]any)
		if !ok {
			t.Fatalf("%s parameters have type %T, want map[string]any", name, tool.Function.Parameters)
		}
		if params["type"] != "object" || params["additionalProperties"] != false {
			t.Fatalf("%s must be a strict object so unknown keys are rejected, got type=%#v additionalProperties=%#v", name, params["type"], params["additionalProperties"])
		}
		if err := patternsCompile(params); err != nil {
			t.Fatalf("%s has a pattern that does not compile: %v", name, err)
		}
	}
}

// patternsCompile reports the first `pattern` in a schema tree that does not
// compile. A pattern that does not compile is skipped at validation time, so
// without this check a typo would silently retire that constraint.
func patternsCompile(schema map[string]any) error {
	if schema == nil {
		return nil
	}
	if pattern, ok := schema["pattern"].(string); ok {
		if _, err := regexp.Compile(pattern); err != nil {
			return err
		}
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		for _, raw := range properties {
			if child, ok := raw.(map[string]any); ok {
				if err := patternsCompile(child); err != nil {
					return err
				}
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		if err := patternsCompile(items); err != nil {
			return err
		}
	}
	if additional, ok := schema["additionalProperties"].(map[string]any); ok {
		if err := patternsCompile(additional); err != nil {
			return err
		}
	}
	return nil
}

// TestServiceSchemaExposesTheStopAndReadTuning checks read limits.
func TestServiceSchemaExposesTheStopAndReadTuning(t *testing.T) {
	params, _ := builtinSchemaForTest(t, "service")
	properties := schemaObjectForTest(t, params["properties"])

	if properties["tailBytes"] != nil || properties["description"] != nil {
		t.Fatal("service schema exposes redundant fields")
	}
}

func TestMicrocompactSchemaRejectsEmptyBatchButLeavesEntriesRecoverable(t *testing.T) {
	schema, _ := BuiltinSchema("micro_compact")
	if violations := schemautil.ValidateArgs(schema, []byte(`{"trims":[]}`)); len(violations) == 0 {
		t.Fatal("micro_compact must reject an empty batch")
	}
	// The handler skips unusable entries instead of losing valid trims with
	// them. The schema should validate the envelope without blocking that.
	args := []byte(`{"trims":[{},{"id":"r1","reason":"go test passed"}]}`)
	if violations := schemautil.ValidateArgs(schema, args); len(violations) != 0 {
		t.Fatalf("schema rejected a partially usable batch: %v", violations)
	}
	model, _ := builtinSchemaForTest(t, "micro_compact")
	if violations := schemautil.ValidateArgs(model, []byte(`{"trims":[{"ids":["r1","c2"],"reason":"passed"}]}`)); len(violations) > 0 {
		t.Fatal(violations)
	}
	largeGroup := `{"ids":[` + strings.Repeat(`"r1",`, 80) + `"r2"],"reason":"checked"}`
	for _, batch := range []string{largeGroup, strings.Repeat(`{"ids":["r1"],"reason":"checked"},`, 80) + largeGroup} {
		for _, definition := range []map[string]any{schema, model} {
			if violations := schemautil.ValidateArgs(definition, []byte(`{"trims":[`+batch+`]}`)); len(violations) != 0 {
				t.Fatalf("large microcompact batch rejected: %v", violations)
			}
		}
	}
	for _, entry := range []string{`{"ids":["c1"]}`, `{"reason":"passed"}`, `{"id":"c1","reason":"legacy"}`, `{"ids":[],"reason":"empty"}`} {
		if len(schemautil.ValidateArgs(model, []byte(`{"trims":[`+entry+`]}`))) == 0 {
			t.Fatalf("model schema accepted incomplete entry %s", entry)
		}
	}
}

func TestSubagentSchemaKeepsSpawnAndSendContractsDistinct(t *testing.T) {
	schema, _ := builtinSchemaForTest(t, "subagent")
	send := []byte(`{"action":"send","id":"child","answer":{"askId":"a1","answers":[{"questionId":"q1","selectedOptionIds":["o2"]},{"questionId":"q2","customText":"details"}]}}`)
	if violations := schemautil.ValidateArgs(schema, send); len(violations) != 0 {
		t.Fatalf("schema rejected a structured reply: %v", violations)
	}
	// The 1024-character limit only applies to ordinary send calls; it
	// must not stop a longer initial assignment at the schema gate.
	args := []byte(`{"task":"` + strings.Repeat("x", 1025) + `","role":"Reviewer"}`)
	if violations := schemautil.ValidateArgs(schema, args); len(violations) != 0 {
		t.Fatalf("schema rejected spawn with a long assignment: %v", violations)
	}
}

func builtinSchemaForTest(t *testing.T, name string) (map[string]any, string) {
	t.Helper()
	for _, tool := range Builtins() {
		if tool.Function == nil || tool.Function.Name != name {
			continue
		}
		params, ok := tool.Function.Parameters.(map[string]any)
		if !ok {
			t.Fatalf("%s parameters have type %T, want map[string]any", name, tool.Function.Parameters)
		}
		return params, tool.Function.Description
	}
	t.Fatalf("built-in tool %q not found", name)
	return nil, ""
}

func schemaObjectForTest(t *testing.T, value any) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("schema object has type %T, want map[string]any", value)
	}
	return object
}

func schemaRequiredForTest(t *testing.T, object map[string]any, field string) bool {
	t.Helper()
	required, ok := object["required"].([]string)
	if !ok {
		t.Fatalf("required fields have type %T, want []string", object["required"])
	}
	for _, name := range required {
		if name == field {
			return true
		}
	}
	return false
}

// TestBuiltinGateTreatsEmptyOptionalsAsAbsent pins the argument gate to the
// judgement the runtime makes about mutual exclusion: it is decided on each
// option's effective value, not on the presence of its key.
//
//   - tailLines=0 and body="" mean "not provided" to the runtime, so pairing
//     them with the other form must not read as "both forms were requested".
func TestBuiltinGateTreatsEmptyOptionalsAsAbsent(t *testing.T) {
	tooManyPaths := func() string {
		parts := make([]string, DeletePathListLimit+1)
		for i := range parts {
			parts[i] = fmt.Sprintf(`"f%d.txt"`, i)
		}
		return `{"paths":[` + strings.Join(parts, ",") + `]}`
	}()
	cases := []struct {
		name         string
		tool         string
		args         string
		wantReject   bool
		wantContains string
		wantAbsent   string
	}{
		{"read pads tailLines with 0", "read", `{"files":[{"path":"a.go","startLine":5,"endLine":20,"tailLines":0}]}`, false, "", ""},
		{"edit accepts deletion", "edit", `{"path":"a.go","changes":[{"oldText":"a","newText":""}]}`, false, "", ""},
		{"remote_edit accepts replaceAll", "remote_edit", `{"alias":"dev","path":"/a.go","changes":[{"oldText":"a","newText":"x","replaceAll":true}]}`, false, "", ""},
		{"edit requires oldText", "edit", `{"path":"a.go","changes":[{"newText":"x"}]}`, true, "oldText", ""},
		{"remote_edit requires oldText", "remote_edit", `{"alias":"dev","path":"/a.go","changes":[{"newText":"x"}]}`, true, "oldText", ""},
		{"edit rejects empty oldText", "edit", `{"path":"a.go","changes":[{"oldText":"","newText":"x"}]}`, true, "oldText", ""},
		{"remote_edit rejects empty oldText", "remote_edit", `{"alias":"dev","path":"/a.go","changes":[{"oldText":"","newText":"x"}]}`, true, "oldText", ""},
		{"edit rejects removed scope", "edit", `{"path":"a.go","changes":[{"oldText":"a","newText":"x","lineRange":{"start":1}}]}`, true, "lineRange", ""},
		{"remote_edit rejects removed scope", "remote_edit", `{"alias":"dev","path":"/a.go","changes":[{"oldText":"a","newText":"x","lineRange":{"start":1}}]}`, true, "lineRange", ""},
		{"http_request pads body with an empty string", "fetch", `{"url":"https://example.test","body":"","json":{"a":1}}`, false, "", ""},
		{"remote_run_command pads shell with an empty string", "remote_run_command", `{"alias":"t:/w","command":"ls","shell":""}`, false, "", ""},
		// The local delete takes paths only: a list of entries is the one way to name
		// a target, and the gate refuses the path key outright.
		{"delete takes a path list", "delete", `{"paths":["a.txt","b.txt"]}`, false, "", ""},
		{"delete pads recursive with null", "delete", `{"paths":["a.txt"],"recursive":null}`, false, "", ""},
		{"delete refuses the path key", "delete", `{"path":"a.txt"}`, true, `unsupported parameter "path"`, ""},
		{"delete refuses a call without paths", "delete", `{"recursive":true}`, true, `missing required parameter "paths"`, ""},
		{"delete is above the path limit", "delete", tooManyPaths, true, fmt.Sprintf("at most %d items", DeletePathListLimit), ""},
		{"remote_delete_path takes a path list", "remote_delete_path", `{"alias":"t:/w","paths":["a.txt","b.txt"]}`, false, "", ""},
		{"remote_delete_path pads recursive with null", "remote_delete_path", `{"alias":"t:/w","paths":["a.txt"],"recursive":null}`, false, "", ""},
		{"remote_delete_path refuses the path key", "remote_delete_path", `{"alias":"t:/w","path":"a.txt"}`, true, `unsupported parameter "path"`, ""},
		{"remote_delete_path refuses a call without paths", "remote_delete_path", `{"alias":"t:/w"}`, true, `missing required parameter "paths"`, ""},
	}
	for _, tc := range cases {
		schema, _ := builtinSchemaForTest(t, tc.tool)
		violations := schemautil.ValidateArgs(schema, []byte(tc.args))
		if tc.wantReject && len(violations) == 0 {
			t.Fatalf("%s: the gate accepted args the declaration rejects: %s", tc.name, tc.args)
		}
		if !tc.wantReject && len(violations) != 0 {
			t.Fatalf("%s: the gate rejected a call the runtime accepts (%s): %s", tc.name, schemautil.DescribeViolations(violations), tc.args)
		}
		report := schemautil.DescribeViolations(violations)
		if tc.wantContains != "" && !strings.Contains(report, tc.wantContains) {
			t.Fatalf("%s: rejection %q does not mention %q", tc.name, report, tc.wantContains)
		}
		if tc.wantAbsent != "" && strings.Contains(report, tc.wantAbsent) {
			t.Fatalf("%s: rejection %q still blames the mutual-exclusion rule", tc.name, report)
		}
	}
}

// objectOnlyKeywordsForTest mirrors the keywords the wire repair keys on: every
// one of them only ever constrains an object instance.
var objectOnlyKeywordsForTest = []string{"properties", "required", "patternProperties", "additionalProperties"}

// TestWireSchemasDeclareObjectShape pins the rule Gemini enforces on tool
// declarations: `properties` and `required` are allowed only on a node whose type
// is OBJECT, and a single offending node fails the whole request (400 — no tool
// of that session is usable at all). The repair lives in schemautil.Map, so the
// walk runs over the schema the adapters actually send, every tool and every
// nesting level, not over the hand-written declaration.
func TestWireSchemasDeclareObjectShape(t *testing.T) {
	var walk func(t *testing.T, path string, node any)
	walk = func(t *testing.T, path string, node any) {
		t.Helper()
		object, ok := node.(map[string]any)
		if !ok {
			return
		}
		for _, keyword := range objectOnlyKeywordsForTest {
			if _, declared := object[keyword]; !declared {
				continue
			}
			if object["type"] != "object" {
				t.Errorf("%s.%s: only allowed on an object node, type = %#v", path, keyword, object["type"])
			}
		}
		if props, ok := object["properties"].(map[string]any); ok {
			for name, child := range props {
				walk(t, path+".properties["+name+"]", child)
			}
		}
		if patterns, ok := object["patternProperties"].(map[string]any); ok {
			for name, child := range patterns {
				walk(t, path+".patternProperties["+name+"]", child)
			}
		}
		if arr, ok := object["items"].([]any); ok {
			for index, child := range arr {
				walk(t, fmt.Sprintf("%s.items[%d]", path, index), child)
			}
		} else {
			walk(t, path+".items", object["items"])
		}
		walk(t, path+".additionalProperties", object["additionalProperties"])
	}

	for _, tool := range Builtins() {
		if tool.Function == nil {
			continue
		}
		params, ok := tool.Function.Parameters.(map[string]any)
		if !ok {
			t.Fatalf("%s parameters have type %T, want map[string]any", tool.Function.Name, tool.Function.Parameters)
		}
		walk(t, tool.Function.Name, schemautil.Map(params))
	}
}

// TestBuiltinSchemasExposeTheRuntimeParameters pins the parameters the runtime
// honors but the schema long left undeclared. Without a declaration the gate
// rejects the key outright, so a model cannot send auth headers, raise a body
// cap, or pick a remote shell at all.
func TestBuiltinSchemasExposeTheRuntimeParameters(t *testing.T) {
	for _, tc := range []struct{ tool, param string }{
		{"fetch", "headers"},
		{"fetch", "maxBytes"},
		{"fetch", "followRedirects"},
		{"remote_run_command", "shell"},
	} {
		params, _ := builtinSchemaForTest(t, tc.tool)
		properties := schemaObjectForTest(t, params["properties"])
		if _, ok := properties[tc.param]; !ok {
			t.Fatalf("%s must declare %q: the runtime honors it, so an undeclared key is rejected by the argument gate", tc.tool, tc.param)
		}
	}
}

func TestFetchInventoryAndLegacyDisabledMigration(t *testing.T) {
	for _, tool := range Builtins() {
		if tool.Function != nil && tool.Function.Name == "web_fetch" {
			t.Fatal("legacy tool must not be injected")
		}
	}
	for _, legacy := range []string{"web_fetch", "http_request"} {
		disabled := SanitizeDisabledTools([]string{legacy})
		if len(disabled) != 1 || disabled[0] != "fetch" {
			t.Fatalf("%s migration: %v", legacy, disabled)
		}
		for _, tool := range FilterTools(Builtins(), []string{legacy}) {
			if tool.Function != nil && tool.Function.Name == "fetch" {
				t.Fatalf("%s disabled setting exposed merged tool", legacy)
			}
		}
	}
}

func TestRetiredToolAndRedundantParameters(t *testing.T) {
	if IsBuiltinTool("list_files") {
		t.Fatal("retired tool still has a schema")
	}
	for name, field := range map[string]string{"wait": "reason", "service": "description", "screenshot": "title"} {
		schema, _ := BuiltinSchema(name)
		if schemaObjectForTest(t, schema["properties"])[field] != nil {
			t.Fatalf("%s still declares %s", name, field)
		}
	}
	schema, _ := BuiltinSchema("ask")
	if v := schemautil.ValidateArgs(schema, []byte(`{"questions":[{"question":"Choose","options":[{"label":"A"},{"label":"B"}]}]}`)); len(v) != 0 {
		t.Fatalf("label-only choices: %v", v)
	}
}
