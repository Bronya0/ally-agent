// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"fmt"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) voiceModelsSection() {
	a.ensureVoiceModels()
	s := a.voiceModels
	query := strings.ToLower(strings.TrimSpace(a.modelSearch))
	count := 0

	for i, m := range s.models {
		if query != "" && !strings.Contains(strings.ToLower(m.Name+" "+m.Provider+" "+m.Endpoint+" "+m.Model), query) {
			continue
		}
		count++
		idx, m := i, m
		rowCard("voice-model-"+m.ID, func() {
			ui.Row().Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(voiceModelLabel(m)).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
				neutralChip(backend.VoiceKindLabel(m.Kind))
				neutralChip(backend.VoiceDeploymentLabel(m.Deployment))
				neutralChip(backend.VoiceProtocolLabel(m.Protocol))
				ui.Spacer()
				cardFlat(locales.Text("编辑")).Disabled(s.busy).OnClick(func() { s.open(idx) })
				cardDanger(locales.Text("删除")).Disabled(s.busy).OnClick(func() { a.deleteVoiceModel(idx) })
			})
			lines := s.rowLines(m)
			fieldNote(lines.providerLine, a.secondaryInk())
			if lines.modelLine != "" {
				fieldNote(lines.modelLine, a.secondaryInk())
			}
		})
	}
	if count == 0 {
		// count only counts search hits, so it cannot answer "is anything configured?".
		// A typo used to hide every row behind 尚未配置语音模型 and read as lost config.
		if len(s.models) == 0 {
			emptyState(locales.Text("尚未配置语音模型"), "", a.secondaryInk())
		} else {
			emptyState(locales.Text("没有匹配的语音模型"), locales.Text("清空上方搜索框可查看全部语音模型。"), a.secondaryInk())
		}
	}
}

func (a *desktop) voiceModelsDialog() {
	a.ensureVoiceModels()
	s := a.voiceModels
	ui.Watch(s.formOpen.Get, func(open, wasOpen bool) {
		if wasOpen && !open {
			a.cancelVoiceRecording()
		}
	})
	uikit.Dialog(s.formOpen, widthModal, func(panel ui.Element) {
		title := locales.Text("编辑语音模型")
		if s.editing < 0 {
			title = locales.Text("添加语音模型")
		}
		close := func() { s.formOpen.Set(false) }
		formPanel(panel, 680, title, "", close, func() {
			a.voiceModelFields(s)
		}, func() {
			a.viewRegion("voice-status", func() {
				testing := s.endpointBusy || s.testBusy
				flatBusy(locales.Text("测试 Endpoint"), s.endpointBusy, s.busy || testing).OnClick(a.testVoiceEndpoint)
				primaryBusy(locales.Text("测试转写效果"), testing, s.busy || testing || !a.endpointVerified(s)).OnClick(a.openVoiceRecorder)
				flat(locales.Text("取消")).OnClick(close)
				label := locales.Text("保存修改")
				if s.editing < 0 {
					label = locales.Text("添加")
				}
				primaryBusy(label, s.busy, s.busy || testing || s.recording != nil).OnClick(a.saveVoiceModels)
			})
		})
	})
}

func (a *desktop) voiceModelFields(s *voiceModelsState) {
	refreshShape := func() {
		a.touchUI("voice-shape")
		a.touchUI("voice-status")
	}
	updateVerification := func() { a.touchUI("voice-status") }
	uikit.SelectField(&s.preset, s.presetOptions, a.secondaryInk()).Key("voice-preset-select").Label(locales.Text("服务预设")).Style(style.Width(style.Fill)).OnChange(func() {
		preset, ok := backend.VoiceProviderPresetSpec(s.preset)
		if !ok {
			return
		}
		s.applyVoicePreset(preset, preset.DefaultMode())
		refreshShape()
	})
	a.viewRegion("voice-shape", func() {
		protocol, _ := backend.VoiceProtocolSpec(s.draft.Protocol)
		ui.Row().Key("voice-kind-row").Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
			ui.Text(locales.Text("类别")).Style(style.FontSize(fsBody))
			neutralChip(backend.VoiceKindLabel(s.draft.Kind))
		})
		if preset, ok := backend.VoiceProviderPresetSpec(s.preset); ok && len(preset.Modes) > 0 {
			ui.Row().Key("voice-preset-modes").Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(locales.Text("模式")).Style(style.FontSize(fsBody))
				for _, mode := range preset.Modes {
					choiceButton("voice-preset-mode-"+mode.ID, locales.Text(mode.Label), s.presetMode == mode.ID, style.Palette.Accent).OnClick(func() {
						if s.presetMode == mode.ID {
							return
						}
						s.presetMode = mode.ID
						s.draft = preset.Apply(s.draft, mode.ID)
						s.endpointState, s.endpointChecked = "", false
						s.fetched, s.fetchBusy, s.fetchNote = nil, false, ""
						s.fetchEpoch++
						refreshShape()
					})
				}
			})
		}
		ui.Row().Key("voice-protocol-chip").Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
			neutralChip(backend.VoiceProtocolLabel(s.draft.Protocol))
			if s.draft.Model != "" && protocol.Uses(backend.VoiceFieldModel) {
				neutralChip(s.draft.Model)
			}
			ui.Spacer()
			fieldNote(locales.Text("只需填 API Key"), a.secondaryInk())
		})
		if s.draft.Endpoint != "" && !s.endpointEditing {
			ui.Row().Key("voice-endpoint-readonly").Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
				ui.Text("Endpoint").Style(style.FontSize(fsBody))
				ui.Text(s.draft.Endpoint).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Grow(1)).Selectable()
				cardFlat(locales.Text("修改")).OnClick(func() {
					s.endpointEditing = true
					a.touchUI("voice-shape")
				})
			})
		} else {
			ui.Field("Endpoint", func() {
				uikit.TextField(&s.draft.Endpoint, fieldExample("voice-endpoint", "Endpoint")).OnChange(updateVerification)
			}).Key("voice-endpoint")
		}
		if protocol.Uses(backend.VoiceFieldModel) {
			a.viewRegion("voice-fetched", func() {
				ui.Column().Style(style.Gap(gapTight)).Children(func() {
					fieldLabel(locales.Text("模型名"))
					ui.Row().Key("voice-model-row").Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
						uikit.ComboboxField(s.draft.Model, s.modelOptions(), locales.Text("模型名"), locales.Text("拉取或手填模型名"), func(value string) {
							s.draft.Model = value
							updateVerification()
						}, a.secondaryInk()).Key("voice-model").Style(style.Grow(1))
						choiceButton("voice-model-all", locales.Text("全部"), s.includeAllModels, style.Palette.Accent).Disabled(s.fetchBusy).OnClick(func() {
							s.includeAllModels = !s.includeAllModels
							a.touchUI("voice-fetched")
						})
						flatBusy(locales.Text("拉取模型"), s.fetchBusy, s.fetchBusy || s.busy).OnClick(a.fetchVoiceModelList)
					})
					fieldNote(s.fetchNote, a.secondaryInk())
				})
			})
		}
		if protocol.Uses(backend.VoiceFieldAPIKey) {
			ui.Field("API Key", func() {
				uikit.PasswordInput("voice-api-key", "API Key", &s.draft.APIKey, fieldExample("voice-api-key", "API Key")).Style(style.Width(style.Fill)).OnChange(updateVerification)
			}).Key("voice-api-key")
		}
	})
	fieldNote(locales.Text("Endpoint 检查不会上传录音；通过后可开始麦克风录音测试。"), a.secondaryInk())
	a.viewRegion("voice-status", func() {
		fieldNote(s.endpointState, a.secondaryInk())
		if s.endpointChecked && !a.endpointVerified(s) {
			fieldNote(locales.Text("连接参数已修改，请重新测试 Endpoint。"), colDanger())
		}
	})
}

