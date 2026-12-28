package app

import (
	"net/url"
	"strings"
)

// vendorProtocolRule holds only documented differences from the shared protocol
// defaults. Model family rules also apply to recognizable aliases on gateways;
// host rules apply only to exact API hosts, not to arbitrary compatible relays.
type vendorProtocolRule struct {
	name    string
	matches func(string) bool
	hosts   []string

	effort            reasoningEffortFamily
	effortUnsupported bool
	stopThinking      reasoningStopThinking
	anthropic         anthropicThinkingFamily

	completionTokens   bool
	endpointTokenParam string
	cacheKeyChat       bool
	cacheKeyResponses  bool
	reasoningSplit     bool
}

// vendorProtocolRules is the single source for provider-specific request
// parameters. Keep protocol behavior in the adapters and capabilities here.
// Sources: docs/provider-api-fields.md and vendors' Chat API references.
var vendorProtocolRules = []vendorProtocolRule{
	{
		name: "deepseek", matches: vendorModelPrefix("deepseek"),
		effort: reasoningEffortFamily{
			accepts:  []string{reasoningEffortLow, reasoningEffortHigh, reasoningEffortMax},
			alias:    map[string]string{reasoningEffortMedium: reasoningEffortHigh, reasoningEffortXHigh: reasoningEffortHigh},
			offValue: reasoningEffortOffWireValue,
		},
		anthropic: anthropicThinkingFamily{shape: anthropicShapeEnabled, vendorEffort: true},
	},
	{
		name: "zhipu", matches: vendorModelPrefix("glm"),
		effort: reasoningEffortFamily{
			accepts: []string{reasoningEffortLow, reasoningEffortHigh, reasoningEffortMax},
			alias:   map[string]string{reasoningEffortMedium: reasoningEffortHigh, reasoningEffortXHigh: reasoningEffortMax},
		},
		anthropic:         anthropicThinkingFamily{shape: anthropicShapeEnabled, vendorEffort: true},
		cacheKeyResponses: true,
	},
	{
		name: "moonshot", matches: vendorModelPrefix("kimi", "moonshot"),
		effort: reasoningEffortFamily{
			accepts: []string{reasoningEffortLow, reasoningEffortHigh, reasoningEffortMax},
			alias:   map[string]string{reasoningEffortMedium: reasoningEffortHigh, reasoningEffortXHigh: reasoningEffortMax},
		},
		anthropic:        anthropicThinkingFamily{shape: anthropicShapeNone, vendorEffort: true},
		completionTokens: true, cacheKeyChat: true, cacheKeyResponses: true,
	},
	{
		name: "qwen", matches: vendorModelPrefix("qwen"),
		effort: reasoningEffortFamily{
			accepts:  []string{reasoningEffortLow, reasoningEffortMedium, reasoningEffortXHigh},
			alias:    map[string]string{reasoningEffortHigh: reasoningEffortXHigh},
			offValue: reasoningEffortOffWireValue,
		},
		stopThinking:     reasoningStopThinkingQwenEnableFalse,
		anthropic:        anthropicThinkingFamily{shape: anthropicShapeEnabled, switchOnly: true},
		completionTokens: true,
	},
	{
		name: "minimax", matches: vendorModelPrefix("minimax"),
		hosts:            []string{"api.minimax.cn", "api.minimax.io", "api-us.minimax.io", "api.minimaxi.com"},
		effort:           reasoningEffortFamily{accepts: []string{reasoningEffortLow, reasoningEffortMedium, reasoningEffortHigh, reasoningEffortXHigh, reasoningEffortMax}},
		anthropic:        anthropicThinkingFamily{shape: anthropicShapeAdaptive},
		completionTokens: true, cacheKeyResponses: true, reasoningSplit: true,
	},
	{
		name: "mimo", matches: vendorModelPrefix("mimo"),
		effortUnsupported: true,
		anthropic:         anthropicThinkingFamily{shape: anthropicShapeUndocumented},
		completionTokens:  true,
	},
	{
		// Gemini 4's extended range must match before the general Gemini row.
		name: "gemini-xhigh", matches: vendorModelPrefix("gemini-4-neon", "gemini-helium", "gemini-4-helium", "gemini-4-hydrogen"),
		effort: reasoningEffortFamily{accepts: []string{reasoningEffortLow, reasoningEffortMedium, reasoningEffortHigh, reasoningEffortXHigh}},
	},
	{
		name: "gemini", matches: vendorModelPrefix("gemini"),
		effort: reasoningEffortFamily{accepts: []string{reasoningEffortLow, reasoningEffortMedium, reasoningEffortHigh}},
	},
	{
		name: "openai-reasoning", matches: isOpenAIReasoningModelName,
		effort: reasoningEffortFamily{
			accepts:  []string{reasoningEffortLow, reasoningEffortMedium, reasoningEffortHigh, reasoningEffortXHigh, reasoningEffortMax},
			offValue: reasoningEffortOffWireValue,
		},
		completionTokens: true,
	},
	{
		name: "openai-legacy", matches: vendorModelPrefix("gpt-4", "gpt-3.5"),
		effortUnsupported: true, completionTokens: true,
	},
	{
		name: "claude-adaptive", matches: isAnthropicAdaptiveThinkingModel,
		anthropic: anthropicThinkingFamily{shape: anthropicShapeAdaptive},
	},
	// Multi-model gateways set the limit by actual endpoint, not model brand.
	{name: "openai-api", hosts: []string{"api.openai.com"}, endpointTokenParam: tokenParamMaxCompletionTokens},
	{name: "siliconflow", hosts: []string{"api.siliconflow.cn", "api.siliconflow.com"}, endpointTokenParam: tokenParamMaxTokens},
	{name: "tokenhub", hosts: []string{"tokenhub.tencentmaas.com"}, endpointTokenParam: tokenParamMaxCompletionTokens},
	{name: "sensenova-tokenplan", hosts: []string{"token.sensetime.com"}, endpointTokenParam: tokenParamMaxCompletionTokens},
	// Current Doubao models support the newer total-output cap.
	{name: "doubao", matches: vendorModelPrefix("doubao-seed"), completionTokens: true},
}

func vendorProtocolForModel(model string) vendorProtocolRule {
	for _, rule := range vendorProtocolRules {
		if rule.matches != nil && rule.matches(model) {
			return rule
		}
	}
	return vendorProtocolRule{}
}

func vendorProtocolForEndpoint(cfg ConfigState) vendorProtocolRule {
	u, err := url.Parse(baseURLForAPIFormat(cfg))
	if err == nil {
		host := strings.ToLower(u.Hostname())
		for _, rule := range vendorProtocolRules {
			for _, candidate := range rule.hosts {
				if host == candidate {
					return rule
				}
			}
		}
	}
	return vendorProtocolRule{}
}
