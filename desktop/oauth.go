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
	viewData[oauthView]
	epoch uint64
}

type oauthView struct {
	accounts                  []chatgpt.Account
	models                    []chatgpt.Model
	notice                    string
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
	if a.oauth != nil && a.oauth.peek().busy && a.core != nil {
		a.core.CancelChatGPTLogin()
	}
	a.oauth = &oauthState{}
}
func (a *desktop) cancelOAuthWhenLeaving() {
	o := a.oauth
	if o == nil {
		return
	}
	next := o.peek()
	if next.loggingOut {
		return
	}
	o.epoch++
	next.loading = false
	if next.busy {
		if a.core != nil {
			a.core.CancelChatGPTLogin()
		}
		next.busy = false
		next.notice = locales.Text("登录已取消")
	}
	o.set(next)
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
	if o == nil || a.core == nil || o.peek().loggingOut || o.peek().busy {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.change(func(v *oauthView) { v.loading = true })
	go func() {
		accounts, err := a.core.GetChatGPTAccounts()
		a.win.Update(func() {
			if a.oauth != o || o.epoch != epoch || a.closing {
				return
			}
			next := o.peek()
			next.loading = false
			if err != nil {
				next.notice = err.Error()
				o.set(next)
				return
			}
			next.accounts = accounts
			selected := a.modelDraft.OAuthAccountID
			if next.account(selected) == nil {
				if selected != "" {
					a.modelDraft.Model = ""
					a.modelDraft.DisplayName = ""
				}
				selected = ""
				if len(accounts) > 0 {
					selected = accounts[0].ID
				}
				a.modelDraft.OAuthAccountID = selected
			}
			o.set(next)
			if selected != "" {
				a.fetchOAuthModels(selected)
			}
		})
	}()
}

func (v *oauthView) finishDeletion(id string, accounts []chatgpt.Account, reloadErr error, result chatgpt.LogoutResult) {
	if reloadErr == nil {
		v.accounts = accounts
	} else {
		kept := make([]chatgpt.Account, 0, len(v.accounts))
		for _, account := range v.accounts {
			if account.ID != id {
				kept = append(kept, account)
			}
		}
		v.accounts = kept
	}
	v.notice = locales.Text("账号已删除")
	if !result.RemoteRevoked {
		v.notice = locales.Text("本地账号已删除，远程授权未撤销")
	}
}

func (o oauthView) account(id string) *chatgpt.Account {
	for i := range o.accounts {
		if o.accounts[i].ID == id {
			return &o.accounts[i]
		}
	}
	return nil
}

func (a *desktop) selectOAuthAccount(label string) {
	o := a.oauth
	if o == nil {
		return
	}
	for _, account := range o.peek().accounts {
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
	next := o.peek()
	next.models = nil
	account := next.account(id)
	next.loading = account != nil && account.PlanEnabled
	o.set(next)
	if !next.loading {
		return
	}
	go func() {
		models, err := a.core.FetchChatGPTModels(id)
		a.win.Update(func() {
			if a.oauth != o || o.epoch != epoch || a.modelDraft.OAuthAccountID != id || a.closing {
				return
			}
			o.change(func(v *oauthView) {
				v.loading = false
				if err != nil {
					v.notice = err.Error()
					return
				}
				v.models = models
				v.notice = ""
				if len(models) == 0 {
					v.notice = locales.Text("该账号没有返回可用模型")
				}
			})
		})
	}()
}

func (a *desktop) loginOAuth(id string, enablePlan bool) {
	o := a.oauth
	if o == nil || o.peek().busy || o.peek().loggingOut || a.core == nil {
		return
	}
	o.epoch++
	epoch := o.epoch
	o.change(func(v *oauthView) {
		v.busy, v.loading, v.models = true, false, nil
		v.notice = locales.Text("请在浏览器完成授权…")
	})
	go func() {
		account, err := a.core.LoginChatGPT(id, enablePlan)
		var accounts []chatgpt.Account
		if err == nil {
			accounts, err = a.core.GetChatGPTAccounts()
		}
		a.win.Update(func() {
			if a.oauth != o || o.epoch != epoch || a.closing {
				return
			}
			next := o.peek()
			next.busy = false
			if err != nil {
				next.notice = err.Error()
				o.set(next)
				return
			}
			next.accounts = accounts
			if a.modelDraft.OAuthAccountID != account.ID {
				a.modelDraft.Model = ""
				a.modelDraft.DisplayName = ""
			}
			a.modelDraft.OAuthAccountID = account.ID
			if account.PlanEnabled {
				next.notice = locales.Text("登录成功，正在获取模型")
			} else {
				next.notice = locales.Text("已登录；如需使用套餐调用，请点击“启用套餐调用”并完成授权")
			}
			o.set(next)
			if account.PlanEnabled {
				a.fetchOAuthModels(account.ID)
			}
		})
	}()
}

func (a *desktop) logoutOAuth() {
	o := a.oauth
	if o == nil || o.peek().busy || o.peek().loggingOut || a.core == nil || a.modelSaving.Peek() || a.closing {
		return
	}
	id := a.modelDraft.OAuthAccountID
	account := o.peek().account(id)
	if id == "" || account == nil {
		return
	}
	epoch := o.epoch
	detail := accountLabel(*account) + "\n" + locales.Text("同时删除此账号关联的所有模型配置，无法撤销。")
	a.confirmAction(locales.Text("删除账号"), detail, nil, func() {
		if a.oauth != o || o.epoch != epoch || a.modelDraft.OAuthAccountID != id || a.modelSaving.Peek() || a.closing {
			return
		}
		a.deleteOAuthAccount(o, id)
	})
}

func (a *desktop) deleteOAuthAccount(o *oauthState, id string) {
	o.epoch++
	epoch := o.epoch
	o.change(func(v *oauthView) { v.loggingOut, v.loading = true, false })
	a.modelSaving.Set(true)
	var result chatgpt.LogoutResult
	var removed []backend.ModelConfig
	var accounts []chatgpt.Account
	var reloadErr error
	a.commitModelConfig(func() error {
		var err error
		result, err = a.core.LogoutChatGPT(id)
		if err != nil {
			return err
		}
		removed, err = a.core.DeleteChatGPTAccountModels(id)
		accounts, reloadErr = a.core.GetChatGPTAccounts()
		return err
	}, func(cfg backend.ConfigState, err error) {
		a.modelSaving.Set(false)
		// The configuration belongs to the window, even if the editor changed.
		if err == nil && len(removed) > 0 {
			a.applyDeletedModels(cfg, removed)
		}
		if a.oauth != o || o.epoch != epoch || a.closing {
			if err != nil && !a.closing {
				a.notifyError(err.Error())
			}
			return
		}
		o.change(func(v *oauthView) {
			v.loggingOut = false
			if result.LocalCleared {
				v.finishDeletion(id, accounts, reloadErr, result)
				if a.modelDraft.OAuthAccountID == id && v.account(id) == nil {
					v.models = nil
					a.modelDraft.OAuthAccountID = ""
					a.modelDraft.Model = ""
					a.modelDraft.DisplayName = ""
				}
			}
			if err != nil {
				v.notice = err.Error()
			}
		})
	})
}
func (a *desktop) oauthPanel(o oauthView) {
	c := ui.Current()
	ui.Column().Style(s.Padding(12), s.Gap(gapField), s.BorderWidth(1), s.BorderColor(surfaceBorder()), s.Radius(6)).Children(func() {
		ui.Text("ChatGPT").Style(s.FontWeight(s.Bold))

		ui.Text(locales.Text("使用 ChatGPT 套餐与额度。登录后在模型管理中添加模型。")).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
		options := make([]string, 0, len(o.accounts))
		for _, account := range o.accounts {
			options = append(options, accountLabel(account))
		}
		current := o.account(a.modelDraft.OAuthAccountID)
		selectedLabel := ""
		if current != nil {
			selectedLabel = accountLabel(*current)
		}
		uikit.Select(&selectedLabel, options, a.secondaryInk()).Label(locales.Text("ChatGPT 账号")).Style(s.Width(s.Fill)).Disabled(o.busy || o.loggingOut).OnChange(func() {
			a.selectOAuthAccount(selectedLabel)
		})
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
				flat(locales.Text("删除账号")).Disabled(func() bool { return o.busy || o.loggingOut || a.modelSaving.Get() }).OnClick(a.logoutOAuth)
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
