// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/internal/chatgpt"
	"ally-dev/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type oauthState struct {
	accounts                  []chatgpt.Account
	models                    []chatgpt.Model
	accountLabel, notice      string
	epoch                     uint64
	busy, loading, loggingOut bool
}

func accountLabel(a chatgpt.Account) string {
	name := a.Email
	if name == "" {
		name = a.Subject
	}
	if name == "" {
		name = "ChatGPT"
	}
	return name + " · " + a.ID
}
func (a *desktop) resetOAuth() {
	if a.oauth != nil && a.oauth.busy && a.core != nil {
		a.core.CancelChatGPTLogin()
	}
	a.oauth = &oauthState{}
}
func (a *desktop) cancelOAuthWhenLeaving() {
	if a.oauth == nil {
		return
	}
	o := a.oauth
	if o.loggingOut {
		return
	}
	o.epoch++
	o.loading = false
	if o.busy {
		if a.core != nil {
			a.core.CancelChatGPTLogin()
		}
		o.busy = false
		o.notice = locales.Text("登录已取消")
	}
}

func (a *desktop) changeModelAuth(value string) {
	defer a.touchUI("model-editor")
	// A different auth path means a different endpoint, so the fetched model
	// list of the previous one must not stay in the dropdown.
	a.invalidateModelFetch()
	if value == "chatgpt_oauth" {
		a.modelDraft.AuthType = value
		a.modelDraft.ProviderName = "ChatGPT Official"
		a.modelDraft.APIFormat = backend.APIFormatOpenAIResponses
		a.modelDraft.BaseURL = "https://api.openai.com/v1"
		a.modelDraft.ContextWindow = 512000
		a.modelContextWindow = 512000
		a.modelForm.ContextInput = modelNumberInputText(512000, modelContextWindowPresets)
		a.modelDraft.Model = ""
		a.modelDraft.OAuthAccountID = ""
		a.modelDraft.APIKey = ""
		a.modelDraft.APIKeys = nil
		a.modelDraft.CustomHeaders = nil
		a.resetOAuth()
		a.loadOAuthAccounts()
	} else {
		a.resetOAuth()
		a.modelDraft.AuthType = "api_key"
		a.modelDraft.OAuthAccountID = ""
		a.modelDraft.Model = ""
		if a.modelDraft.ProviderName == "ChatGPT Official" {
			a.modelDraft.ProviderName = ""
		}
		a.modelDraft.APIFormat = backend.APIFormatOpenAIChat
		a.modelDraft.BaseURL = ""
	}
}
func (a *desktop) loadOAuthAccounts() {
	o := a.oauth
	if o == nil || a.core == nil || o.loggingOut || o.busy {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.loading = true
	a.touchUI("model-editor")
	go func() {
		accounts, err := a.core.GetChatGPTAccounts()
		a.updateRegions([]string{"model-editor"}, func() {
			if a.oauth != o || o.epoch != epoch || a.closing {
				return
			}
			o.loading = false
			if err != nil {
				o.notice = err.Error()
				return
			}
			o.accounts = accounts
			selected := a.modelDraft.OAuthAccountID
			found := false
			for _, account := range accounts {
				if account.ID == selected {
					o.accountLabel = accountLabel(account)
					found = true
					break
				}
			}
			if !found {
				if selected != "" {
					a.modelDraft.Model = ""
					a.modelDraft.DisplayName = ""
				}
				selected = ""
				o.accountLabel = ""
				a.modelDraft.OAuthAccountID = ""
				if len(accounts) > 0 {
					selected = accounts[0].ID
					o.accountLabel = accountLabel(accounts[0])
					a.modelDraft.OAuthAccountID = selected
				}
			}
			if selected != "" {
				a.fetchOAuthModels(selected)
			}
		})
	}()
}
func (a *desktop) selectOAuthAccount(label string) {
	o := a.oauth
	if o == nil {
		return
	}
	for _, account := range o.accounts {
		if accountLabel(account) == label {
			if a.modelDraft.OAuthAccountID != account.ID {
				a.modelDraft.OAuthAccountID = account.ID
				a.modelDraft.Model = ""
				a.modelDraft.DisplayName = ""
			}
			a.fetchOAuthModels(account.ID)
			return
		}
	}
}
func (a *desktop) fetchOAuthModels(id string) {
	o := a.oauth
	if o == nil || a.core == nil {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.models = nil
	o.loading = false
	allowed := false
	for _, account := range o.accounts {
		if account.ID == id && account.PlanEnabled {
			allowed = true
			break
		}
	}
	if !allowed {
		return
	}
	o.loading = true
	a.touchUI("model-editor")
	go func() {
		models, err := a.core.FetchChatGPTModels(id)
		a.updateRegions([]string{"model-editor"}, func() {
			if a.oauth != o || o.epoch != epoch || a.modelDraft.OAuthAccountID != id || a.closing {
				return
			}
			o.loading = false
			if err != nil {
				o.notice = err.Error()
				return
			}
			o.models = models
			if len(models) == 0 {
				o.notice = locales.Text("该账号没有返回可用模型")
			} else {
				o.notice = ""
			}
		})
	}()
}
func (a *desktop) loginOAuth(id string, enablePlan bool) {
	o := a.oauth
	if o == nil || o.busy || o.loggingOut || a.core == nil {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.busy = true
	o.loading = false
	o.models = nil
	o.notice = locales.Text("请在浏览器完成授权…")
	a.touchUI("model-editor")
	go func() {
		account, err := a.core.LoginChatGPT(id, enablePlan)
		var accounts []chatgpt.Account
		if err == nil {
			accounts, err = a.core.GetChatGPTAccounts()
		}
		a.updateRegions([]string{"model-editor"}, func() {
			if a.oauth != o || o.epoch != epoch || a.closing {
				return
			}
			o.busy = false
			if err != nil {
				o.notice = err.Error()
				return
			}
			o.accounts = accounts
			o.accountLabel = accountLabel(account)
			if a.modelDraft.OAuthAccountID != account.ID {
				a.modelDraft.Model = ""
				a.modelDraft.DisplayName = ""
			}
			a.modelDraft.OAuthAccountID = account.ID
			if account.PlanEnabled {
				o.notice = locales.Text("登录成功，正在获取模型")
				a.fetchOAuthModels(account.ID)
			} else {
				o.notice = locales.Text("已登录；如需使用套餐调用，请点击“启用套餐调用”并完成授权")
			}
		})
	}()
}
func (a *desktop) logoutOAuth() {
	o := a.oauth
	if o == nil || o.busy || o.loggingOut || a.core == nil {
		return
	}
	id := a.modelDraft.OAuthAccountID
	if id == "" {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.loggingOut = true
	o.loading = false
	o.models = nil
	a.touchUI("model-editor")
	go func() {
		result, err := a.core.LogoutChatGPT(id)
		var accounts []chatgpt.Account
		if err == nil {
			accounts, err = a.core.GetChatGPTAccounts()
		}
		a.updateRegions([]string{"model-editor"}, func() {
			if a.oauth != o || o.epoch != epoch || a.closing {
				return
			}
			o.loggingOut = false
			if err != nil {
				o.notice = err.Error()
				return
			}
			o.accounts = accounts
			o.notice = locales.Text("账号已退出")
			if !result.RemoteRevoked {
				o.notice = locales.Text("本地账号已退出，远程授权未撤销")
			}
			for _, account := range accounts {
				if account.ID == id {
					o.accountLabel = accountLabel(account)
					return
				}
			}
			o.accountLabel = ""
			a.modelDraft.OAuthAccountID = ""
			a.modelDraft.Model = ""
			a.modelDraft.DisplayName = ""
		})
	}()
}
func (a *desktop) oauthPanel() {
	c := ui.Current()
	o := a.oauth
	if o == nil {
		a.oauth = &oauthState{}
		o = a.oauth
	}
	ui.Column().Style(s.Padding(12), s.Gap(gapField), s.BorderWidth(1), s.BorderColor(surfaceBorder()), s.Radius(6)).Children(func() {
		ui.Text("ChatGPT").Style(s.FontWeight(s.Bold))

		ui.Text(locales.Text("使用 ChatGPT 套餐与额度。登录后在模型管理中添加模型。")).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
		options := make([]string, 0, len(o.accounts))
		for _, account := range o.accounts {
			options = append(options, accountLabel(account))
		}
		uikit.Select(&o.accountLabel, options, a.secondaryInk()).Label(locales.Text("ChatGPT 账号")).Style(s.Width(s.Fill)).Disabled(o.busy || o.loggingOut).OnChange(func() {
			a.selectOAuthAccount(o.accountLabel)
		})
		var current *chatgpt.Account
		for i := range o.accounts {
			if o.accounts[i].ID == a.modelDraft.OAuthAccountID {
				current = &o.accounts[i]
				break
			}
		}
		if current != nil {
			state := locales.Text("未登录")
			if current.SignedIn {
				state = locales.Text("已登录，未授权套餐调用")
				if current.PlanEnabled {
					state = locales.Text("已授权套餐调用")
				}
			}

			ui.Textf("%s · %s", accountLabel(*current), state).Style(s.FontSize(fsCaption), s.TextColor(a.secondaryInk()))
		}
		ui.Row().Style(s.Gap(gapInline), s.Wrap(true)).Children(func() {
			primary(locales.Text("使用 ChatGPT 登录")).Disabled(o.busy || o.loggingOut).OnClick(func() { a.loginOAuth("", false) })
			if o.busy {
				flat(locales.Text("取消登录")).OnClick(func() { a.core.CancelChatGPTLogin() })
			}
			if current != nil {
				label := locales.Text("重新登录")
				plan := false
				if !current.PlanEnabled {
					label = locales.Text("启用套餐调用")
					plan = true
				}
				id := current.ID
				flat(label).Disabled(o.busy || o.loggingOut).OnClick(func() { a.loginOAuth(id, plan) })
				if current.SignedIn {
					flat(locales.Text("退出账号")).Disabled(o.busy || o.loggingOut).OnClick(a.logoutOAuth)
				}
				flat(locales.Text("刷新模型")).Disabled(o.busy || o.loading || o.loggingOut || !current.PlanEnabled).OnClick(func() { a.fetchOAuthModels(id) })
			}

			services := c
			flat(locales.Text("查看套餐用量")).OnClick(func() { services.OpenURL("https://chatgpt.com/settings/usage") })
		})

		if o.loading || o.busy {

			ui.Text(locales.Text("正在处理…")).Style(s.FontSize(fsCaption), s.TextColor(a.secondaryInk()))
		}

		if o.notice != "" {

			ui.Text(o.notice).Style(s.FontSize(fsCaption), s.TextColor(a.secondaryInk()), s.MaxLines(4))
		}
	})
}
