// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"strings"

	backend "ally-dev/internal/app"
)

const voiceModelFileKind = "ally-voice-models"

type voiceModelFile struct {
	Kind    string                     `json:"kind"`
	Version int                        `json:"formatVersion"`
	Models  []backend.VoiceModelConfig `json:"models"`
}

func parseVoiceModelFile(data []byte) ([]backend.VoiceModelConfig, error) {
	if len(data) > 2*1024*1024 {
		return nil, fmt.Errorf("%s", locales.Text("文件超过 2 MB"))
	}
	var doc voiceModelFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf(locales.Text("无法解析语音模型配置：%w"), err)
	}
	if doc.Kind != voiceModelFileKind || doc.Version != 1 || doc.Models == nil || len(doc.Models) > 200 {
		return nil, fmt.Errorf("%s", locales.Text("请选择 Ally 导出的语音模型配置文件"))
	}
	seen := map[string]bool{}
	for i := range doc.Models {
		doc.Models[i].ID = strings.TrimSpace(doc.Models[i].ID)
		if doc.Models[i].ID == "" || seen[doc.Models[i].ID] {
			return nil, fmt.Errorf("%s", locales.Text("语音模型 ID 必须填写且不能重复"))
		}
		seen[doc.Models[i].ID] = true
	}
	// Defaults come from the backend, not from this file: a second copy here
	// already disagreed with the protocol defaults and made a valid chat_audio
	// model unimportable (authMode was forced to none instead of bearer).
	doc.Models = backend.NormalizeVoiceModels(doc.Models)
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("%s", locales.Text("导出的文件里没有可用的语音模型"))
	}
	return doc.Models, nil
}

func (a *desktop) importVoiceModels() {
	if a.voiceModels != nil && a.voiceModels.busy {
		return
	}
	a.ensureVoiceModels()
	go func() {
		path, err := a.core.SelectJSONFile(locales.Text("导入语音模型配置"))
		if err != nil || path == "" {
			if err != nil {
				a.fail(err)
			}
			return
		}
		data, err := a.core.ReadLocalTextFile(path)
		var imported []backend.VoiceModelConfig
		if err == nil {
			imported, err = parseVoiceModelFile([]byte(data))
		}
		if err != nil {
			a.fail(err)
			return
		}
		a.win.Update(func() {
			s := a.voiceModels
			if s == nil || s.busy {
				return
			}
			next := cloneVoiceModelConfigs(s.models)
			added, updated := 0, 0
			for _, model := range imported {
				found := -1
				for i := range next {
					if next[i].ID == model.ID {
						found = i
						break
					}
				}
				if found < 0 {
					next = append(next, model)
					added++
				} else {
					if model.APIKey == "" {
						model.APIKey = next[found].APIKey
					}
					next[found] = model
					updated++
				}
			}
			a.commitVoiceModels(next, fmt.Sprintf(locales.Text("导入完成：新增 %d 个，更新 %d 个"), added, updated), false)
		})
	}()
}

func (a *desktop) exportVoiceModels() {
	a.ensureVoiceModels()
	models := cloneVoiceModelConfigs(a.voiceModels.models)
	// Credentials are deliberately omitted from portable exports, including keys
	// entered as custom Authorization / API-key headers.
	for i := range models {
		models[i].APIKey = ""
		for name := range models[i].Headers {
			n := strings.ToLower(strings.TrimSpace(name))
			if n == "authorization" || n == "proxy-authorization" || n == "x-api-key" || n == strings.ToLower(strings.TrimSpace(models[i].AuthHeader)) {
				delete(models[i].Headers, name)
			}
		}
	}
	if models == nil {
		models = []backend.VoiceModelConfig{}
	}
	data, err := json.MarshalIndent(voiceModelFile{Kind: voiceModelFileKind, Version: 1, Models: models}, "", "  ")
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.exportText("ally-voice-models.json", string(data))
}

// Save, delete and import all publish the committed list through this path.
func (a *desktop) commitVoiceModels(models []backend.VoiceModelConfig, success string, closeForm bool) {
	s := a.voiceModels
	if s == nil || s.busy || a.closing {
		return
	}
	s.busy = true
	a.touchUI("voice-status")
	a.touchUI("models")
	next := cloneVoiceModelConfigs(models)
	a.commitModelConfig(func() error { return a.core.SaveNativeVoiceModels(next) }, func(cfg backend.ConfigState, err error) {
		s.busy = false
		a.touchUI("voice-status")
		if err != nil {
			a.touchUI("models")
			a.notifyError(err.Error())
			return
		}
		s.models = cloneVoiceModelConfigs(cfg.VoiceModels)
		s.lines = nil
		if closeForm {
			s.formOpen.Set(false)
		}
		a.publishModelConfig(cfg)
		a.touchUI("settings-voice-input")
		if a.prefs.VoiceInputEnabled {
			// Re-point dictation if the selected ASR model was deleted or
			// turned into a TTS model.
			a.configureVoiceInput()
		}
		a.notifySuccess(success)
	})
}
