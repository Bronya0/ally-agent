// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const customProviderName = "custom"
const defaultChatModelID = "deepseek-flash"

// reasoningLevels is the one list of thinking levels: the composer selector, the
// model form and the chess page offer the same words, so a level reads the same
// wherever it is set. "auto" leaves the choice to the provider, "off" turns
// thinking off, and the backend clamps what a model cannot do.
var reasoningLevels = []string{"auto", "off", "low", "medium", "high", "xhigh", "max"}

func modelNumberInputText(value int, presets []modelNumberPreset) string {
	for _, preset := range presets {
		if value == preset.value {
			return preset.label
		}
	}
	return strconv.Itoa(value)
}

func parseModelNumberInput(text string, max int, label string) (int, error) {
	text = strings.ToUpper(strings.TrimSpace(text))
	if text == "" {
		return 0, nil
	}
	multiplier := 1
	switch {
	case strings.HasSuffix(text, "K"):
		multiplier = 1_000
		text = strings.TrimSpace(strings.TrimSuffix(text, "K"))
	case strings.HasSuffix(text, "M"):
		multiplier = 1_000_000
		text = strings.TrimSpace(strings.TrimSuffix(text, "M"))
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < 0 {
		return 0, fmt.Errorf(locales.Text("%s 必须是非负整数，可使用 K 或 M 后缀"), label)
	}
	if value > max/multiplier {
		return 0, fmt.Errorf(locales.Text("%s 不能超过 %d"), label, max)
	}
	return value * multiplier, nil
}

func modelIdentity(m backend.ModelConfig) backend.ModelIdentity {
	return m.Identity()
}
func modelIdentityPtr(m backend.ModelConfig) *backend.ModelIdentity {
	id := modelIdentity(m)
	return &id
}
func sameModelSource(a, b backend.ModelIdentity) bool {
	return strings.EqualFold(strings.TrimSpace(a.ProviderName), strings.TrimSpace(b.ProviderName)) && strings.EqualFold(strings.TrimSpace(a.Model), strings.TrimSpace(b.Model)) && a.OAuthAccountID == b.OAuthAccountID
}
func sameModelIdentity(a, b backend.ModelIdentity) bool {
	return a.Equal(b)
}

// savedReasoning is the level the saved config holds for one model identity,
// "auto" when the entry has none. The first matching entry wins, exactly as in
// modelReasoning and withModelReasoning, so duplicate entries cannot make them
// disagree about whether a level changed.
func savedReasoning(cfg backend.ConfigState, id backend.ModelIdentity) string {
	for _, saved := range cfg.Models {
		if !sameModelIdentity(modelIdentity(saved), id) {
			continue
		}
		if saved.ReasoningEffort == "" {
			return "auto"
		}
		return saved.ReasoningEffort
	}
	return "auto"
}
func modelOption(m backend.ModelConfig) string {
	label := modelLabel(m.ProviderName, m.Model)
	if m.OAuthAccountID != "" {
		label += " · " + m.OAuthAccountID
	}
	return label
}

// modelKey 是一条模型配置的稳定标识：优先用落盘的 ModelID，内存态没有 ID 时
// 才用来源字段兜底。
func modelKey(m backend.ModelConfig) string {
	if m.ModelID != "" {
		return m.ModelID
	}
	return modelSourceKey(modelIdentity(m))
}

func modelSourceKey(id backend.ModelIdentity) string {
	return "src:" + strings.ToLower(strings.TrimSpace(id.ProviderName)) + "|" +
		strings.ToLower(strings.TrimSpace(id.Model)) + "|" +
		id.OAuthAccountID + "|" +
		id.BaseURL
}

func modelIdentityCopy(id *backend.ModelIdentity) *backend.ModelIdentity {
	if id == nil {
		return nil
	}
	copied := *id
	return &copied
}

// modelEntryForRef 按会话记录的来源身份找模型条目；只有没记录身份的旧会话才退回
// 显示标签，且标签必须唯一命中，同名多来源时不猜。
func modelEntryForRef(cfg backend.ConfigState, ref *backend.ModelIdentity, label string) (backend.ModelConfig, bool) {
	if ref != nil {
		for _, m := range cfg.Models {
			if sameModelIdentity(modelIdentity(m), *ref) {
				return m, true
			}
		}
		return backend.ModelConfig{}, false
	}
	if label == "" {
		return backend.ModelConfig{}, false
	}
	found := -1
	for i, m := range cfg.Models {
		if modelOption(m) != label {
			continue
		}
		if found >= 0 {
			return backend.ModelConfig{}, false
		}
		found = i
	}
	if found < 0 {
		return backend.ModelConfig{}, false
	}
	return cfg.Models[found], true
}

func conversationModelIs(t *conversation, ref *backend.ModelIdentity, label string) bool {
	if ref != nil {
		return t.ModelRef != nil && sameModelIdentity(*t.ModelRef, *ref)
	}
	return t.ModelRef == nil && t.Model == label
}

func conversationUsesModel(t *conversation, m backend.ModelConfig) bool {
	if t == nil {
		return false
	}
	if t.ModelRef != nil {
		return sameModelIdentity(*t.ModelRef, modelIdentity(m))
	}
	return t.Model != "" && t.Model == modelOption(m)
}

func modelSourceLabel(m backend.ModelConfig) string {
	base := strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	if base == "" {
		return ""
	}
	lower := strings.ToLower(base)
	for _, prefix := range []string{"https://", "http://"} {
		if strings.HasPrefix(lower, prefix) {
			return base[len(prefix):]
		}
	}
	return base
}

// modelLabelWithSource 在配置里存在同名不同来源的模型时，给按钮标签加上来源地址，
// 让用户看得出当前用的是哪一条。
func (a *desktop) modelLabelWithSource(option string, ref *backend.ModelIdentity) string {
	label := chatModelMenuLabel(option)
	if ref == nil || option == "" {
		return label
	}
	matches := 0
	var entry backend.ModelConfig
	for _, m := range a.config.Models {
		if modelOption(m) != option {
			continue
		}
		matches++
		if sameModelIdentity(modelIdentity(m), *ref) {
			entry = m
		}
	}
	if matches < 2 {
		return label
	}
	if source := modelSourceLabel(entry); source != "" {
		return label + " · " + source
	}
	return label
}

// modelTitle is the name a model card shows and a copy is made from: the label
// the user chose for it, else the model id it talks to.
func modelTitle(m backend.ModelConfig) string {
	if m.DisplayName != "" {
		return m.DisplayName
	}
	if m.Model != "" {
		return m.Model
	}
	return locales.Text("未选择模型")
}
func (a *desktop) editModel(index int) {
	if a.modelSaving.Peek() {
		return
	}
	a.modelEdit = index
	a.modelForm.CloneMode = false
	a.modelForm.CloneSource = ""
	a.modelForm.KeyEpoch++
	a.invalidateModelFetch()
	a.modelForm.AdvancedOpen = false
	a.modelPrevious = nil
	a.modelBaseline = nil
	a.modelProviderPreset = customProviderPreset
	a.modelProviderModel = ""
	if index >= 0 && index < len(a.config.Models) {
		a.modelDraft = a.config.Models[index]
		rawBaseline, _ := json.Marshal(a.modelDraft)
		var baseline backend.ModelConfig
		_ = json.Unmarshal(rawBaseline, &baseline)
		a.modelBaseline = &baseline
		a.modelPrevious = modelIdentityPtr(a.modelDraft)
		if a.modelDraft.AuthType == "" {
			a.modelDraft.AuthType = "api_key"
		}
	} else {
		a.modelDraft = backend.ModelConfig{AuthType: "api_key", ProviderName: customProviderName, APIFormat: backend.APIFormatOpenAIChat, BaseURL: "https://api.deepseek.com", Model: defaultChatModelID, MaxTokens: 131072, ContextWindow: 1000000}
	}
	// Let the provider choose its default unless the user selects an effort.
	if a.modelDraft.ReasoningEffort == "" {
		a.modelDraft.ReasoningEffort = "auto"
	}
	a.modelAuthChoice = "API Key"
	if a.modelDraft.AuthType == "chatgpt_oauth" {
		a.modelAuthChoice = locales.Text("ChatGPT 登录")
	}
	a.modelKeys = append([]string(nil), a.modelDraft.APIKeys...)
	if len(a.modelKeys) == 0 {
		a.modelKeys = []string{a.modelDraft.APIKey}
	}
	a.modelBody = ""
	if len(a.modelDraft.CustomBody) > 0 {
		raw, _ := json.MarshalIndent(a.modelDraft.CustomBody, "", "  ")
		a.modelBody = string(raw)
	}
	a.modelHeaders = ""
	if len(a.modelDraft.CustomHeaders) > 0 {
		raw, _ := json.MarshalIndent(a.modelDraft.CustomHeaders, "", "  ")
		a.modelHeaders = string(raw)
	}
	a.modelMaxTokens = float64(a.modelDraft.MaxTokens)
	a.modelContextWindow = float64(a.modelDraft.ContextWindow)
	a.modelForm.MaxTokensInput = modelNumberInputText(a.modelDraft.MaxTokens, modelMaxTokenPresets)
	a.modelForm.ContextInput = modelNumberInputText(a.modelDraft.ContextWindow, modelContextWindowPresets)
	a.resetOAuth()
	if a.modelDraft.AuthType == "chatgpt_oauth" {
		a.loadOAuthAccounts()
	}
}

// cloneModel opens the add dialog filled in from an existing entry but without
// its credentials, the same way the SSH page copies a server: the saved copy is
// a new model configuration, so the editor keeps neither baseline nor previous
// identity and saving appends instead of overwriting the source.
func (a *desktop) cloneModel(index int) {
	if a.modelSaving.Peek() {
		return
	}
	a.editModel(index)
	if index < 0 || index >= len(a.config.Models) {
		return
	}
	a.modelEdit = -1
	a.modelPrevious = nil
	a.modelBaseline = nil
	a.modelDraft.APIKey = ""
	a.modelDraft.APIKeys = nil
	a.modelKeys = []string{""}
	a.modelForm.KeyEpoch++
	a.modelForm.CloneMode = true
	a.modelForm.CloneSource = modelTitle(a.config.Models[index])
	a.modelForm.Open.Set(true)
}

// closeChatModelEditor closes the editor and drops the copy hint, so reopening
// it for 添加 or 编辑 cannot inherit a stale source.
func (a *desktop) closeChatModelEditor() {
	a.modelForm.Open.Set(false)
	a.modelForm.CloneMode = false
	a.modelForm.CloneSource = ""
	a.cancelOAuthWhenLeaving()
}
func (a *desktop) updateModelLabels(before *backend.ModelIdentity, after backend.ModelConfig) {
	if before == nil {
		return
	}
	old := backend.ModelConfig{ProviderName: before.ProviderName, Model: before.Model, OAuthAccountID: before.OAuthAccountID}
	oldLabel := modelOption(old)
	newLabel := modelOption(after)
	update := func(t *conversation) {
		if t.ModelRef != nil {
			if sameModelIdentity(*t.ModelRef, *before) {
				t.Model = newLabel
				t.ModelRef = modelIdentityPtr(after)
			}
		} else if t.Model == oldLabel {
			t.Model = newLabel
		}
		if t.SubagentModel != nil && sameModelIdentity(t.SubagentModel.Model, *before) {
			next := *t.SubagentModel
			next.Model = modelIdentity(after)
			t.SubagentModel = &next
		}
	}
	for _, t := range a.tabs {
		update(t)
	}
	for _, t := range a.openSessions {
		update(t)
	}
}
func (a *desktop) reconcileTokenField() {
	switch a.modelDraft.APIFormat {
	case backend.APIFormatAnthropicMessages:
		a.modelDraft.TokenField = ""
	case backend.APIFormatOpenAIResponses:
		if a.modelDraft.TokenField != "omit" {
			a.modelDraft.TokenField = ""
		}
	}
}

func (a *desktop) preparedModelDraft() (backend.ModelConfig, error) {
	m := a.modelDraft
	maxTokens, err := parseModelNumberInput(a.modelForm.MaxTokensInput, maxModelOutputTokens, "Max Tokens")
	if err != nil {
		return m, err
	}
	contextWindow, err := parseModelNumberInput(a.modelForm.ContextInput, 10_000_000, locales.Text("上下文窗口"))
	if err != nil {
		return m, err
	}
	m.MaxTokens = maxTokens
	m.ContextWindow = contextWindow
	if m.AuthType != "chatgpt_oauth" {
		m.APIKeys = nil
		seen := map[string]bool{}
		for _, key := range a.modelKeys {
			key = strings.TrimSpace(key)
			if key != "" && !seen[key] {
				seen[key] = true
				m.APIKeys = append(m.APIKeys, key)
			}
		}
		m.APIKey = ""
		if len(m.APIKeys) > 0 {
			m.APIKey = m.APIKeys[0]
		}
		m.CustomBody = nil
		if strings.TrimSpace(a.modelBody) != "" {
			if err := json.Unmarshal([]byte(a.modelBody), &m.CustomBody); err != nil || m.CustomBody == nil {
				return m, fmt.Errorf("%s", locales.Text("自定义请求体必须是 JSON 对象"))
			}
		}
		m.CustomHeaders = nil
		if strings.TrimSpace(a.modelHeaders) != "" {
			if err := json.Unmarshal([]byte(a.modelHeaders), &m.CustomHeaders); err != nil || m.CustomHeaders == nil {
				return m, fmt.Errorf("%s", locales.Text("自定义请求头必须是字符串到字符串的 JSON 对象"))
			}
		}
	}
	if m.AuthType == "chatgpt_oauth" {
		if strings.TrimSpace(m.Model) == "" || strings.TrimSpace(m.OAuthAccountID) == "" {
			return m, fmt.Errorf("%s", locales.Text("请先选择已授权的 ChatGPT 账号和模型"))
		}
		authorized := false
		available := false
		if a.oauth != nil {
			for _, account := range a.oauth.peek().accounts {
				if account.ID == m.OAuthAccountID && account.SignedIn && account.PlanEnabled {
					authorized = true
					break
				}
			}
			for _, candidate := range a.oauth.peek().models {
				if candidate.Slug == m.Model {
					available = true
					break
				}
			}
		}
		if !authorized {
			return m, fmt.Errorf("%s", locales.Text("该账号尚未授权套餐调用"))
		}
		current := backend.ModelIdentity{ProviderName: "ChatGPT Official", Model: m.Model, OAuthAccountID: m.OAuthAccountID}
		if !available && (a.modelPrevious == nil || !sameModelSource(*a.modelPrevious, current)) {
			return m, fmt.Errorf("%s", locales.Text("请刷新并选择该账号可用的模型"))
		}
		m.ProviderName = "ChatGPT Official"
		m.APIFormat = backend.APIFormatOpenAIResponses
		m.BaseURL = "https://api.openai.com/v1"
		m.APIKey = ""
		m.APIKeys = nil
		m.CustomHeaders = nil
		m.TokenField = ""
		m.CustomBody = nil
		if m.ContextWindow <= 0 {
			m.ContextWindow = 512000
		}
	} else if strings.TrimSpace(m.Model) == "" || strings.TrimSpace(m.BaseURL) == "" {
		return m, fmt.Errorf("%s", locales.Text("请填写模型 ID 和 API 地址"))
	}
	if err := backend.ValidateModelOverrides(m); err != nil {
		return m, err
	}
	return m, nil
}
func (a *desktop) saveModelDraft() {
	if a.modelSaving.Peek() || a.modelForm.TestBusy.Peek() {
		return
	}
	m, err := a.preparedModelDraft()
	if err != nil {
		a.notifyError(err.Error())
		return
	}

	previous := a.modelPrevious
	var old *backend.ModelIdentity
	if previous != nil {
		v := *previous
		old = &v
	}
	baseline := a.modelBaseline
	first := a.config.LastUsedModel == nil
	target := a.current()
	a.commitChatModelConfig(func() error { return a.core.SaveNativeModelIfUnchanged(m, baseline) }, func(cfg backend.ConfigState) {
		prevLevel := ""
		if old != nil {
			prevLevel = savedReasoning(a.config, *old)
		}
		level := savedReasoning(cfg, modelIdentity(m))
		a.updateModelLabels(old, m)
		// A Tab's own value wins at request time, so a stored level that changed has
		// to reach the Tabs already on this model, or the info bar would show one
		// level while the next restart reads another. Only a change does it: an
		// unrelated edit such as the API key leaves every Tab's pick alone. It runs
		// after the rename, so Tabs under the old label are matched, and it covers
		// the sessions of other workspaces the rename reached as well.
		if old != nil && level != prevLevel {
			for _, tab := range a.tabs {
				if conversationUsesModel(tab, m) {
					tab.Reasoning = level
				}
			}
			for _, tab := range a.openSessions {
				if conversationUsesModel(tab, m) {
					tab.Reasoning = level
				}
			}
		}
		a.modelPrevious = modelIdentityPtr(m)
		a.modelDraft = m
		a.modelEdit = -1
		// A saved key or endpoint makes the amount read before it wrong.
		a.invalidateModelBalance(modelIdentity(m))
		for i, v := range cfg.Models {
			if sameModelIdentity(modelIdentity(v), modelIdentity(m)) {
				a.modelEdit = i
				break
			}
		}
		if first {
			if t := target; t != nil && t.Model == "" {
				t.Model = modelOption(m)
				t.ModelRef = modelIdentityPtr(m)
				t.Reasoning = level
			}
		}
		a.closeChatModelEditor()
		a.publishModelConfig(cfg)
		a.notifySuccess(locales.Text("模型已保存"))
	})
}

func (a *desktop) deleteModel(model backend.ModelConfig) {
	id, label := modelIdentity(model), modelOption(model)
	a.confirmAction(locales.Text("删除模型"), label, nil, func() {
		a.commitChatModelConfig(func() error { return a.core.DeleteNativeModel(id) }, func(cfg backend.ConfigState) {
			a.applyChatModelDeletion(cfg, id, label)
		})
	})
}

func (a *desktop) applyChatModelDeletion(cfg backend.ConfigState, id backend.ModelIdentity, label string) {
	a.clearChatModelReferences(id, label)
	a.publishModelConfig(cfg)
}

func (a *desktop) clearChatModelReferences(id backend.ModelIdentity, label string) {
	a.invalidateModelBalance(id)
	reset := func(t *conversation) {
		if t == nil {
			return
		}
		matches := false
		if t.ModelRef != nil {
			matches = sameModelIdentity(*t.ModelRef, id)
		} else {
			matches = t.Model == label
		}
		if matches {
			t.Model = ""
			t.ModelRef = nil
			t.Reasoning = "auto"
		}
	}
	for _, t := range a.tabs {
		reset(t)
	}
	for _, t := range a.openSessions {
		reset(t)
	}
}

func (a *desktop) applyDeletedModels(cfg backend.ConfigState, deleted []backend.ModelConfig) {
	for _, model := range deleted {
		a.clearChatModelReferences(modelIdentity(model), modelOption(model))
	}
	a.reconcileModelEditorAfterDeletion(cfg)
	a.publishModelConfig(cfg)
}

func (a *desktop) reconcileModelEditorAfterDeletion(cfg backend.ConfigState) {
	if a.modelPrevious == nil {
		return
	}
	index := -1
	for i, model := range cfg.Models {
		if sameModelIdentity(modelIdentity(model), *a.modelPrevious) {
			index = i
			break
		}
	}
	if index < 0 {
		a.modelEdit = -1
		a.modelPrevious = nil
		a.modelBaseline = nil
		return
	}
	a.modelEdit = index
}

func (a *desktop) publishModelConfig(cfg backend.ConfigState) {
	a.config = cfg
	a.touchUI("models")
	a.touchUI("welcome-summary")
	a.current().publishFooter()
}

func (a *desktop) commitChatModelConfig(write func() error, apply func(backend.ConfigState)) {
	if a.modelSaving.Peek() || a.closing {
		return
	}
	a.modelSaving.Set(true)
	a.commitModelConfig(write, func(cfg backend.ConfigState, err error) {
		a.modelSaving.Set(false)
		if err != nil {
			a.notifyError(err.Error())
			return
		}
		apply(cfg)
	})
}

// Model mutations join the settings write queue and enqueue the result on the
// UI thread before releasing the next writer.
func (a *desktop) commitModelConfig(write func() error, finish func(backend.ConfigState, error)) {
	previous, done := a.configWriteSlot()
	go func() {
		defer close(done)
		waitConfigWrite(previous)
		err := write()
		a.writeFailures.record("config", err)
		var cfg backend.ConfigState
		if err == nil {
			cfg, err = a.core.GetConfig()
		}
		a.win.Update(func() { finish(cfg, err) })
	}()
}