func (a *desktop) voiceRecorderDialog() {
	s := a.voiceModels
	ui.Watch(s.recorderOpen.Get, func(open, wasOpen bool) {
		if wasOpen && !open {
			a.cancelVoiceRecording()
		}
	})
	uikit.Dialog(s.recorderOpen, widthModal, func(panel ui.Element) {
		panel.Label(locales.Text("语音转写测试"))
		modalBody(func() {
			modalTitle(locales.Text("语音转写测试"), s.draft.Name+" · "+s.draft.Model)
			a.viewRegion("voice-recorder", func() { a.voiceRecorderContent(s) })
		})
	})
}

func (a *desktop) voiceRecorderContent(s *voiceModelsState) {
	ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(gapSection)).Children(func() {
		ui.Box().Key("voice-recorder-mic").Style(style.Width(68), style.Height(68), style.Radius(34), style.Background(selectionFill(style.Palette.Accent))).Children(func() { iconGlyph("microphone", 32).Style(style.TextColor(style.Palette.Accent)) })
		if s.recording != nil {
			ui.Text(func() string {
				return fmt.Sprintf(locales.Text("录音中 · %d 秒 / %d 秒"), s.recordSeconds.Get(), int(voiceCaptureMaxDuration/time.Second))
			}).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
		} else {
			ui.Text(s.recordState).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
		}
		voiceWaveform(s)
		fieldNote(locales.Text("点击开始后实时显示麦克风波形，最长录音 20 秒；停止后显示转写结果。"), a.secondaryInk())
	})

	a.viewRegion("voice-transcript", func() {
		if s.transcript != "" {
			card("voice-transcript-result", func() {
				sectionTitle(locales.Text("识别结果"))
				ui.Text(s.transcript).Style(style.FontSize(fsBody)).Selectable()
			})
		}
	})
	ui.Row().Style(style.Gap(gapField), style.Justify(style.End)).Children(func() {
		if s.recording != nil {
			primary(locales.Text("停止并转写")).OnClick(a.stopVoiceRecording)
		} else if s.testBusy {
			primaryBusy(locales.Text("正在处理…"), true, true)
		} else {
			primary(locales.Text("开始录音")).Disabled(!a.endpointVerified(s)).OnClick(a.testVoiceModel)
		}
		flat(locales.Text("关闭")).OnClick(func() { s.recorderOpen.Set(false) })
	})
}

func voiceWaveform(s *voiceModelsState) {
	active := s.recording != nil
	ui.Box().Key("voice-input-waveform").Style(style.Width(style.Fill), style.Height(94), style.Radius(radiusCard), style.Background(style.Palette.Surface)).Draw(func(p *ui.Painter, r ui.Rect) {
		if active {
			p.AnimationFrameRate(30)
		}
		accent, line := p.Theme().Accent, p.Theme().Border
		mid := r.Y + r.H/2
		p.Line(r.X+10, mid, r.X+r.W-10, mid, 1, line)
		gap := float32(3)
		barWidth := max(float32(2), (r.W-24-float32(voiceWaveBars-1)*gap)/voiceWaveBars)
		filled := s.wave.filled()
		for i := 0; i < voiceWaveBars; i++ {
			// Bars grow from the right, so the newest sample is the rightmost one.
			level := s.wave.level(voiceWaveBars - 1 - i)
			if i < voiceWaveBars-filled {
				level = 0
			}
			h := float32(3) + level*(r.H-18)
			x := r.X + 12 + float32(i)*(barWidth+gap)
			p.Fill(ui.Rect{X: x, Y: mid - h/2, W: barWidth, H: h}, accent, barWidth/2)
		}
	})
}
